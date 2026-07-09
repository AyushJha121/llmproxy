// Command llmproxy runs the LLM gateway: an OpenAI-compatible HTTP proxy that
// routes across providers with retries, failover, caching, per-key rate limits,
// usage/cost tracking, and a built-in dashboard.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/AyushJha121/llmproxy/internal/app"
	"github.com/AyushJha121/llmproxy/internal/config"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to config file (optional; sane defaults are used if absent)")
	logFormat := flag.String("log-format", "text", "log format: text or json")
	flag.Parse()

	logger := newLogger(*logFormat)
	slog.SetDefault(logger)

	if err := run(logger, *configPath); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger, configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	application, err := app.Build(cfg, logger)
	if err != nil {
		return err
	}
	defer application.Close()

	if cfg.UsingDevKey {
		logger.Warn("no API keys configured; seeded a development key",
			"key", config.DefaultDevKey, "note", "override via config.yaml for anything real")
	}
	logger.Info("providers configured", "providers", providerNames(cfg))

	srv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           application.Handler,
		ReadHeaderTimeout: 10 * time.Second,
		// No WriteTimeout: it would truncate long-lived streaming responses.
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("llmproxy listening",
			"addr", cfg.Server.Addr,
			"dashboard", "http://localhost"+normalizeAddr(cfg.Server.Addr)+"/",
			"database", cfg.Database.URL)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining connections")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}

func newLogger(format string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	if strings.EqualFold(format, "json") {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

func providerNames(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		names = append(names, p.Name+"("+p.Type+")")
	}
	return names
}

// normalizeAddr turns a bare ":8080" into ":8080" and "0.0.0.0:8080" into
// ":8080" for a friendlier localhost dashboard link.
func normalizeAddr(addr string) string {
	if strings.HasPrefix(addr, "0.0.0.0:") {
		return addr[len("0.0.0.0"):]
	}
	if !strings.Contains(addr, ":") {
		return ":" + addr
	}
	return addr
}
