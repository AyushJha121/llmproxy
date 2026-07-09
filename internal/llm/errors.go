package llm

import "fmt"

// APIError is the OpenAI-compatible error body returned to clients.
type APIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code,omitempty"`
}

// ErrorResponse wraps an APIError in the standard {"error": {...}} envelope.
type ErrorResponse struct {
	Error APIError `json:"error"`
}

// ProviderError describes a failure returned by an upstream provider. It carries
// enough information for the gateway to decide whether to retry or fail over.
type ProviderError struct {
	Provider   string
	StatusCode int
	Message    string
	Retryable  bool
	Err        error
}

func (e *ProviderError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("provider %s: %s: %v", e.Provider, e.Message, e.Err)
	}
	return fmt.Sprintf("provider %s (status %d): %s", e.Provider, e.StatusCode, e.Message)
}

func (e *ProviderError) Unwrap() error { return e.Err }

// RetryableStatus reports whether an HTTP status code from an upstream provider
// is worth retrying (transient overload, rate limiting, or gateway errors).
func RetryableStatus(code int) bool {
	switch code {
	case 408, 425, 429, 500, 502, 503, 504:
		return true
	default:
		return false
	}
}
