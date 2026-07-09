package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/AyushJha121/llmproxy/internal/llm"
)

const (
	anthropicVersion       = "2023-06-01"
	anthropicDefaultTokens = 1024
)

// Anthropic adapts the Anthropic Messages API to the gateway's canonical,
// OpenAI-shaped types. It maps system messages to Anthropic's top-level
// "system" field, translates the response content blocks back to a single
// string, and reconciles the two APIs' differing streaming event models.
type Anthropic struct {
	name    string
	baseURL string
	apiKey  string
	client  *http.Client
}

// NewAnthropic builds an Anthropic provider. baseURL defaults to the public API
// root when empty.
func NewAnthropic(name, baseURL, apiKey string, client *http.Client) *Anthropic {
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	return &Anthropic{
		name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		client:  client,
	}
}

func (a *Anthropic) Name() string { return a.name }

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicRequest struct {
	Model         string             `json:"model"`
	System        string             `json:"system,omitempty"`
	Messages      []anthropicMessage `json:"messages"`
	MaxTokens     int                `json:"max_tokens"`
	Temperature   *float64           `json:"temperature,omitempty"`
	TopP          *float64           `json:"top_p,omitempty"`
	StopSequences []string           `json:"stop_sequences,omitempty"`
	Stream        bool               `json:"stream,omitempty"`
}

type anthropicUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

type anthropicResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string         `json:"stop_reason"`
	Usage      anthropicUsage `json:"usage"`
}

// translateRequest converts a canonical request into Anthropic's wire format,
// hoisting system messages and defaulting the required max_tokens field.
func (a *Anthropic) translateRequest(req *llm.ChatRequest, stream bool) anthropicRequest {
	var systemParts []string
	msgs := make([]anthropicMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		if m.Role == "system" {
			systemParts = append(systemParts, m.Content)
			continue
		}
		msgs = append(msgs, anthropicMessage{Role: m.Role, Content: m.Content})
	}

	maxTokens := anthropicDefaultTokens
	if req.MaxTokens != nil && *req.MaxTokens > 0 {
		maxTokens = *req.MaxTokens
	}

	return anthropicRequest{
		Model:         req.Model,
		System:        strings.Join(systemParts, "\n\n"),
		Messages:      msgs,
		MaxTokens:     maxTokens,
		Temperature:   req.Temperature,
		TopP:          req.TopP,
		StopSequences: []string(req.Stop),
		Stream:        stream,
	}
}

func (a *Anthropic) newHTTPRequest(ctx context.Context, body any) (*http.Request, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", a.apiKey)
	httpReq.Header.Set("anthropic-version", anthropicVersion)
	return httpReq, nil
}

func (a *Anthropic) ChatCompletion(ctx context.Context, req *llm.ChatRequest) (*llm.ChatResponse, error) {
	httpReq, err := a.newHTTPRequest(ctx, a.translateRequest(req, false))
	if err != nil {
		return nil, a.wrapErr(0, "build request", err)
	}
	resp, err := a.client.Do(httpReq)
	if err != nil {
		return nil, a.wrapErr(0, "request failed", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, a.errorFromResponse(resp)
	}

	var ar anthropicResponse
	if err := json.NewDecoder(resp.Body).Decode(&ar); err != nil {
		return nil, a.wrapErr(resp.StatusCode, "decode response", err)
	}

	var sb strings.Builder
	for _, block := range ar.Content {
		if block.Type == "text" {
			sb.WriteString(block.Text)
		}
	}

	return &llm.ChatResponse{
		ID:      ar.ID,
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   ar.Model,
		Choices: []llm.Choice{{
			Index:        0,
			Message:      llm.Message{Role: "assistant", Content: sb.String()},
			FinishReason: mapAnthropicStop(ar.StopReason),
		}},
		Usage: llm.Usage{
			PromptTokens:     ar.Usage.InputTokens,
			CompletionTokens: ar.Usage.OutputTokens,
			TotalTokens:      ar.Usage.InputTokens + ar.Usage.OutputTokens,
		},
	}, nil
}

type anthropicStreamEvent struct {
	Type    string `json:"type"`
	Message *struct {
		ID    string         `json:"id"`
		Model string         `json:"model"`
		Usage anthropicUsage `json:"usage"`
	} `json:"message"`
	Delta *struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		StopReason string `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthropicUsage `json:"usage"`
}

func (a *Anthropic) ChatCompletionStream(ctx context.Context, req *llm.ChatRequest, onChunk ChunkFunc) (*llm.Usage, error) {
	httpReq, err := a.newHTTPRequest(ctx, a.translateRequest(req, true))
	if err != nil {
		return nil, a.wrapErr(0, "build request", err)
	}
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return nil, a.wrapErr(0, "request failed", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, a.errorFromResponse(resp)
	}

	created := time.Now().Unix()
	id := "chatcmpl-stream"
	model := req.Model
	usage := &llm.Usage{}
	roleSent := false

	err = scanSSE(resp.Body, func(data string) error {
		var ev anthropicStreamEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return nil
		}
		switch ev.Type {
		case "message_start":
			if ev.Message != nil {
				if ev.Message.ID != "" {
					id = ev.Message.ID
				}
				if ev.Message.Model != "" {
					model = ev.Message.Model
				}
				usage.PromptTokens = ev.Message.Usage.InputTokens
			}
		case "content_block_delta":
			if ev.Delta == nil || ev.Delta.Text == "" {
				return nil
			}
			delta := llm.Delta{Content: ev.Delta.Text}
			if !roleSent {
				delta.Role = "assistant"
				roleSent = true
			}
			return onChunk(llm.ChatChunk{
				ID: id, Object: "chat.completion.chunk", Created: created, Model: model,
				Choices: []llm.ChunkChoice{{Index: 0, Delta: delta}},
			})
		case "message_delta":
			if ev.Usage != nil {
				usage.CompletionTokens = ev.Usage.OutputTokens
			}
			if ev.Delta != nil && ev.Delta.StopReason != "" {
				reason := mapAnthropicStop(ev.Delta.StopReason)
				return onChunk(llm.ChatChunk{
					ID: id, Object: "chat.completion.chunk", Created: created, Model: model,
					Choices: []llm.ChunkChoice{{Index: 0, Delta: llm.Delta{}, FinishReason: &reason}},
				})
			}
		}
		return nil
	})
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	if err != nil {
		return usage, a.wrapErr(resp.StatusCode, "stream failed", err)
	}
	return usage, nil
}

// mapAnthropicStop converts an Anthropic stop reason to the OpenAI vocabulary.
func mapAnthropicStop(reason string) string {
	switch reason {
	case "end_turn", "stop_sequence":
		return "stop"
	case "max_tokens":
		return "length"
	case "":
		return ""
	default:
		return reason
	}
}

func (a *Anthropic) errorFromResponse(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8*1024))
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &llm.ProviderError{
		Provider:   a.name,
		StatusCode: resp.StatusCode,
		Message:    msg,
		Retryable:  llm.RetryableStatus(resp.StatusCode),
	}
}

func (a *Anthropic) wrapErr(status int, msg string, err error) error {
	return &llm.ProviderError{
		Provider:   a.name,
		StatusCode: status,
		Message:    msg,
		Retryable:  status == 0 || llm.RetryableStatus(status),
		Err:        err,
	}
}
