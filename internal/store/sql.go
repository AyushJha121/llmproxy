package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	// Database drivers, registered for side effects.
	_ "github.com/jackc/pgx/v5/stdlib" // "pgx"
	_ "modernc.org/sqlite"             // "sqlite"
)

type sqlStore struct {
	db     *sql.DB
	driver string
}

// Open connects to the store described by url. A "postgres://" URL uses the pgx
// driver; anything else is treated as a SQLite file path. The schema is created
// on first use.
func Open(url string) (Store, error) {
	driver, dsn := driverAndDSN(url)
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s store: %w", driver, err)
	}
	if driver == "sqlite" {
		// Serialize access so concurrent writes never hit "database is locked".
		db.SetMaxOpenConns(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping %s store: %w", driver, err)
	}

	s := &sqlStore{db: db, driver: driver}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *sqlStore) migrate(ctx context.Context) error {
	var stmts []string
	if s.driver == "pgx" {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS api_keys (
				hash TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				rpm INTEGER NOT NULL DEFAULT 0,
				enabled INTEGER NOT NULL DEFAULT 1,
				created_at BIGINT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS usage_logs (
				id BIGSERIAL PRIMARY KEY,
				ts BIGINT NOT NULL,
				key_name TEXT NOT NULL,
				model TEXT NOT NULL,
				provider TEXT NOT NULL,
				prompt_tokens INTEGER NOT NULL,
				completion_tokens INTEGER NOT NULL,
				total_tokens INTEGER NOT NULL,
				cost_usd DOUBLE PRECISION NOT NULL,
				latency_ms BIGINT NOT NULL,
				status TEXT NOT NULL,
				cached INTEGER NOT NULL DEFAULT 0,
				error TEXT NOT NULL DEFAULT ''
			)`,
			`CREATE INDEX IF NOT EXISTS idx_usage_ts ON usage_logs(ts)`,
		}
	} else {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS api_keys (
				hash TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				rpm INTEGER NOT NULL DEFAULT 0,
				enabled INTEGER NOT NULL DEFAULT 1,
				created_at INTEGER NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS usage_logs (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				ts INTEGER NOT NULL,
				key_name TEXT NOT NULL,
				model TEXT NOT NULL,
				provider TEXT NOT NULL,
				prompt_tokens INTEGER NOT NULL,
				completion_tokens INTEGER NOT NULL,
				total_tokens INTEGER NOT NULL,
				cost_usd REAL NOT NULL,
				latency_ms INTEGER NOT NULL,
				status TEXT NOT NULL,
				cached INTEGER NOT NULL DEFAULT 0,
				error TEXT NOT NULL DEFAULT ''
			)`,
			`CREATE INDEX IF NOT EXISTS idx_usage_ts ON usage_logs(ts)`,
		}
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	return nil
}

func (s *sqlStore) GetKey(ctx context.Context, hash string) (*APIKey, error) {
	q := rebind(s.driver, `SELECT hash, name, rpm, enabled, created_at FROM api_keys WHERE hash = ?`)
	var (
		k          APIKey
		enabled    int
		createdSec int64
	)
	err := s.db.QueryRowContext(ctx, q, hash).Scan(&k.Hash, &k.Name, &k.RPM, &enabled, &createdSec)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	k.Enabled = enabled != 0
	k.CreatedAt = time.Unix(createdSec, 0).UTC()
	return &k, nil
}

func (s *sqlStore) ListKeys(ctx context.Context) ([]APIKey, error) {
	q := rebind(s.driver, `SELECT hash, name, rpm, enabled, created_at FROM api_keys ORDER BY created_at`)
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var keys []APIKey
	for rows.Next() {
		var (
			k          APIKey
			enabled    int
			createdSec int64
		)
		if err := rows.Scan(&k.Hash, &k.Name, &k.RPM, &enabled, &createdSec); err != nil {
			return nil, err
		}
		k.Enabled = enabled != 0
		k.CreatedAt = time.Unix(createdSec, 0).UTC()
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

func (s *sqlStore) UpsertKey(ctx context.Context, key APIKey) error {
	if key.CreatedAt.IsZero() {
		key.CreatedAt = time.Now().UTC()
	}
	q := rebind(s.driver, `INSERT INTO api_keys (hash, name, rpm, enabled, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (hash) DO UPDATE SET name = excluded.name, rpm = excluded.rpm, enabled = excluded.enabled`)
	_, err := s.db.ExecContext(ctx, q, key.Hash, key.Name, key.RPM, boolToInt(key.Enabled), key.CreatedAt.Unix())
	return err
}

func (s *sqlStore) RecordUsage(ctx context.Context, rec UsageRecord) error {
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	q := rebind(s.driver, `INSERT INTO usage_logs
		(ts, key_name, model, provider, prompt_tokens, completion_tokens, total_tokens, cost_usd, latency_ms, status, cached, error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	_, err := s.db.ExecContext(ctx, q,
		rec.Timestamp.Unix(), rec.KeyName, rec.Model, rec.Provider,
		rec.PromptTokens, rec.CompletionTokens, rec.TotalTokens,
		rec.CostUSD, rec.LatencyMS, rec.Status, boolToInt(rec.Cached), rec.Error)
	return err
}

func (s *sqlStore) Stats(ctx context.Context, since time.Time) (*Stats, error) {
	sinceSec := since.Unix()
	stats := &Stats{}

	totalQ := rebind(s.driver, `SELECT COUNT(*), COALESCE(SUM(total_tokens), 0), COALESCE(SUM(cost_usd), 0)
		FROM usage_logs WHERE ts >= ?`)
	if err := s.db.QueryRowContext(ctx, totalQ, sinceSec).
		Scan(&stats.TotalRequests, &stats.TotalTokens, &stats.TotalCostUSD); err != nil {
		return nil, err
	}

	var err error
	if stats.ByModel, err = s.groupStats(ctx, "model", sinceSec); err != nil {
		return nil, err
	}
	if stats.ByProvider, err = s.groupStats(ctx, "provider", sinceSec); err != nil {
		return nil, err
	}
	return stats, nil
}

func (s *sqlStore) groupStats(ctx context.Context, column string, sinceSec int64) ([]GroupStat, error) {
	// column is a fixed internal identifier ("model" or "provider"), never user input.
	q := rebind(s.driver, fmt.Sprintf(`SELECT %s, COUNT(*), COALESCE(SUM(total_tokens), 0), COALESCE(SUM(cost_usd), 0)
		FROM usage_logs WHERE ts >= ? GROUP BY %s ORDER BY COUNT(*) DESC`, column, column))
	rows, err := s.db.QueryContext(ctx, q, sinceSec)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []GroupStat
	for rows.Next() {
		var g GroupStat
		if err := rows.Scan(&g.Name, &g.Requests, &g.Tokens, &g.CostUSD); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *sqlStore) RecentRequests(ctx context.Context, limit int) ([]UsageRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	q := rebind(s.driver, `SELECT id, ts, key_name, model, provider, prompt_tokens, completion_tokens,
		total_tokens, cost_usd, latency_ms, status, cached, error
		FROM usage_logs ORDER BY id DESC LIMIT ?`)
	rows, err := s.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []UsageRecord
	for rows.Next() {
		var (
			r      UsageRecord
			tsSec  int64
			cached int
		)
		if err := rows.Scan(&r.ID, &tsSec, &r.KeyName, &r.Model, &r.Provider,
			&r.PromptTokens, &r.CompletionTokens, &r.TotalTokens,
			&r.CostUSD, &r.LatencyMS, &r.Status, &cached, &r.Error); err != nil {
			return nil, err
		}
		r.Timestamp = time.Unix(tsSec, 0).UTC()
		r.Cached = cached != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *sqlStore) Close() error { return s.db.Close() }
