// Package store persists API keys and per-request usage, and computes aggregate
// stats for the dashboard. It targets both SQLite (the zero-config default) and
// Postgres through database/sql, sharing DML across drivers via placeholder
// rebinding and keeping the small dialect differences in the schema.
package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// APIKey is a client credential and its per-key rate limit.
type APIKey struct {
	Hash      string    `json:"-"`
	Name      string    `json:"name"`
	RPM       int       `json:"rpm"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
}

// UsageRecord is one logged request outcome.
type UsageRecord struct {
	ID               int64     `json:"id"`
	Timestamp        time.Time `json:"timestamp"`
	KeyName          string    `json:"key_name"`
	Model            string    `json:"model"`
	Provider         string    `json:"provider"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	TotalTokens      int       `json:"total_tokens"`
	CostUSD          float64   `json:"cost_usd"`
	LatencyMS        int64     `json:"latency_ms"`
	Status           string    `json:"status"`
	Cached           bool      `json:"cached"`
	Error            string    `json:"error,omitempty"`
}

// GroupStat is an aggregate row grouped by model or provider.
type GroupStat struct {
	Name     string  `json:"name"`
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
	CostUSD  float64 `json:"cost_usd"`
}

// Stats is the aggregate view rendered by the dashboard.
type Stats struct {
	TotalRequests int64       `json:"total_requests"`
	TotalTokens   int64       `json:"total_tokens"`
	TotalCostUSD  float64     `json:"total_cost_usd"`
	ByModel       []GroupStat `json:"by_model"`
	ByProvider    []GroupStat `json:"by_provider"`
}

// Store is the persistence contract, allowing the backend to be swapped or
// mocked in tests.
type Store interface {
	GetKey(ctx context.Context, hash string) (*APIKey, error)
	ListKeys(ctx context.Context) ([]APIKey, error)
	UpsertKey(ctx context.Context, key APIKey) error
	RecordUsage(ctx context.Context, rec UsageRecord) error
	Stats(ctx context.Context, since time.Time) (*Stats, error)
	RecentRequests(ctx context.Context, limit int) ([]UsageRecord, error)
	Close() error
}

// HashKey returns the hex SHA-256 of a plaintext key. Only hashes are stored.
func HashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// rebind rewrites "?" placeholders to "$N" for the pgx driver; SQLite uses "?".
func rebind(driver, query string) string {
	if driver != "pgx" {
		return query
	}
	var b strings.Builder
	n := 0
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
			continue
		}
		b.WriteByte(query[i])
	}
	return b.String()
}

func driverAndDSN(url string) (driver, dsn string) {
	if strings.HasPrefix(url, "postgres://") || strings.HasPrefix(url, "postgresql://") {
		return "pgx", url
	}
	dsn = url
	if !strings.Contains(dsn, "?") {
		dsn += "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	}
	return "sqlite", dsn
}
