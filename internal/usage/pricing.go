// Package usage computes the estimated USD cost of a completion from its token
// usage and a built-in per-model price table.
package usage

import (
	"strings"

	"github.com/AyushJha121/llmproxy/internal/llm"
)

// Price is the cost per one million tokens, in USD, split by direction.
type Price struct {
	InputPerM  float64
	OutputPerM float64
}

// priceTable holds approximate public list prices (USD per 1M tokens). These are
// estimates for cost visibility, not billing, and are easy to update centrally.
var priceTable = map[string]Price{
	// OpenAI
	"gpt-4o":        {InputPerM: 2.50, OutputPerM: 10.00},
	"gpt-4o-mini":   {InputPerM: 0.15, OutputPerM: 0.60},
	"gpt-4-turbo":   {InputPerM: 10.00, OutputPerM: 30.00},
	"gpt-3.5-turbo": {InputPerM: 0.50, OutputPerM: 1.50},
	"o1":            {InputPerM: 15.00, OutputPerM: 60.00},
	"o1-mini":       {InputPerM: 3.00, OutputPerM: 12.00},
	// Anthropic
	"claude-3-5-sonnet": {InputPerM: 3.00, OutputPerM: 15.00},
	"claude-3-5-haiku":  {InputPerM: 0.80, OutputPerM: 4.00},
	"claude-3-opus":     {InputPerM: 15.00, OutputPerM: 75.00},
	"claude-3-haiku":    {InputPerM: 0.25, OutputPerM: 1.25},
}

// Cost returns the estimated USD cost for a model given token usage. Unknown
// models (including the mock provider) cost zero. Matching is prefix-based so
// dated model variants like "claude-3-5-sonnet-20241022" resolve correctly.
func Cost(model string, u llm.Usage) float64 {
	price, ok := lookup(model)
	if !ok {
		return 0
	}
	in := float64(u.PromptTokens) / 1_000_000 * price.InputPerM
	out := float64(u.CompletionTokens) / 1_000_000 * price.OutputPerM
	return in + out
}

func lookup(model string) (Price, bool) {
	if p, ok := priceTable[model]; ok {
		return p, true
	}
	// Longest matching prefix wins, so "claude-3-5-sonnet" beats "claude-3".
	var best string
	for key := range priceTable {
		if strings.HasPrefix(model, key) && len(key) > len(best) {
			best = key
		}
	}
	if best != "" {
		return priceTable[best], true
	}
	return Price{}, false
}

// KnownModels returns the set of models with published pricing.
func KnownModels() []string {
	models := make([]string, 0, len(priceTable))
	for m := range priceTable {
		models = append(models, m)
	}
	return models
}
