package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/AyushJha121/llmproxy/internal/gateway"
	"github.com/AyushJha121/llmproxy/internal/httpx"
	"github.com/AyushJha121/llmproxy/internal/llm"
	"github.com/AyushJha121/llmproxy/internal/middleware"
	"github.com/AyushJha121/llmproxy/internal/usage"
)

const maxRequestBytes = 1 << 20 // 1 MiB

func (s *Server) keyName(ctx context.Context) string {
	if key, ok := middleware.KeyFromContext(ctx); ok {
		return key.Name
	}
	return "unknown"
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req llm.ChatRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	if err := dec.Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body: "+err.Error())
		return
	}
	if req.Model == "" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_request_error", "'model' is required")
		return
	}
	if len(req.Messages) == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_request_error", "'messages' must not be empty")
		return
	}

	keyName := s.keyName(r.Context())
	if req.Stream {
		s.handleChatStream(w, r, keyName, &req)
		return
	}

	resp, result, err := s.gw.ChatCompletion(r.Context(), keyName, &req)
	if err != nil {
		writeGatewayError(w, err)
		return
	}
	w.Header().Set("X-LLMProxy-Provider", result.Provider)
	if result.Cached {
		w.Header().Set("X-Cache", "HIT")
	} else {
		w.Header().Set("X-Cache", "MISS")
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request, keyName string, req *llm.ChatRequest) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // disable proxy buffering

	rc := http.NewResponseController(w)
	sentAny := false

	onChunk := func(chunk llm.ChatChunk) error {
		data, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		sentAny = true
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return err
		}
		return rc.Flush()
	}

	_, err := s.gw.ChatCompletionStream(r.Context(), keyName, req, onChunk)
	if err != nil {
		if !sentAny {
			// Nothing written yet: emit a proper HTTP error instead of an SSE frame.
			writeGatewayError(w, err)
			return
		}
		// Mid-stream failure: surface it as an SSE error event, then close.
		errData, _ := json.Marshal(llm.ErrorResponse{Error: llm.APIError{
			Message: err.Error(), Type: "upstream_error",
		}})
		fmt.Fprintf(w, "data: %s\n\n", errData)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	_ = rc.Flush()
}

type modelObject struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by"`
}

type modelList struct {
	Object string        `json:"object"`
	Data   []modelObject `json:"data"`
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	seen := map[string]bool{}
	list := modelList{Object: "list"}
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		list.Data = append(list.Data, modelObject{ID: id, Object: "model", OwnedBy: "llmproxy"})
	}
	for _, m := range usage.KnownModels() {
		add(m)
	}
	for _, route := range s.cfg.Routes {
		add(route.Model)
	}
	add("mock-model")
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	hours := 24
	if v := r.URL.Query().Get("hours"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			hours = n
		}
	}
	since := time.Now().Add(-time.Duration(hours) * time.Hour)
	stats, err := s.store.Stats(r.Context(), since)
	if err != nil {
		s.logger.Error("stats query failed", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "failed to load stats")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, stats)
}

func (s *Server) handleRecent(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 200 {
		limit = 200
	}
	recs, err := s.store.RecentRequests(r.Context(), limit)
	if err != nil {
		s.logger.Error("recent query failed", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "failed to load requests")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"requests": recs})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, s.metrics.Render())
}

// writeGatewayError maps internal errors to OpenAI-shaped HTTP error responses.
func writeGatewayError(w http.ResponseWriter, err error) {
	if errors.Is(err, gateway.ErrNoProviders) {
		httpx.WriteError(w, http.StatusNotFound, "model_not_found",
			"no provider is configured to serve the requested model")
		return
	}
	var pe *llm.ProviderError
	if errors.As(err, &pe) {
		status := pe.StatusCode
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		httpx.WriteError(w, status, "upstream_error", pe.Message)
		return
	}
	httpx.WriteError(w, http.StatusBadGateway, "upstream_error", err.Error())
}
