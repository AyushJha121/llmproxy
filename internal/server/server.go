// Package server wires the HTTP routes, middleware stack, and handlers that
// expose the gateway as an OpenAI-compatible API plus an admin/dashboard surface.
package server

import (
	"log/slog"
	"net/http"

	"github.com/AyushJha121/llmproxy/internal/config"
	"github.com/AyushJha121/llmproxy/internal/gateway"
	"github.com/AyushJha121/llmproxy/internal/metrics"
	"github.com/AyushJha121/llmproxy/internal/middleware"
	"github.com/AyushJha121/llmproxy/internal/store"
	"github.com/AyushJha121/llmproxy/internal/web"
)

// Server holds the dependencies needed to serve requests.
type Server struct {
	cfg     *config.Config
	gw      *gateway.Gateway
	store   store.Store
	metrics *metrics.Metrics
	logger  *slog.Logger
	limiter *middleware.RateLimiter
}

// New constructs a Server.
func New(cfg *config.Config, gw *gateway.Gateway, st store.Store, m *metrics.Metrics, logger *slog.Logger) *Server {
	return &Server{
		cfg:     cfg,
		gw:      gw,
		store:   st,
		metrics: m,
		logger:  logger,
		limiter: middleware.NewRateLimiter(cfg.RateLimit.Burst),
	}
}

// Handler builds the fully-wrapped HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Authenticated + rate-limited API surface.
	protected := func(h http.HandlerFunc) http.Handler {
		return middleware.Chain(h,
			middleware.Auth(s.store, s.logger),
			s.limiter.Middleware(),
		)
	}
	mux.Handle("POST /v1/chat/completions", protected(s.handleChat))
	mux.Handle("GET /v1/models", protected(s.handleModels))
	mux.Handle("GET /v1/admin/stats", protected(s.handleStats))
	mux.Handle("GET /v1/admin/requests", protected(s.handleRecent))

	// Public operational endpoints.
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /metrics", s.handleMetrics)

	// Dashboard (embedded static assets).
	mux.Handle("GET /", http.FileServerFS(web.FS()))

	// Global middleware: outermost first.
	return middleware.Chain(mux,
		middleware.Recover(s.logger),
		middleware.RequestID(),
		middleware.Logging(s.logger),
	)
}
