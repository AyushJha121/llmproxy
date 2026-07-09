// Package providers contains adapters that translate the gateway's canonical
// chat types to and from a specific upstream API (OpenAI, Anthropic, or a
// built-in mock used for local development and tests).
package providers

import (
	"context"

	"github.com/AyushJha121/llmproxy/internal/llm"
)

// ChunkFunc is invoked once per streamed chunk. Returning an error aborts the
// stream (for example, when the client disconnects).
type ChunkFunc func(llm.ChatChunk) error

// Provider is implemented by every upstream adapter.
type Provider interface {
	// Name returns the configured provider name (e.g. "openai").
	Name() string

	// ChatCompletion performs a non-streaming completion.
	ChatCompletion(ctx context.Context, req *llm.ChatRequest) (*llm.ChatResponse, error)

	// ChatCompletionStream performs a streaming completion, invoking onChunk for
	// each fragment. It returns the final token usage once the stream ends.
	ChatCompletionStream(ctx context.Context, req *llm.ChatRequest, onChunk ChunkFunc) (*llm.Usage, error)
}
