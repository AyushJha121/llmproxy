package gateway

import (
	"context"
	"errors"
	"testing"

	"github.com/AyushJha121/llmproxy/internal/cache"
	"github.com/AyushJha121/llmproxy/internal/config"
	"github.com/AyushJha121/llmproxy/internal/llm"
	"github.com/AyushJha121/llmproxy/internal/metrics"
	"github.com/AyushJha121/llmproxy/internal/providers"
	"github.com/AyushJha121/llmproxy/internal/router"
)

// fakeProvider fails its first failFirst calls with a retryable error, unless
// alwaysErr is set, in which case it always returns that error.
type fakeProvider struct {
	name      string
	failFirst int
	alwaysErr error
	calls     int
}

func (f *fakeProvider) Name() string { return f.name }

func (f *fakeProvider) ChatCompletion(ctx context.Context, req *llm.ChatRequest) (*llm.ChatResponse, error) {
	f.calls++
	if f.alwaysErr != nil {
		return nil, f.alwaysErr
	}
	if f.calls <= f.failFirst {
		return nil, &llm.ProviderError{Provider: f.name, StatusCode: 503, Retryable: true, Message: "transient"}
	}
	return &llm.ChatResponse{
		Model:   req.Model,
		Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "ok from " + f.name}}},
		Usage:   llm.Usage{TotalTokens: 1},
	}, nil
}

func (f *fakeProvider) ChatCompletionStream(ctx context.Context, req *llm.ChatRequest, onChunk providers.ChunkFunc) (*llm.Usage, error) {
	f.calls++
	if f.alwaysErr != nil {
		return nil, f.alwaysErr
	}
	_ = onChunk(llm.ChatChunk{Model: req.Model, Choices: []llm.ChunkChoice{{Delta: llm.Delta{Content: "hi"}}}})
	return &llm.Usage{TotalTokens: 1}, nil
}

type fakeRegistry map[string]providers.Provider

func (f fakeRegistry) Get(name string) (providers.Provider, bool) {
	p, ok := f[name]
	return p, ok
}

func newGateway(reg fakeRegistry, routes []config.RouteConfig, def []string, maxAttempts int) *Gateway {
	return New(Options{
		Router:      router.New(routes, def),
		Registry:    reg,
		Cache:       cache.New(false, 0),
		Metrics:     metrics.New(),
		MaxAttempts: maxAttempts,
	})
}

func chatReq() *llm.ChatRequest {
	return &llm.ChatRequest{Model: "m", Messages: []llm.Message{{Role: "user", Content: "hi"}}}
}

func TestChatCompletion_Success(t *testing.T) {
	p := &fakeProvider{name: "primary"}
	gw := newGateway(fakeRegistry{"primary": p}, nil, []string{"primary"}, 3)

	resp, result, err := gw.ChatCompletion(context.Background(), "k", chatReq())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Provider != "primary" {
		t.Errorf("provider = %q, want primary", result.Provider)
	}
	if got := resp.Choices[0].Message.Content; got != "ok from primary" {
		t.Errorf("content = %q", got)
	}
	if p.calls != 1 {
		t.Errorf("calls = %d, want 1", p.calls)
	}
}

func TestChatCompletion_RetriesThenSucceeds(t *testing.T) {
	p := &fakeProvider{name: "primary", failFirst: 2}
	gw := newGateway(fakeRegistry{"primary": p}, nil, []string{"primary"}, 3)

	resp, result, err := gw.ChatCompletion(context.Background(), "k", chatReq())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.calls != 3 {
		t.Errorf("calls = %d, want 3 (2 failures + 1 success)", p.calls)
	}
	if result.Attempts != 3 {
		t.Errorf("attempts = %d, want 3", result.Attempts)
	}
	if resp.Choices[0].Message.Content != "ok from primary" {
		t.Errorf("unexpected content")
	}
}

func TestChatCompletion_FailoverToSecondary(t *testing.T) {
	// Primary exhausts retries; gateway should fail over to secondary.
	primary := &fakeProvider{name: "primary", failFirst: 99}
	secondary := &fakeProvider{name: "secondary"}
	gw := newGateway(
		fakeRegistry{"primary": primary, "secondary": secondary},
		nil, []string{"primary", "secondary"}, 2,
	)

	resp, result, err := gw.ChatCompletion(context.Background(), "k", chatReq())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Provider != "secondary" {
		t.Errorf("provider = %q, want secondary", result.Provider)
	}
	if primary.calls != 2 {
		t.Errorf("primary calls = %d, want 2 (maxAttempts)", primary.calls)
	}
	if resp.Choices[0].Message.Content != "ok from secondary" {
		t.Errorf("unexpected content: %q", resp.Choices[0].Message.Content)
	}
}

func TestChatCompletion_NonRetryableDoesNotRetry(t *testing.T) {
	primary := &fakeProvider{name: "primary", alwaysErr: &llm.ProviderError{
		Provider: "primary", StatusCode: 400, Retryable: false, Message: "bad request",
	}}
	secondary := &fakeProvider{name: "secondary"}
	gw := newGateway(
		fakeRegistry{"primary": primary, "secondary": secondary},
		nil, []string{"primary", "secondary"}, 3,
	)

	_, result, err := gw.ChatCompletion(context.Background(), "k", chatReq())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if primary.calls != 1 {
		t.Errorf("primary calls = %d, want 1 (no retry on non-retryable)", primary.calls)
	}
	if result.Provider != "secondary" {
		t.Errorf("provider = %q, want secondary", result.Provider)
	}
}

func TestChatCompletion_AllProvidersFail(t *testing.T) {
	p := &fakeProvider{name: "primary", alwaysErr: &llm.ProviderError{
		Provider: "primary", StatusCode: 500, Retryable: true, Message: "down",
	}}
	gw := newGateway(fakeRegistry{"primary": p}, nil, []string{"primary"}, 2)

	_, _, err := gw.ChatCompletion(context.Background(), "k", chatReq())
	if err == nil {
		t.Fatal("expected error when all providers fail")
	}
}

func TestChatCompletion_NoRoute(t *testing.T) {
	gw := newGateway(fakeRegistry{}, nil, nil, 3)
	_, _, err := gw.ChatCompletion(context.Background(), "k", chatReq())
	if !errors.Is(err, ErrNoProviders) {
		t.Fatalf("err = %v, want ErrNoProviders", err)
	}
}

func TestChatCompletionStream_FailoverBeforeFirstChunk(t *testing.T) {
	primary := &fakeProvider{name: "primary", alwaysErr: &llm.ProviderError{
		Provider: "primary", StatusCode: 503, Retryable: true, Message: "down",
	}}
	secondary := &fakeProvider{name: "secondary"}
	gw := newGateway(
		fakeRegistry{"primary": primary, "secondary": secondary},
		nil, []string{"primary", "secondary"}, 2,
	)

	var chunks int
	result, err := gw.ChatCompletionStream(context.Background(), "k", chatReq(), func(llm.ChatChunk) error {
		chunks++
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Provider != "secondary" {
		t.Errorf("provider = %q, want secondary", result.Provider)
	}
	if chunks == 0 {
		t.Errorf("expected chunks from secondary")
	}
}
