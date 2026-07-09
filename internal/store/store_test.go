package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T) Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestHashKeyStable(t *testing.T) {
	if HashKey("sk-abc") != HashKey("sk-abc") {
		t.Error("hash not stable")
	}
	if HashKey("sk-abc") == HashKey("sk-def") {
		t.Error("distinct keys collided")
	}
}

func TestKeyRoundTrip(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	hash := HashKey("sk-test")
	if err := st.UpsertKey(ctx, APIKey{Hash: hash, Name: "dev", RPM: 60, Enabled: true}); err != nil {
		t.Fatalf("UpsertKey: %v", err)
	}

	got, err := st.GetKey(ctx, hash)
	if err != nil {
		t.Fatalf("GetKey: %v", err)
	}
	if got == nil {
		t.Fatal("expected key, got nil")
	}
	if got.Name != "dev" || got.RPM != 60 || !got.Enabled {
		t.Errorf("unexpected key: %+v", got)
	}

	// Upsert should update in place, not duplicate.
	if err := st.UpsertKey(ctx, APIKey{Hash: hash, Name: "dev2", RPM: 120, Enabled: false}); err != nil {
		t.Fatalf("UpsertKey update: %v", err)
	}
	got, _ = st.GetKey(ctx, hash)
	if got.Name != "dev2" || got.RPM != 120 || got.Enabled {
		t.Errorf("update not applied: %+v", got)
	}

	keys, err := st.ListKeys(ctx)
	if err != nil {
		t.Fatalf("ListKeys: %v", err)
	}
	if len(keys) != 1 {
		t.Errorf("ListKeys len = %d, want 1", len(keys))
	}
}

func TestGetKeyMissing(t *testing.T) {
	st := newTestStore(t)
	got, err := st.GetKey(context.Background(), HashKey("nope"))
	if err != nil {
		t.Fatalf("GetKey: %v", err)
	}
	if got != nil {
		t.Errorf("expected nil for missing key, got %+v", got)
	}
}

func TestUsageAndStats(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	records := []UsageRecord{
		{KeyName: "dev", Model: "gpt-4o", Provider: "openai", TotalTokens: 100, CostUSD: 0.01, Status: "success"},
		{KeyName: "dev", Model: "gpt-4o", Provider: "openai", TotalTokens: 50, CostUSD: 0.005, Status: "success"},
		{KeyName: "dev", Model: "claude-3-5-sonnet", Provider: "anthropic", TotalTokens: 200, CostUSD: 0.02, Status: "success"},
	}
	for _, r := range records {
		if err := st.RecordUsage(ctx, r); err != nil {
			t.Fatalf("RecordUsage: %v", err)
		}
	}

	stats, err := st.Stats(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.TotalRequests != 3 {
		t.Errorf("TotalRequests = %d, want 3", stats.TotalRequests)
	}
	if stats.TotalTokens != 350 {
		t.Errorf("TotalTokens = %d, want 350", stats.TotalTokens)
	}
	if stats.TotalCostUSD < 0.0349 || stats.TotalCostUSD > 0.0351 {
		t.Errorf("TotalCostUSD = %v, want ~0.035", stats.TotalCostUSD)
	}
	if len(stats.ByModel) != 2 {
		t.Errorf("ByModel groups = %d, want 2", len(stats.ByModel))
	}
	// gpt-4o has 2 requests and should sort first (ORDER BY count DESC).
	if stats.ByModel[0].Name != "gpt-4o" || stats.ByModel[0].Requests != 2 {
		t.Errorf("top model = %+v, want gpt-4o with 2 requests", stats.ByModel[0])
	}

	recent, err := st.RecentRequests(ctx, 10)
	if err != nil {
		t.Fatalf("RecentRequests: %v", err)
	}
	if len(recent) != 3 {
		t.Errorf("recent len = %d, want 3", len(recent))
	}
	// Most recent first (highest id).
	if recent[0].Model != "claude-3-5-sonnet" {
		t.Errorf("most recent model = %q, want claude-3-5-sonnet", recent[0].Model)
	}
}

func TestStatsWindowExcludesOld(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	old := UsageRecord{KeyName: "dev", Model: "gpt-4o", Provider: "openai", TotalTokens: 10, Status: "success",
		Timestamp: time.Now().Add(-48 * time.Hour)}
	if err := st.RecordUsage(ctx, old); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}

	stats, err := st.Stats(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.TotalRequests != 0 {
		t.Errorf("TotalRequests = %d, want 0 (old record excluded)", stats.TotalRequests)
	}
}
