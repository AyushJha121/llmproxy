// Package cache provides a small in-memory response cache for identical
// non-streaming completion requests, keyed by a hash of the canonical request.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/AyushJha121/llmproxy/internal/llm"
)

type entry struct {
	resp      *llm.ChatResponse
	expiresAt time.Time
}

// Cache is a TTL-bounded, concurrency-safe response cache.
type Cache struct {
	mu      sync.RWMutex
	items   map[string]entry
	ttl     time.Duration
	enabled bool
	stop    chan struct{}
}

// New creates a cache with the given TTL. When enabled is false, all operations
// are no-ops so callers need no conditional logic.
func New(enabled bool, ttl time.Duration) *Cache {
	c := &Cache{
		items:   make(map[string]entry),
		ttl:     ttl,
		enabled: enabled,
		stop:    make(chan struct{}),
	}
	if enabled {
		go c.janitor()
	}
	return c
}

// Key derives a stable cache key from the semantically relevant fields of a
// request. The stream flag is deliberately excluded so a cached non-streaming
// response can seed future lookups regardless of transport.
func Key(req *llm.ChatRequest) string {
	keyReq := struct {
		Model       string        `json:"model"`
		Messages    []llm.Message `json:"messages"`
		Temperature *float64      `json:"temperature,omitempty"`
		TopP        *float64      `json:"top_p,omitempty"`
		MaxTokens   *int          `json:"max_tokens,omitempty"`
		Stop        []string      `json:"stop,omitempty"`
	}{
		Model:       req.Model,
		Messages:    req.Messages,
		Temperature: req.Temperature,
		TopP:        req.TopP,
		MaxTokens:   req.MaxTokens,
		Stop:        []string(req.Stop),
	}
	raw, _ := json.Marshal(keyReq)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Get returns a cached response and whether it was a live (non-expired) hit.
func (c *Cache) Get(key string) (*llm.ChatResponse, bool) {
	if !c.enabled {
		return nil, false
	}
	c.mu.RLock()
	e, ok := c.items[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.expiresAt) {
		return nil, false
	}
	return e.resp, true
}

// Set stores a response under key with the configured TTL.
func (c *Cache) Set(key string, resp *llm.ChatResponse) {
	if !c.enabled {
		return
	}
	c.mu.Lock()
	c.items[key] = entry{resp: resp, expiresAt: time.Now().Add(c.ttl)}
	c.mu.Unlock()
}

// Close stops the background janitor.
func (c *Cache) Close() {
	if c.enabled {
		close(c.stop)
	}
}

func (c *Cache) janitor() {
	ticker := time.NewTicker(c.ttl)
	defer ticker.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-ticker.C:
			now := time.Now()
			c.mu.Lock()
			for k, e := range c.items {
				if now.After(e.expiresAt) {
					delete(c.items, k)
				}
			}
			c.mu.Unlock()
		}
	}
}
