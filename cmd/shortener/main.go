package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/CimaCha/go-url-shortener/internal/audit"
	"github.com/CimaCha/go-url-shortener/internal/authentication"
	"github.com/CimaCha/go-url-shortener/internal/cert"
	"github.com/CimaCha/go-url-shortener/internal/config"
	"github.com/CimaCha/go-url-shortener/internal/grpcserver"
	apideletebatch "github.com/CimaCha/go-url-shortener/internal/handler/delete-url-batch"
	internalstats "github.com/CimaCha/go-url-shortener/internal/handler/get-api-internal-stat"
	userurls "github.com/CimaCha/go-url-shortener/internal/handler/get-api-user-urls"
	fullurl "github.com/CimaCha/go-url-shortener/internal/handler/get-full-url"
	getping "github.com/CimaCha/go-url-shortener/internal/handler/get-ping"
	apishortenbatch "github.com/CimaCha/go-url-shortener/internal/handler/post-api-shorten-batch"
	apishortenurl "github.com/CimaCha/go-url-shortener/internal/handler/post-api-shorten-url"
	shortenurl "github.com/CimaCha/go-url-shortener/internal/handler/post-shorten-url"
	"github.com/CimaCha/go-url-shortener/internal/logger"
	"github.com/CimaCha/go-url-shortener/internal/repository"
	databasestorage "github.com/CimaCha/go-url-shortener/internal/repository/database-storage"
	"github.com/CimaCha/go-url-shortener/internal/repository/file"
	shortenerrouter "github.com/CimaCha/go-url-shortener/internal/router"
	"github.com/CimaCha/go-url-shortener/internal/service"
	"go.uber.org/zap"
	"gopkg.in/h2non/gentleman.v2"
	"gopkg.in/h2non/gentleman.v2/plugins/timeout"
)

var buildVersion string
var buildDate string
var buildCommit string

func main() {
	printBuildInfo(os.Stdout)

	initializedLogger, err := logger.Initialize("debug")
	if err != nil {
		log.Fatal("logger initialization error", err.Error())
	}
	defer initializedLogger.Sync()

	if err = run(*initializedLogger); err != nil {
		initializedLogger.Fatal("application stopped", zap.Error(err))
	}
}

func printBuildInfo(w io.Writer) {
	for _, field := range []struct{ label, value string }{
		{"Build version", buildVersion},
		{"Build date", buildDate},
		{"Build commit", buildCommit},
	} {
		if field.value == "" {
			field.value = "N/A"
		}
		fmt.Fprintf(w, "%s: %s\n", field.label, field.value)
	}
}

func run(log zap.Logger) (runErr error) {
	shutdownCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	defer stop()

	cfg, err := config.New()
	if err != nil {
		log.Error("cannot parse config")
		return err
	}

	var storage service.URLStorage
	var pingHandler http.Handler = getping.NewDBConnectionPingHandler(log,
		getping.PingFunc(func(context.Context) error {
			return errors.New("database is not configured")
		}),
	)

	switch {
	case cfg.DatabaseURL != "":
		dbStorage, err := databasestorage.NewDatabaseStorage(shutdownCtx, cfg.DatabaseURL)
		if errors.Is(err, context.Canceled) && shutdownCtx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		defer dbStorage.Close()

		storage = dbStorage
		pingHandler = getping.NewDBConnectionPingHandler(*log.With(zap.String("handler", "ping to db")), dbStorage)

	case cfg.FilePath != "":
		fileStorage, err := file.NewFileStorage(cfg.FilePath)
		if err != nil {
			return err
		}
		storage = fileStorage

	default:
		storage = repository.NewMemoryURLStorage(make(map[string]repository.URLData))
	}

	urlService := service.NewService(storage, cfg.MaxShortURLsAttempts, cfg.DeleteBatchConcurrency)
	defer urlService.Close()

	shortenURLHandler := shortenurl.NewShortenURLHandler(*log.With(zap.String("handler", "shorten URL")), urlService, cfg.BasicShortenAddress)
	apiShortenURLHandler := apishortenurl.NewAPIShortenURLHandler(*log.With(zap.String("handler", "api shorten URL")), urlService, cfg.BasicShortenAddress)
	getFullURLHandler := fullurl.NewGetFullURLHandler(*log.With(zap.String("handler", "get full URL")), urlService)
	apiShortenBatchHandler := apishortenbatch.NewAPIShortenBatchHandler(*log.With(zap.String("handler", "api shorten batch")), urlService, cfg.BasicShortenAddress)
	userURLsHandler := userurls.NewHandler(*log.With(zap.String("handler", "get user URLs")), urlService, cfg.BasicShortenAddress)
	deleteURLsHandler := apideletebatch.NewAPIDeleteBatchHandler(*log.With(zap.String("handler", "delete URLs")), urlService, cfg.DeleteBatchSize, time.Duration(cfg.DeletionTimeout)*time.Second)
	defer func() {
		if err := deleteURLsHandler.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("drain URL deletions: %w", err))
		}
	}()
	statsHandler, err := internalstats.NewHandler(*log.With(zap.String("handler", "internal stats")), urlService, cfg.TrustedSubnet, cfg.TrustedProxySubnet)
	if err != nil {
		return err
	}

	jwtBuilder := authentication.NewJWTBuilder([]byte(cfg.SecretKey))
	userIDParser := authentication.NewUserIDParser([]byte(cfg.SecretKey))

	producer := audit.Producer{}

	if cfg.AuditFile != "" {
		fileSubscriber, err := audit.NewFileWriteSubscriber("file_write_subscriber", cfg.AuditFile)
		if err != nil {
			return err
		}
		defer func() {
			if err := fileSubscriber.Close(); err != nil {
				log.Error("close audit file", zap.Error(err))
			}
		}()
		producer.Register(fileSubscriber)
	}
	if cfg.AuditURL != "" {
		client := gentleman.New()
		client.Use(timeout.Request(5 * time.Second))
		producer.Register(audit.NewURLClientSubscriber("client_subscriber", cfg.AuditURL, client))
	}
	defer producer.Close()
	shortenAudit := audit.AuditMiddleware(log.With(zap.String("action", "shorten")), producer, audit.Shorten)
	followAudit := audit.AuditMiddleware(log.With(zap.String("action", "follow")), producer, audit.Follow)

	router := shortenerrouter.New(
		log.With(zap.String("layer", "router")),
		jwtBuilder,
		userIDParser).
		WithShorten(shortenAudit(shortenURLHandler)).
		WithAPIShorten(shortenAudit(apiShortenURLHandler)).
		WithGetFullURL(followAudit(getFullURLHandler)).
		WithPing(pingHandler).
		WithAPIShortenBatch(apiShortenBatchHandler).
		WithGetUserURLs(userURLsHandler).
		WithDeleteUserURLs(deleteURLsHandler).
		WithInternalStats(statsHandler).
		Build()

	rpc := grpcserver.New(log.With(zap.String("layer", "grpc")), &urlService, cfg.BasicShortenAddress, jwtBuilder, userIDParser, producer)
	defer rpc.Stop()
	server := newHTTPServer(cfg.Address, router, rpc, cfg.EnableHTTPS)
	serve := server.ListenAndServe
	if cfg.EnableHTTPS {
		certificate, certErr := cert.GenerateCert()
		if certErr != nil {
			return certErr
		}
		server.TLSConfig = &tls.Config{Certificates: []tls.Certificate{certificate}}
		serve = func() error { return server.ListenAndServeTLS("", "") }
	}

	if err := serveUntilShutdown(shutdownCtx, server, serve); err != nil {
		log.Error("HTTP and gRPC server stopped", zap.Error(err))
		return err
	}
	return nil
}

func serveUntilShutdown(ctx context.Context, server *http.Server, serve func() error) error {
	select {
	case <-ctx.Done():
		return nil
	default:
	}

	done := make(chan error, 1)
	go func() { done <- serve() }()

	var serveErr error
	serveReturned := false
	select {
	case serveErr = <-done:
		serveReturned = true
	case <-ctx.Done():
	}

	shutdownErr := server.Shutdown(context.Background())
	if !serveReturned {
		serveErr = <-done
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, shutdownErr)
}
