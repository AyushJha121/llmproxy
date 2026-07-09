package app

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AyushJha121/llmproxy/internal/config"
)

const testKey = "sk-test-key"

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	cfg := config.Default()
	cfg.Database.URL = filepath.Join(t.TempDir(), "e2e.db")
	cfg.APIKeys = []config.APIKeyConfig{{Name: "test", Key: testKey, RPM: 10000}}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	application, err := Build(cfg, logger)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	ts := httptest.NewServer(application.Handler)
	t.Cleanup(func() {
		ts.Close()
		application.Close()
	})
	return ts
}

func post(t *testing.T, ts *httptest.Server, path, key, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestE2E_ChatCompletion(t *testing.T) {
	ts := newTestServer(t)
	resp := post(t, ts, "/v1/chat/completions", testKey,
		`{"model":"mock-model","messages":[{"role":"user","content":"ping"}]}`)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("X-LLMProxy-Provider") != "mock" {
		t.Errorf("provider header = %q", resp.Header.Get("X-LLMProxy-Provider"))
	}

	var out struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Choices) == 0 || !strings.Contains(out.Choices[0].Message.Content, "mock") {
		t.Errorf("unexpected content: %+v", out.Choices)
	}
	if out.Usage.TotalTokens == 0 {
		t.Error("expected non-zero token usage")
	}
}

func TestE2E_AuthRequired(t *testing.T) {
	ts := newTestServer(t)

	resp := post(t, ts, "/v1/chat/completions", "",
		`{"model":"mock-model","messages":[{"role":"user","content":"hi"}]}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no key: status = %d, want 401", resp.StatusCode)
	}

	resp = post(t, ts, "/v1/chat/completions", "sk-wrong",
		`{"model":"mock-model","messages":[{"role":"user","content":"hi"}]}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("bad key: status = %d, want 401", resp.StatusCode)
	}
}

func TestE2E_Validation(t *testing.T) {
	ts := newTestServer(t)

	resp := post(t, ts, "/v1/chat/completions", testKey, `{"messages":[{"role":"user","content":"hi"}]}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing model: status = %d, want 400", resp.StatusCode)
	}

	resp = post(t, ts, "/v1/chat/completions", testKey, `{"model":"mock-model","messages":[]}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("empty messages: status = %d, want 400", resp.StatusCode)
	}
}

func TestE2E_Streaming(t *testing.T) {
	ts := newTestServer(t)
	resp := post(t, ts, "/v1/chat/completions", testKey,
		`{"model":"mock-model","stream":true,"messages":[{"role":"user","content":"stream"}]}`)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("content-type = %q, want text/event-stream", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	s := string(body)
	if !strings.Contains(s, "data: ") {
		t.Error("expected SSE data frames")
	}
	if !strings.Contains(s, "[DONE]") {
		t.Error("expected [DONE] sentinel")
	}
}

func TestE2E_StatsAndMetrics(t *testing.T) {
	ts := newTestServer(t)

	// Generate some traffic.
	for i := 0; i < 3; i++ {
		resp := post(t, ts, "/v1/chat/completions", testKey,
			`{"model":"mock-model","messages":[{"role":"user","content":"traffic"}]}`)
		resp.Body.Close()
	}

	// Stats.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/admin/stats", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var stats struct {
		TotalRequests int64 `json:"total_requests"`
	}
	json.NewDecoder(resp.Body).Decode(&stats)
	resp.Body.Close()
	if stats.TotalRequests < 3 {
		t.Errorf("total_requests = %d, want >= 3", stats.TotalRequests)
	}

	// Metrics (public).
	mresp, err := http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	mbody, _ := io.ReadAll(mresp.Body)
	mresp.Body.Close()
	if !strings.Contains(string(mbody), "llmproxy_requests_total") {
		t.Error("expected llmproxy_requests_total in metrics")
	}
}
