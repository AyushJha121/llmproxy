package usage

import (
	"math"
	"testing"

	"github.com/AyushJha121/llmproxy/internal/llm"
)

func almostEqual(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestCost_KnownModel(t *testing.T) {
	// gpt-4o: $2.50/1M input, $10.00/1M output.
	u := llm.Usage{PromptTokens: 1_000_000, CompletionTokens: 1_000_000}
	got := Cost("gpt-4o", u)
	want := 2.50 + 10.00
	if !almostEqual(got, want) {
		t.Errorf("Cost = %v, want %v", got, want)
	}
}

func TestCost_PrefixMatch(t *testing.T) {
	// A dated variant should resolve to its base model's price.
	u := llm.Usage{PromptTokens: 1_000_000, CompletionTokens: 0}
	got := Cost("claude-3-5-sonnet-20241022", u)
	if !almostEqual(got, 3.00) {
		t.Errorf("Cost = %v, want 3.00 (claude-3-5-sonnet input price)", got)
	}
}

func TestCost_LongestPrefixWins(t *testing.T) {
	// "claude-3-5-sonnet" (3.00) must beat the shorter "claude-3" style keys.
	u := llm.Usage{PromptTokens: 1_000_000}
	if got := Cost("claude-3-5-sonnet", u); !almostEqual(got, 3.00) {
		t.Errorf("Cost = %v, want 3.00", got)
	}
}

func TestCost_UnknownModelIsZero(t *testing.T) {
	if got := Cost("mock-model", llm.Usage{PromptTokens: 1000, CompletionTokens: 1000}); got != 0 {
		t.Errorf("Cost = %v, want 0 for unknown model", got)
	}
}
