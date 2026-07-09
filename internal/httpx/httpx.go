// Package httpx holds small HTTP helpers shared by the server and middleware:
// JSON writing and OpenAI-shaped error responses.
package httpx

import (
	"encoding/json"
	"net/http"

	"github.com/AyushJha121/llmproxy/internal/llm"
)

// WriteJSON writes v as an indented JSON response with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// WriteError writes an OpenAI-compatible error body: {"error": {...}}.
func WriteError(w http.ResponseWriter, status int, errType, message string) {
	WriteJSON(w, status, llm.ErrorResponse{
		Error: llm.APIError{Message: message, Type: errType},
	})
}
