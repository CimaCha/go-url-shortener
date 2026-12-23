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

// Builder configures the HTTP routes before Build creates a router.
type Builder struct {
	middleware []func(http.Handler) http.Handler
	routes     []route
}

type route struct {
	method      string
	path        string
	contentType string
	handler     http.Handler
}

// New creates a builder with logging, compression, and authentication middleware.
func New(log *zap.Logger, jwtBuilder authentication.TokenBuilder, userIDParser authentication.UserIDParser) *Builder {
	return &Builder{middleware: []func(http.Handler) http.Handler{
		logger.RequestLogger(log),
		compression.GzipMiddleware(log),
		authentication.AuthMiddleware(log, jwtBuilder, userIDParser),
	}}
}

func (b *Builder) WithShorten(handler http.Handler) *Builder {
	return b.with(http.MethodPost, "/", "text/plain", handler)
}

func (b *Builder) WithAPIShorten(handler http.Handler) *Builder {
	return b.with(http.MethodPost, "/api/shorten", "application/json", handler)
}

func (b *Builder) WithAPIShortenBatch(handler http.Handler) *Builder {
	return b.with(http.MethodPost, "/api/shorten/batch", "application/json", handler)
}

func (b *Builder) WithGetFullURL(handler http.Handler) *Builder {
	return b.with(http.MethodGet, "/{id}", "", handler)
}

func (b *Builder) WithPing(handler http.Handler) *Builder {
	return b.with(http.MethodGet, "/ping", "", handler)
}

func (b *Builder) WithGetUserURLs(handler http.Handler) *Builder {
	return b.with(http.MethodGet, "/api/user/urls", "", handler)
}

func (b *Builder) WithDeleteUserURLs(handler http.Handler) *Builder {
	return b.with(http.MethodDelete, "/api/user/urls", "application/json", handler)
}

func (b *Builder) WithInternalStats(handler http.Handler) *Builder {
	return b.with(http.MethodGet, "/api/internal/stats", "", handler)
}

func (b *Builder) with(method, path, contentType string, handler http.Handler) *Builder {
	b.routes = append(b.routes, route{method: method, path: path, contentType: contentType, handler: handler})
	return b
}

// Build creates an HTTP router from the registered routes.
func (b *Builder) Build() http.Handler {
	router := chi.NewRouter()
	router.Use(b.middleware...)
	for _, r := range b.routes {
		if r.contentType != "" {
			router.With(middleware.AllowContentType(r.contentType)).Method(r.method, r.path, r.handler)
			continue
		}
		router.Method(r.method, r.path, r.handler)
	}
	return router
}
