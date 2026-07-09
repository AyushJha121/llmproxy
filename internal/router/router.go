// Package router resolves a requested model name to an ordered list of provider
// candidates. The first candidate is primary; the rest are failover targets.
package router

import (
	"strings"

	"github.com/AyushJha121/llmproxy/internal/config"
)

// Router maps model names to provider candidates using configured routes, with a
// default fallback list for unmatched models.
type Router struct {
	routes []config.RouteConfig
	def    []string
}

// New builds a Router from route rules and a default provider list.
func New(routes []config.RouteConfig, def []string) *Router {
	return &Router{routes: routes, def: def}
}

// Resolve returns the ordered provider candidates for a model. Exact matches win
// over glob ("prefix-*") matches, which win over the default list.
func (r *Router) Resolve(model string) []string {
	// Exact match first.
	for _, rule := range r.routes {
		if rule.Model == model {
			return rule.Providers
		}
	}
	// Then glob prefix match (e.g. "gpt-*").
	for _, rule := range r.routes {
		if strings.HasSuffix(rule.Model, "*") {
			prefix := strings.TrimSuffix(rule.Model, "*")
			if strings.HasPrefix(model, prefix) {
				return rule.Providers
			}
		}
	}
	return r.def
}
