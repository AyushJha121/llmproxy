package cache

import (
	"testing"
	"time"

	"github.com/AyushJha121/llmproxy/internal/llm"
)

func sampleReq() *llm.ChatRequest {
	return &llm.ChatRequest{
		Model:    "gpt-4o",
		Messages: []llm.Message{{Role: "user", Content: "hello"}},
	}
}

func TestKeyStability(t *testing.T) {
	a := Key(sampleReq())
	b := Key(sampleReq())
	if a != b {
		t.Errorf("keys for identical requests differ: %s vs %s", a, b)
	}

	// The stream flag must not affect the key.
	streamed := sampleReq()
	streamed.Stream = true
	if Key(streamed) != a {
		t.Error("stream flag changed the cache key")
	}

	// Different content must change the key.
	other := sampleReq()
	other.Messages[0].Content = "different"
	if Key(other) == a {
		t.Error("different content produced the same key")
	}
}

func TestGetSet(t *testing.T) {
	c := New(true, time.Minute)
	defer c.Close()

	key := Key(sampleReq())
	if _, ok := c.Get(key); ok {
		t.Error("expected miss on empty cache")
	}

	resp := &llm.ChatResponse{Model: "gpt-4o"}
	c.Set(key, resp)

	got, ok := c.Get(key)
	if !ok {
		t.Fatal("expected hit after set")
	}
	if got.Model != "gpt-4o" {
		t.Errorf("got model %q", got.Model)
	}
}

func TestExpiry(t *testing.T) {
	c := New(true, 20*time.Millisecond)
	defer c.Close()

	key := Key(sampleReq())
	c.Set(key, &llm.ChatResponse{Model: "gpt-4o"})
	time.Sleep(40 * time.Millisecond)

	if _, ok := c.Get(key); ok {
		t.Error("expected expired entry to be a miss")
	}
}

func TestDisabledCacheIsNoop(t *testing.T) {
	c := New(false, time.Minute)
	defer c.Close()

	key := Key(sampleReq())
	c.Set(key, &llm.ChatResponse{Model: "gpt-4o"})
	if _, ok := c.Get(key); ok {
		t.Error("disabled cache should never hit")
	}
}
