package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	shortenerpb "github.com/CimaCha/go-url-shortener/grpc"
	"github.com/CimaCha/go-url-shortener/internal/audit"
	"github.com/CimaCha/go-url-shortener/internal/authentication"
	"github.com/CimaCha/go-url-shortener/internal/grpcserver"
	apideletebatch "github.com/CimaCha/go-url-shortener/internal/handler/delete-url-batch"
	"github.com/CimaCha/go-url-shortener/internal/repository"
	"github.com/CimaCha/go-url-shortener/internal/repository/file"
	"github.com/CimaCha/go-url-shortener/internal/service"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestGracefulShutdownLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const shortID, owner = "short-id", "owner"
	path := filepath.Join(t.TempDir(), "urls.json")
	storage, err := file.NewFileStorage(path)
	require.NoError(t, err)
	_, err = storage.SaveShortURL(ctx, shortID, "https://example.com/shutdown", owner)
	require.NoError(t, err)

	log := zap.NewNop()
	secret := []byte("shutdown-test")
	jwtBuilder := authentication.NewJWTBuilder(secret)
	token, err := jwtBuilder.BuildJWTString(owner, authentication.TokenExp)
	require.NoError(t, err)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	urlService := service.NewService(storage, 5, 1)
	deleteHandler := apideletebatch.NewAPIDeleteBatchHandler(*log, urlService, 100, time.Hour)
	authenticatedDelete := authentication.AuthMiddleware(log, jwtBuilder, authentication.NewUserIDParser(secret))(deleteHandler)
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseRequest) })
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		<-releaseRequest
		authenticatedDelete.ServeHTTP(w, r)
	})}

	shutdownStarted := make(chan struct{})
	server.RegisterOnShutdown(func() { close(shutdownStarted) })
	shutdownCtx, shutdown := context.WithCancel(t.Context())
	serverDone := make(chan struct{})
	var lifecycleErr error
	go func() {
		defer close(serverDone)
		defer urlService.Close()
		serveErr := serveUntilShutdown(shutdownCtx, server, func() error { return server.Serve(listener) })
		lifecycleErr = errors.Join(serveErr, deleteHandler.Close())
	}()
	defer func() {
		release()
		shutdown()
		select {
		case <-serverDone:
		case <-time.After(5 * time.Second):
			_ = server.Close()
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, "http://"+listener.Addr().String()+"/api/user/urls",
		strings.NewReader(`["`+shortID+`"]`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "jwt", Value: token})
	type result struct {
		status int
		err    error
	}
	requestDone := make(chan result, 1)
	client := &http.Client{}
	defer client.CloseIdleConnections()
	go func() {
		response, err := client.Do(req)
		if err != nil {
			requestDone <- result{err: err}
			return
		}
		defer response.Body.Close()
		_, err = io.Copy(io.Discard, response.Body)
		requestDone <- result{status: response.StatusCode, err: err}
	}()

	select {
	case <-requestStarted:
	case response := <-requestDone:
		t.Fatalf("request finished before reaching the handler: %+v", response)
	case <-ctx.Done():
		t.Fatal("request did not start")
	}
	shutdown()
	select {
	case <-shutdownStarted:
	case <-ctx.Done():
		t.Fatal("server did not start shutting down")
	}

	newConnection, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err == nil {
		newConnection.Close()
		t.Fatal("server accepted a new connection during shutdown")
	}
	release()
	select {
	case response := <-requestDone:
		require.NoError(t, response.err)
		require.Equal(t, http.StatusAccepted, response.status)
	case <-ctx.Done():
		t.Fatal("active request did not complete")
	}
	select {
	case <-serverDone:
		require.NoError(t, lifecycleErr)
	case <-ctx.Done():
		t.Fatal("server did not finish shutting down")
	}

	reopened, err := file.NewFileStorage(path)
	require.NoError(t, err)
	_, err = reopened.FindFullURL(ctx, shortID)
	require.ErrorIs(t, err, repository.ErrURLHasGone)
}

type blockingShortenStorage struct {
	service.URLStorage
	started chan struct{}
	release <-chan struct{}
}

func (s blockingShortenStorage) SaveShortURL(ctx context.Context, id, originalURL, userID string) (string, error) {
	close(s.started)
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-s.release:
		return s.URLStorage.SaveShortURL(ctx, id, originalURL, userID)
	}
}

func TestGracefulShutdownWaitsForActiveGRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "urls.json")
	storage, err := file.NewFileStorage(path)
	require.NoError(t, err)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	started := make(chan struct{})
	releaseWrite := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseWrite) })
	urls := service.NewService(blockingShortenStorage{storage, started, releaseWrite}, 1, 1)
	key := []byte("shutdown-test")
	const baseURL = "http://short.example"
	rpc := grpcserver.New(zap.NewNop(), &urls, baseURL, authentication.NewJWTBuilder(key), authentication.NewUserIDParser(key), audit.Producer{})
	server := newHTTPServer(listener.Addr().String(), http.NotFoundHandler(), rpc, false)
	shutdownCtx, shutdown := context.WithCancel(t.Context())
	shutdownStarted := make(chan struct{})
	server.RegisterOnShutdown(func() { close(shutdownStarted) })
	serverDone := make(chan error, 1)
	go func() {
		err := serveUntilShutdown(shutdownCtx, server, func() error { return server.Serve(listener) })
		rpc.Stop()
		urls.Close()
		serverDone <- err
	}()
	defer func() {
		release()
		shutdown()
		_ = server.Close()
	}()

	conn, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close()
	client := shortenerpb.NewShortenerServiceClient(conn)
	const originalURL = "https://example.com/shutdown"
	type result struct {
		response *shortenerpb.URLShortenResponse
		err      error
	}
	requestDone := make(chan result, 1)
	go func() {
		resp, err := client.ShortenURL(ctx, shortenerpb.URLShortenRequest_builder{Url: originalURL}.Build())
		requestDone <- result{resp, err}
	}()
	select {
	case <-started:
	case response := <-requestDone:
		t.Fatalf("RPC completed before reaching storage: %v", response.err)
	case <-ctx.Done():
		t.Fatal("RPC did not reach storage")
	}

	shutdown()
	select {
	case <-shutdownStarted:
	case <-ctx.Done():
		t.Fatal("server did not start shutting down")
	}
	release()
	var id string
	select {
	case response := <-requestDone:
		require.NoError(t, response.err)
		var ok bool
		id, ok = strings.CutPrefix(response.response.GetResult(), baseURL+"/")
		require.True(t, ok)
		require.NotEmpty(t, id)
	case <-ctx.Done():
		t.Fatal("active RPC did not complete")
	}
	select {
	case err := <-serverDone:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("server did not finish shutting down")
	}
	reopened, err := file.NewFileStorage(path)
	require.NoError(t, err)
	storedURL, err := reopened.FindFullURL(ctx, id)
	require.NoError(t, err)
	require.Equal(t, originalURL, storedURL)
}

func TestGracefulShutdownSignals(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)

	for _, tt := range []struct {
		name   string
		signal syscall.Signal
	}{
		{"SIGTERM", syscall.SIGTERM},
		{"SIGINT", syscall.SIGINT},
		{"SIGQUIT", syscall.SIGQUIT},
	} {
		t.Run(tt.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			address := listener.Addr().String()
			require.NoError(t, listener.Close())
			baseURL := "http://" + address
			dir := t.TempDir()
			storagePath := filepath.Join(dir, "urls.json")
			auditPath := filepath.Join(dir, "audit.jsonl")

			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestGracefulShutdownChild$", "--",
				"-a", address, "-b", baseURL, "-f", storagePath, "-audit-file", auditPath, "-dt", "3600")
			cmd.Env = []string{"SHORTENER_SHUTDOWN_TEST=1"}
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			require.NoError(t, cmd.Start())
			defer func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()

			jar, err := cookiejar.New(nil)
			require.NoError(t, err)
			client := &http.Client{Jar: jar, Timeout: time.Second}
			defer client.CloseIdleConnections()
			require.Eventually(t, func() bool {
				response, err := client.Get(baseURL + "/ping")
				if err != nil {
					return false
				}
				_ = response.Body.Close()
				return true
			}, 5*time.Second, 20*time.Millisecond)

			const originalURL = "https://example.com/shutdown"
			response, err := client.Post(baseURL, "text/plain", strings.NewReader(originalURL))
			require.NoError(t, err)
			defer response.Body.Close()
			require.Equal(t, http.StatusCreated, response.StatusCode)
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			shortURL, err := url.Parse(string(body))
			require.NoError(t, err)
			shortID := strings.TrimPrefix(shortURL.Path, "/")
			require.NotEmpty(t, shortID)

			req, err := http.NewRequestWithContext(ctx, http.MethodDelete, baseURL+"/api/user/urls",
				strings.NewReader(`["`+shortID+`"]`))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			deletion, err := client.Do(req)
			require.NoError(t, err)
			defer deletion.Body.Close()
			require.Equal(t, http.StatusAccepted, deletion.StatusCode)

			require.NoError(t, cmd.Process.Signal(tt.signal))
			err = cmd.Wait()
			require.NoError(t, err, "%s", output.String())

			storage, err := file.NewFileStorage(storagePath)
			require.NoError(t, err)
			_, err = storage.FindFullURL(t.Context(), shortID)
			require.ErrorIs(t, err, repository.ErrURLHasGone)
			auditData, err := os.ReadFile(auditPath)
			require.NoError(t, err)
			require.Contains(t, string(auditData), originalURL)
		})
	}
}

func TestGracefulShutdownChild(t *testing.T) {
	if os.Getenv("SHORTENER_SHUTDOWN_TEST") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{os.Args[0]}, os.Args[i+1:]...)
			flag.CommandLine = flag.NewFlagSet("shortener", flag.ExitOnError)
			main()
			return
		}
	}
	t.Fatal("missing server arguments")
}
