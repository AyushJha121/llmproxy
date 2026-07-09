package providers

import (
	"fmt"
	"net/http"
	"time"

	"github.com/AyushJha121/llmproxy/internal/config"
)

const defaultProviderTimeout = 120 * time.Second

// Registry holds the set of configured providers, addressable by name.
type Registry struct {
	providers map[string]Provider
}

// NewRegistry constructs providers from configuration.
func NewRegistry(cfgs []config.ProviderConfig) (*Registry, error) {
	reg := &Registry{providers: make(map[string]Provider, len(cfgs))}
	for _, c := range cfgs {
		timeout := c.Timeout.Std()
		if timeout <= 0 {
			timeout = defaultProviderTimeout
		}
		client := &http.Client{Timeout: timeout}

		var p Provider
		switch c.Type {
		case "openai":
			base := c.BaseURL
			if base == "" {
				base = "https://api.openai.com"
			}
			p = NewOpenAI(c.Name, base, c.APIKey, client)
		case "anthropic":
			p = NewAnthropic(c.Name, c.BaseURL, c.APIKey, client)
		case "mock":
			p = NewMock(c.Name)
		default:
			return nil, fmt.Errorf("unknown provider type %q for provider %q", c.Type, c.Name)
		}
		reg.providers[c.Name] = p
	}
	return reg, nil
}

// Get returns the provider registered under name.
func (r *Registry) Get(name string) (Provider, bool) {
	p, ok := r.providers[name]
	return p, ok
}

// Names returns the configured provider names.
func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.providers))
	for n := range r.providers {
		names = append(names, n)
	}
	return names
}
