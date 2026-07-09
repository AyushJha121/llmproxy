package router

import (
	"reflect"
	"testing"

	"github.com/AyushJha121/llmproxy/internal/config"
)

func TestResolve(t *testing.T) {
	routes := []config.RouteConfig{
		{Model: "gpt-4o", Providers: []string{"openai"}},
		{Model: "claude-*", Providers: []string{"anthropic", "openai"}},
		{Model: "gpt-*", Providers: []string{"openai-backup"}},
	}
	r := New(routes, []string{"mock"})

	tests := []struct {
		name  string
		model string
		want  []string
	}{
		{"exact match", "gpt-4o", []string{"openai"}},
		{"glob match", "claude-3-5-sonnet", []string{"anthropic", "openai"}},
		{"exact wins over glob", "gpt-4o", []string{"openai"}},
		{"glob prefix", "gpt-4-turbo", []string{"openai-backup"}},
		{"default fallback", "llama-3", []string{"mock"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := r.Resolve(tc.model); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Resolve(%q) = %v, want %v", tc.model, got, tc.want)
			}
		})
	}
}

func TestResolve_NoRoutesNoDefault(t *testing.T) {
	r := New(nil, nil)
	if got := r.Resolve("anything"); len(got) != 0 {
		t.Errorf("Resolve = %v, want empty", got)
	}
}
