package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/AyushJha121/llmproxy/internal/llm"
)

// OpenAI adapts any OpenAI-compatible Chat Completions endpoint. Because the
// gateway's canonical types are themselves OpenAI-shaped, translation here is
// close to a pass-through — the value it adds is auth, error normalization, and
// forcing usage reporting on streamed responses.
type OpenAI struct {
	name    string
	baseURL string
	apiKey  string
	client  *http.Client
}

// NewOpenAI builds an OpenAI-compatible provider. baseURL should be the API root
// without a trailing slash (e.g. "https://api.openai.com").
func NewOpenAI(name, baseURL, apiKey string, client *http.Client) *OpenAI {
	return &OpenAI{
		name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		client:  client,
	}
}

func (o *OpenAI) Name() string { return o.name }

type openaiStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openaiRequest struct {
	Model         string               `json:"model"`
	Messages      []llm.Message        `json:"messages"`
	Temperature   *float64             `json:"temperature,omitempty"`
	TopP          *float64             `json:"top_p,omitempty"`
	MaxTokens     *int                 `json:"max_tokens,omitempty"`
	Stop          []string             `json:"stop,omitempty"`
	Stream        bool                 `json:"stream,omitempty"`
	StreamOptions *openaiStreamOptions `json:"stream_options,omitempty"`
	User          string               `json:"user,omitempty"`
}

func (o *OpenAI) buildRequest(req *llm.ChatRequest, stream bool) openaiRequest {
	out := openaiRequest{
		Model:       req.Model,
		Messages:    req.Messages,
		Temperature: req.Temperature,
		TopP:        req.TopP,
		MaxTokens:   req.MaxTokens,
		Stop:        []string(req.Stop),
		Stream:      stream,
		User:        req.User,
	}
	if stream {
		out.StreamOptions = &openaiStreamOptions{IncludeUsage: true}
	}
	return out
}

func (o *OpenAI) newHTTPRequest(ctx context.Context, body any) (*http.Request, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/v1/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+o.apiKey)
	return httpReq, nil
}

func (o *OpenAI) ChatCompletion(ctx context.Context, req *llm.ChatRequest) (*llm.ChatResponse, error) {
	httpReq, err := o.newHTTPRequest(ctx, o.buildRequest(req, false))
	if err != nil {
		return nil, o.wrapErr(0, "build request", err)
	}
	resp, err := o.client.Do(httpReq)
	if err != nil {
		return nil, o.wrapErr(0, "request failed", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, o.errorFromResponse(resp)
	}

	var out llm.ChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, o.wrapErr(resp.StatusCode, "decode response", err)
	}
	return &out, nil
}

func (o *OpenAI) ChatCompletionStream(ctx context.Context, req *llm.ChatRequest, onChunk ChunkFunc) (*llm.Usage, error) {
	httpReq, err := o.newHTTPRequest(ctx, o.buildRequest(req, true))
	if err != nil {
		return nil, o.wrapErr(0, "build request", err)
	}
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := o.client.Do(httpReq)
	if err != nil {
		return nil, o.wrapErr(0, "request failed", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, o.errorFromResponse(resp)
	}

	var usage *llm.Usage
	err = scanSSE(resp.Body, func(data string) error {
		var chunk llm.ChatChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return nil // tolerate keep-alive / non-JSON lines
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		// OpenAI's terminal usage-only chunk has no choices; don't forward it.
		if len(chunk.Choices) == 0 {
			return nil
		}
		return onChunk(chunk)
	})
	if err != nil {
		return usage, o.wrapErr(resp.StatusCode, "stream failed", err)
	}
	return usage, nil
}

func (o *OpenAI) errorFromResponse(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8*1024))
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &llm.ProviderError{
		Provider:   o.name,
		StatusCode: resp.StatusCode,
		Message:    msg,
		Retryable:  llm.RetryableStatus(resp.StatusCode),
	}
}

func (o *OpenAI) wrapErr(status int, msg string, err error) error {
	return &llm.ProviderError{
		Provider:   o.name,
		StatusCode: status,
		Message:    msg,
		Retryable:  status == 0 || llm.RetryableStatus(status), // network errors (status 0) are retryable
		Err:        err,
	}
}
