// Package metrics provides a tiny, dependency-free counter registry that renders
// in the Prometheus text exposition format. It covers the gateway's core signals
// without pulling in the full client library.
package metrics

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Metrics collects labeled counters for requests, tokens, and cost.
type Metrics struct {
	mu       sync.Mutex
	requests map[string]float64 // key: provider|model|status
	tokens   map[string]float64 // key: provider|model
	cost     map[string]float64 // key: provider|model
}

// New returns an empty registry.
func New() *Metrics {
	return &Metrics{
		requests: make(map[string]float64),
		tokens:   make(map[string]float64),
		cost:     make(map[string]float64),
	}
}

// Observe records one completed request and its token/cost totals.
func (m *Metrics) Observe(provider, model, status string, tokens int, cost float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[provider+"|"+model+"|"+status]++
	if tokens > 0 {
		m.tokens[provider+"|"+model] += float64(tokens)
	}
	if cost > 0 {
		m.cost[provider+"|"+model] += cost
	}
}

// Render writes all metrics in Prometheus text exposition format.
func (m *Metrics) Render() string {
	m.mu.Lock()
	defer m.mu.Unlock()

	var b strings.Builder
	b.WriteString("# HELP llmproxy_requests_total Total chat completion requests.\n")
	b.WriteString("# TYPE llmproxy_requests_total counter\n")
	for _, k := range sortedKeys(m.requests) {
		parts := strings.SplitN(k, "|", 3)
		fmt.Fprintf(&b, "llmproxy_requests_total{provider=%q,model=%q,status=%q} %g\n",
			parts[0], parts[1], parts[2], m.requests[k])
	}

	b.WriteString("# HELP llmproxy_tokens_total Total tokens processed.\n")
	b.WriteString("# TYPE llmproxy_tokens_total counter\n")
	for _, k := range sortedKeys(m.tokens) {
		parts := strings.SplitN(k, "|", 2)
		fmt.Fprintf(&b, "llmproxy_tokens_total{provider=%q,model=%q} %g\n",
			parts[0], parts[1], m.tokens[k])
	}

	b.WriteString("# HELP llmproxy_cost_usd_total Estimated cost in USD.\n")
	b.WriteString("# TYPE llmproxy_cost_usd_total counter\n")
	for _, k := range sortedKeys(m.cost) {
		parts := strings.SplitN(k, "|", 2)
		fmt.Fprintf(&b, "llmproxy_cost_usd_total{provider=%q,model=%q} %g\n",
			parts[0], parts[1], m.cost[k])
	}
	return b.String()
}

func sortedKeys(m map[string]float64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
