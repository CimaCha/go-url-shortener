package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	shortenerpb "github.com/CimaCha/go-url-shortener/grpc"
	"github.com/CimaCha/go-url-shortener/internal/audit"
	"github.com/CimaCha/go-url-shortener/internal/authentication"
	"github.com/CimaCha/go-url-shortener/internal/grpcserver"
	fullurl "github.com/CimaCha/go-url-shortener/internal/handler/get-full-url"
	apishortenurl "github.com/CimaCha/go-url-shortener/internal/handler/post-api-shorten-url"
	shortenurl "github.com/CimaCha/go-url-shortener/internal/handler/post-shorten-url"
	"github.com/CimaCha/go-url-shortener/internal/repository"
	"github.com/CimaCha/go-url-shortener/internal/service"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestHTTPAndGRPCShareServer(t *testing.T) {
	for _, secure := range []bool{false, true} {
		name := "cleartext"
		if secure {
			name = "TLS"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			log := zap.NewNop()
			key := []byte("test-secret")
			storage := repository.NewMemoryURLStorage(make(map[string]repository.URLData))
			urls := service.NewService(storage, 5, 1)
			defer urls.Close()

			const baseURL = "https://short.example"
			builder, parser := authentication.NewJWTBuilder(key), authentication.NewUserIDParser(key)
			mux := chi.NewRouter()
			mux.Use(authentication.AuthMiddleware(log, builder, parser))
			mux.Method(http.MethodGet, "/{id}", fullurl.NewGetFullURLHandler(*log, urls))
			mux.Method(http.MethodPost, "/api/shorten", apishortenurl.NewAPIShortenURLHandler(*log, urls, baseURL))
			mux.Method(http.MethodPost, "/", shortenurl.NewShortenURLHandler(*log, urls, baseURL))

			rpc := grpcserver.New(log, &urls, baseURL, builder, parser, audit.Producer{})
			defer rpc.Stop()

			srv := httptest.NewUnstartedServer(nil)
			srv.Config = newHTTPServer(srv.Listener.Addr().String(), mux, rpc, secure)
			var creds credentials.TransportCredentials = insecure.NewCredentials()
			if secure {
				srv.EnableHTTP2 = true
				srv.StartTLS()
				roots := x509.NewCertPool()
				roots.AddCert(srv.Certificate())
				creds = credentials.NewTLS(&tls.Config{RootCAs: roots})
			} else {
				srv.Start()
			}
			defer srv.Close()

			conn, err := grpc.NewClient(srv.Listener.Addr().String(), grpc.WithTransportCredentials(creds))
			require.NoError(t, err)
			defer conn.Close()
			client := shortenerpb.NewShortenerServiceClient(conn)

			const originalURL = "https://original.example/path"
			request := shortenerpb.URLShortenRequest_builder{Url: originalURL}.Build()
			var headers metadata.MD
			shortened, err := client.ShortenURL(ctx, request, grpc.Header(&headers))
			require.NoError(t, err)
			short := shortened.GetResult()
			id, ok := strings.CutPrefix(short, baseURL+"/")
			require.True(t, ok)
			require.NotEmpty(t, id)
			token := headers.Get("authorization")
			require.Len(t, token, 1)
			owner := metadata.AppendToOutgoingContext(ctx, "authorization", token[0])

			expanded, err := client.ExpandURL(owner, shortenerpb.URLExpandRequest_builder{Id: id}.Build())
			require.NoError(t, err)
			require.Equal(t, originalURL, expanded.GetResult())

			httpClient := srv.Client()
			httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/"+id, nil)
			require.NoError(t, err)
			resp, err := httpClient.Do(httpReq)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
			require.Equal(t, originalURL, resp.Header.Get("Location"))

			list, err := client.ListUserURLs(owner, &emptypb.Empty{})
			require.NoError(t, err)
			require.Len(t, list.GetUrl(), 1)
			require.Equal(t, short, list.GetUrl()[0].GetShortUrl())
			require.Equal(t, originalURL, list.GetUrl()[0].GetOriginalUrl())

			list, err = client.ListUserURLs(ctx, &emptypb.Empty{})
			require.NoError(t, err)
			require.Empty(t, list.GetUrl())

			invalid := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer invalid")
			_, err = client.ListUserURLs(invalid, &emptypb.Empty{})
			require.Equal(t, codes.Unauthenticated, status.Code(err))

			_, err = client.ShortenURL(owner, request)
			require.Equal(t, codes.AlreadyExists, status.Code(err))
			details := status.Convert(err).Details()
			require.Len(t, details, 1)
			duplicate, ok := details[0].(*shortenerpb.URLShortenResponse)
			require.True(t, ok)
			require.Equal(t, short, duplicate.GetResult())

			_, err = client.ShortenURL(owner, &shortenerpb.URLShortenRequest{})
			require.Equal(t, codes.InvalidArgument, status.Code(err))
			_, err = client.ExpandURL(owner, shortenerpb.URLExpandRequest_builder{Id: "unknown"}.Build())
			require.Equal(t, codes.NotFound, status.Code(err))

			const secondURL = "https://original.example/second"
			httpReq, err = http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/shorten", strings.NewReader(`{"url":"`+secondURL+`"}`))
			require.NoError(t, err)
			httpReq.Header.Set("Content-Type", "application/json")
			resp, err = httpClient.Do(httpReq)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusCreated, resp.StatusCode)
			cookies := resp.Cookies()
			require.Len(t, cookies, 1)
			httpOwner := metadata.AppendToOutgoingContext(ctx, "authorization", cookies[0].Value)
			list, err = client.ListUserURLs(httpOwner, &emptypb.Empty{})
			require.NoError(t, err)
			require.Len(t, list.GetUrl(), 1)
			require.Equal(t, secondURL, list.GetUrl()[0].GetOriginalUrl())

			const invalidURL = "https://original.example/\xff"
			const legacyURL = "https://original.example/\ufffd"
			httpReq, err = http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(invalidURL))
			require.NoError(t, err)
			httpReq.Header.Set("Content-Type", "text/plain")
			resp, err = httpClient.Do(httpReq)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)

			ownerID, err := parser.GetUserID(cookies[0].Value)
			require.NoError(t, err)
			_, err = storage.SaveShortURL(ctx, "legacy", invalidURL, ownerID)
			require.NoError(t, err)
			expanded, err = client.ExpandURL(httpOwner, shortenerpb.URLExpandRequest_builder{Id: "legacy"}.Build())
			require.NoError(t, err)
			require.Equal(t, legacyURL, expanded.GetResult())
			list, err = client.ListUserURLs(httpOwner, &emptypb.Empty{})
			require.NoError(t, err)
			require.Len(t, list.GetUrl(), 2)
			require.ElementsMatch(t, []string{secondURL, legacyURL}, []string{list.GetUrl()[0].GetOriginalUrl(), list.GetUrl()[1].GetOriginalUrl()})
			storedURL, err := storage.FindFullURL(ctx, "legacy")
			require.NoError(t, err)
			require.Equal(t, invalidURL, storedURL)
		})
	}
}
