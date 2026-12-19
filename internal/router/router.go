package router

import (
	"net/http"

	"github.com/CimaCha/go-url-shortener/internal/authentication"
	"github.com/CimaCha/go-url-shortener/internal/compression"
	"github.com/CimaCha/go-url-shortener/internal/logger"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.uber.org/zap"
)

// New assembles the HTTP routes with logging, compression, and authentication middleware.
func New(log *zap.Logger, jwtBuilder authentication.TokenBuilder, userIDParser authentication.UserIDParser, shortenURLHandler, apiShortenURLHandler, getFullURLHandler, pingHandler, apiShortenBatchHandler, userURLsHandler, deleteURLsHandler, internalStatHandler http.Handler) http.Handler {
	router := chi.NewRouter()
	router.Use(logger.RequestLogger(log))
	router.Use(compression.GzipMiddleware(log))
	router.Use(authentication.AuthMiddleware(log, jwtBuilder, userIDParser))
	router.With(middleware.AllowContentType("text/plain")).
		Method(http.MethodPost, "/", shortenURLHandler)
	router.With(middleware.AllowContentType("application/json")).
		Method(http.MethodPost, "/api/shorten", apiShortenURLHandler)
	router.With(middleware.AllowContentType("application/json")).
		Method(http.MethodPost, "/api/shorten/batch", apiShortenBatchHandler)
	router.Method(http.MethodGet, "/{id}", getFullURLHandler)
	router.Method(http.MethodGet, "/ping", pingHandler)
	router.Method(http.MethodGet, "/api/user/urls", userURLsHandler)
	router.With(middleware.AllowContentType("application/json")).
		Method(http.MethodDelete, "/api/user/urls", deleteURLsHandler)
	router.Method(http.MethodGet, "/api/internal/stats", internalStatHandler)
	return router
}
