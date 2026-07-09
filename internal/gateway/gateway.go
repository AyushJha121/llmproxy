// Package gateway is the orchestration core: it resolves a request to provider
// candidates, serves from cache when possible, retries and fails over on
// transient upstream errors, and records usage and metrics for every outcome.
package gateway

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/AyushJha121/llmproxy/internal/cache"
	"github.com/AyushJha121/llmproxy/internal/llm"
	"github.com/AyushJha121/llmproxy/internal/metrics"
	"github.com/AyushJha121/llmproxy/internal/providers"
	"github.com/AyushJha121/llmproxy/internal/router"
	"github.com/AyushJha121/llmproxy/internal/store"
	"github.com/AyushJha121/llmproxy/internal/usage"
)

// ErrNoProviders indicates no provider could serve the requested model.
var ErrNoProviders = errors.New("no providers available for model")

// ProviderRegistry looks up a provider by name. *providers.Registry satisfies it;
// tests supply fakes.
type ProviderRegistry interface {
	Get(name string) (providers.Provider, bool)
}

// Options configures a Gateway.
type Options struct {
	Router      *router.Router
	Registry    ProviderRegistry
	Cache       *cache.Cache
	Store       store.Store
	Metrics     *metrics.Metrics
	Logger      *slog.Logger
	MaxAttempts int
	BaseBackoff time.Duration
	MaxBackoff  time.Duration
}

// Gateway coordinates routing, resilience, caching, and accounting.
type Gateway struct {
	opts Options
}

// Result carries metadata about how a request was served, for response headers
// and logging.
type Result struct {
	Provider string
	Cached   bool
	Attempts int
}

// New constructs a Gateway.
func New(opts Options) *Gateway {
	if opts.MaxAttempts < 1 {
		opts.MaxAttempts = 1
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Gateway{opts: opts}
}

// ChatCompletion serves a non-streaming request, using the cache when possible
// and failing over across provider candidates on transient errors.
func (g *Gateway) ChatCompletion(ctx context.Context, keyName string, req *llm.ChatRequest) (*llm.ChatResponse, Result, error) {
	start := time.Now()

	candidates := g.opts.Router.Resolve(req.Model)
	if len(candidates) == 0 {
		return nil, Result{}, ErrNoProviders
	}

	cacheKey := cache.Key(req)
	if resp, ok := g.opts.Cache.Get(cacheKey); ok {
		g.record(keyName, resp.Model, "cache", resp.Usage, start, "success", true, "")
		return resp, Result{Provider: "cache", Cached: true}, nil
	}

	var lastErr error
	lastProvider := ""
	for _, name := range candidates {
		p, ok := g.opts.Registry.Get(name)
		if !ok {
			lastErr = ErrNoProviders
			continue
		}
		lastProvider = name

		resp, attempts, err := g.callWithRetry(ctx, p, req)
		if err == nil {
			model := resp.Model
			if model == "" {
				model = req.Model
			}
			g.opts.Cache.Set(cacheKey, resp)
			g.record(keyName, model, p.Name(), resp.Usage, start, "success", false, "")
			return resp, Result{Provider: p.Name(), Attempts: attempts}, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break // client gone or deadline exceeded; don't try further providers
		}
		g.opts.Logger.Warn("provider failed, trying next candidate",
			"provider", name, "model", req.Model, "err", err)
	}

	g.record(keyName, req.Model, lastProvider, llm.Usage{}, start, "error", false, errString(lastErr))
	return nil, Result{Provider: lastProvider}, lastErr
}

// ChatCompletionStream serves a streaming request. Failover is only possible
// before the first chunk is delivered; once bytes are on the wire, a mid-stream
// error is surfaced as-is.
func (g *Gateway) ChatCompletionStream(ctx context.Context, keyName string, req *llm.ChatRequest, onChunk providers.ChunkFunc) (Result, error) {
	start := time.Now()

	candidates := g.opts.Router.Resolve(req.Model)
	if len(candidates) == 0 {
		return Result{}, ErrNoProviders
	}

	var lastErr error
	lastProvider := ""
	for _, name := range candidates {
		p, ok := g.opts.Registry.Get(name)
		if !ok {
			lastErr = ErrNoProviders
			continue
		}
		lastProvider = name

		started := false
		wrapped := func(chunk llm.ChatChunk) error {
			started = true
			return onChunk(chunk)
		}

		u, err := p.ChatCompletionStream(ctx, req, wrapped)
		if err == nil {
			usageVal := llm.Usage{}
			if u != nil {
				usageVal = *u
			}
			g.record(keyName, req.Model, p.Name(), usageVal, start, "success", false, "")
			return Result{Provider: p.Name()}, nil
		}
		lastErr = err
		if started || ctx.Err() != nil {
			g.record(keyName, req.Model, p.Name(), llm.Usage{}, start, "error", false, errString(err))
			return Result{Provider: p.Name()}, err
		}
		g.opts.Logger.Warn("stream provider failed before first chunk, trying next",
			"provider", name, "model", req.Model, "err", err)
	}

	g.record(keyName, req.Model, lastProvider, llm.Usage{}, start, "error", false, errString(lastErr))
	return Result{Provider: lastProvider}, lastErr
}

// callWithRetry invokes a provider with exponential backoff on retryable errors.
func (g *Gateway) callWithRetry(ctx context.Context, p providers.Provider, req *llm.ChatRequest) (*llm.ChatResponse, int, error) {
	var lastErr error
	for attempt := 1; attempt <= g.opts.MaxAttempts; attempt++ {
		resp, err := p.ChatCompletion(ctx, req)
		if err == nil {
			return resp, attempt, nil
		}
		lastErr = err

		if !retryable(err) || attempt == g.opts.MaxAttempts {
			return nil, attempt, err
		}
		if err := g.sleepBackoff(ctx, attempt); err != nil {
			return nil, attempt, err
		}
	}
	return nil, g.opts.MaxAttempts, lastErr
}

func (g *Gateway) sleepBackoff(ctx context.Context, attempt int) error {
	backoff := g.opts.BaseBackoff << (attempt - 1) // exponential
	if g.opts.MaxBackoff > 0 && backoff > g.opts.MaxBackoff {
		backoff = g.opts.MaxBackoff
	}
	if backoff <= 0 {
		return nil
	}
	timer := time.NewTimer(backoff)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// record persists usage and updates metrics. It uses a background context so the
// outcome is still logged even if the client disconnected mid-request.
func (g *Gateway) record(keyName, model, provider string, u llm.Usage, start time.Time, status string, cached bool, errMsg string) {
	cost := usage.Cost(model, u)
	latency := time.Since(start).Milliseconds()

	if g.opts.Metrics != nil {
		g.opts.Metrics.Observe(provider, model, status, u.TotalTokens, cost)
	}
	if g.opts.Store == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec := store.UsageRecord{
		Timestamp:        time.Now().UTC(),
		KeyName:          keyName,
		Model:            model,
		Provider:         provider,
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      u.TotalTokens,
		CostUSD:          cost,
		LatencyMS:        latency,
		Status:           status,
		Cached:           cached,
		Error:            errMsg,
	}
	if err := g.opts.Store.RecordUsage(ctx, rec); err != nil {
		g.opts.Logger.Error("record usage", "err", err)
	}
}

func retryable(err error) bool {
	var pe *llm.ProviderError
	if errors.As(err, &pe) {
		return pe.Retryable
	}
	return false
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
