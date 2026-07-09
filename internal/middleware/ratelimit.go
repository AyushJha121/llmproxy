package middleware

import (
	"net/http"
	"sync"

	"golang.org/x/time/rate"

	"github.com/AyushJha121/llmproxy/internal/httpx"
)

// RateLimiter enforces a per-key request rate using token buckets. Each API key
// gets its own limiter derived from its configured requests-per-minute.
type RateLimiter struct {
	mu       sync.Mutex
	limiters map[string]*rate.Limiter
	burst    int
}

// NewRateLimiter creates a limiter registry with the given burst allowance.
func NewRateLimiter(burst int) *RateLimiter {
	if burst < 1 {
		burst = 1
	}
	return &RateLimiter{limiters: make(map[string]*rate.Limiter), burst: burst}
}

func (rl *RateLimiter) limiterFor(hash string, rpm int) *rate.Limiter {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if l, ok := rl.limiters[hash]; ok {
		return l
	}
	limit := rate.Inf // rpm <= 0 means unlimited
	if rpm > 0 {
		limit = rate.Limit(float64(rpm) / 60.0)
	}
	l := rate.NewLimiter(limit, rl.burst)
	rl.limiters[hash] = l
	return l
}

// Middleware enforces the rate limit. It must run after Auth so the key is on
// the context.
func (rl *RateLimiter) Middleware() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key, ok := KeyFromContext(r.Context())
			if !ok {
				next.ServeHTTP(w, r) // no key context: nothing to limit
				return
			}
			if !rl.limiterFor(key.Hash, key.RPM).Allow() {
				w.Header().Set("Retry-After", "1")
				httpx.WriteError(w, http.StatusTooManyRequests, "rate_limit_error",
					"rate limit exceeded for this API key")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
