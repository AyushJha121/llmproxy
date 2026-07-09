// Package app assembles the concrete dependency graph (store, providers, router,
// cache, gateway, server) from configuration and returns a ready-to-serve HTTP
// handler. It is shared by the main binary and integration tests.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/AyushJha121/llmproxy/internal/cache"
	"github.com/AyushJha121/llmproxy/internal/config"
	"github.com/AyushJha121/llmproxy/internal/gateway"
	"github.com/AyushJha121/llmproxy/internal/metrics"
	"github.com/AyushJha121/llmproxy/internal/providers"
	"github.com/AyushJha121/llmproxy/internal/router"
	"github.com/AyushJha121/llmproxy/internal/server"
	"github.com/AyushJha121/llmproxy/internal/store"
)

// App is a fully-wired gateway instance.
type App struct {
	Config  *config.Config
	Handler http.Handler
	Store   store.Store

	closers []func() error
}

// Build constructs the App from configuration, opening the store, seeding API
// keys, and wiring the request pipeline.
func Build(cfg *config.Config, logger *slog.Logger) (*App, error) {
	st, err := store.Open(cfg.Database.URL)
	if err != nil {
		return nil, err
	}

	if err := seedKeys(st, cfg); err != nil {
		st.Close()
		return nil, err
	}

	reg, err := providers.NewRegistry(cfg.Providers)
	if err != nil {
		st.Close()
		return nil, err
	}

	rtr := router.New(cfg.Routes, cfg.Default)
	c := cache.New(cfg.Cache.Enabled, cfg.Cache.TTL.Std())
	m := metrics.New()

	gw := gateway.New(gateway.Options{
		Router:      rtr,
		Registry:    reg,
		Cache:       c,
		Store:       st,
		Metrics:     m,
		Logger:      logger,
		MaxAttempts: cfg.Retry.MaxAttempts,
		BaseBackoff: cfg.Retry.BaseBackoff.Std(),
		MaxBackoff:  cfg.Retry.MaxBackoff.Std(),
	})

	srv := server.New(cfg, gw, st, m, logger)

	app := &App{
		Config:  cfg,
		Handler: srv.Handler(),
		Store:   st,
		closers: []func() error{
			st.Close,
			func() error { c.Close(); return nil },
		},
	}
	return app, nil
}

func seedKeys(st store.Store, cfg *config.Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, k := range cfg.APIKeys {
		if k.Key == "" {
			return fmt.Errorf("api key %q has an empty key value", k.Name)
		}
		err := st.UpsertKey(ctx, store.APIKey{
			Hash:    store.HashKey(k.Key),
			Name:    k.Name,
			RPM:     k.RPM,
			Enabled: true,
		})
		if err != nil {
			return fmt.Errorf("seed api key %q: %w", k.Name, err)
		}
	}
	return nil
}

// Close releases resources (store handle, cache janitor).
func (a *App) Close() error {
	var firstErr error
	for _, c := range a.closers {
		if err := c(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
