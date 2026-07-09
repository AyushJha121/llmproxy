package middleware

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/AyushJha121/llmproxy/internal/httpx"
	"github.com/AyushJha121/llmproxy/internal/store"
)

// Auth authenticates requests via a Bearer API key, looking up its SHA-256 hash
// in the store and attaching the resolved key to the request context.
func Auth(st store.Store, logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := bearerToken(r)
			if token == "" {
				httpx.WriteError(w, http.StatusUnauthorized, "authentication_error",
					"missing API key; provide it as 'Authorization: Bearer <key>'")
				return
			}
			key, err := st.GetKey(r.Context(), store.HashKey(token))
			if err != nil {
				logger.Error("auth lookup failed", "err", err)
				httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "authentication lookup failed")
				return
			}
			if key == nil || !key.Enabled {
				httpx.WriteError(w, http.StatusUnauthorized, "authentication_error", "invalid or disabled API key")
				return
			}
			next.ServeHTTP(w, r.WithContext(WithKey(r.Context(), key)))
		})
	}
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return strings.TrimSpace(h[len(prefix):])
	}
	return ""
}
