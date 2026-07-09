package providers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/AyushJha121/llmproxy/internal/llm"
)

// Mock is a deterministic, dependency-free provider. It lets the entire gateway
// run and be demoed without any upstream API keys, and gives tests a stable
// backend. Token usage is estimated from text length.
type Mock struct {
	name string
	// StreamDelay, if set, is the pause between streamed tokens so the demo
	// dashboard shows realistic incremental output. Tests leave it at zero.
	StreamDelay time.Duration
}

// NewMock returns a mock provider with the given name.
func NewMock(name string) *Mock { return &Mock{name: name} }

func (m *Mock) Name() string { return m.name }

// reply builds a canned assistant reply that echoes the last user message,
// making it obvious in demos that the request round-tripped through the gateway.
func (m *Mock) reply(req *llm.ChatRequest) string {
	var lastUser string
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			lastUser = req.Messages[i].Content
			break
		}
	}
	if lastUser == "" {
		lastUser = "(no user message)"
	}
	return fmt.Sprintf("This is a mock completion from llmproxy (model %q). You said: %s", req.Model, lastUser)
}

// estimateTokens approximates token count as ~4 characters per token.
func estimateTokens(s string) int {
	n := len(s) / 4
	if n < 1 && len(s) > 0 {
		n = 1
	}
	return n
}

func promptTokens(req *llm.ChatRequest) int {
	total := 0
	for _, msg := range req.Messages {
		total += estimateTokens(msg.Content) + 3
	}
	return total
}

func (m *Mock) ChatCompletion(ctx context.Context, req *llm.ChatRequest) (*llm.ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	content := m.reply(req)
	pt := promptTokens(req)
	ct := estimateTokens(content)
	return &llm.ChatResponse{
		ID:      "chatcmpl-mock-" + fmt.Sprint(time.Now().UnixNano()),
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   req.Model,
		Choices: []llm.Choice{{
			Index:        0,
			Message:      llm.Message{Role: "assistant", Content: content},
			FinishReason: "stop",
		}},
		Usage: llm.Usage{PromptTokens: pt, CompletionTokens: ct, TotalTokens: pt + ct},
	}, nil
}

func (m *Mock) ChatCompletionStream(ctx context.Context, req *llm.ChatRequest, onChunk ChunkFunc) (*llm.Usage, error) {
	content := m.reply(req)
	id := "chatcmpl-mock-" + fmt.Sprint(time.Now().UnixNano())
	created := time.Now().Unix()

	words := strings.Fields(content)
	for i, w := range words {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if m.StreamDelay > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(m.StreamDelay):
			}
		}
		delta := llm.Delta{Content: w}
		if i > 0 {
			delta.Content = " " + w
		} else {
			delta.Role = "assistant"
		}
		if err := onChunk(llm.ChatChunk{
			ID: id, Object: "chat.completion.chunk", Created: created, Model: req.Model,
			Choices: []llm.ChunkChoice{{Index: 0, Delta: delta}},
		}); err != nil {
			return nil, err
		}
	}

	stop := "stop"
	_ = onChunk(llm.ChatChunk{
		ID: id, Object: "chat.completion.chunk", Created: created, Model: req.Model,
		Choices: []llm.ChunkChoice{{Index: 0, Delta: llm.Delta{}, FinishReason: &stop}},
	})

	pt := promptTokens(req)
	ct := estimateTokens(content)
	return &llm.Usage{PromptTokens: pt, CompletionTokens: ct, TotalTokens: pt + ct}, nil
}
