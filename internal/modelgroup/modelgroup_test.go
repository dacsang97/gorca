package modelgroup

import (
	"slices"
	"testing"
)

func TestLabel(t *testing.T) {
	for id, want := range map[string]string{
		"anthropic": "Anthropic", "openai-codex": "OpenAI Codex", "aws-pro6000": "AWS Pro6000",
		"deepseek": "DeepSeek", "github_copilot": "GitHub Copilot", "google-vertex": "Google Vertex",
		"xai": "xAI", "élan": "Élan", "": "",
	} {
		if got := Label(id); got != want {
			t.Errorf("Label(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestArrange(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ids       []string
		order     []int
		providers []string
	}{
		{
			name:      "providers keep first-seen order and their models stay in listed order",
			ids:       []string{"anthropic/a", "devin/a", "anthropic/b", "openai/c", "devin/b"},
			order:     []int{0, 2, 1, 4, 3},
			providers: []string{"anthropic", "anthropic", "devin", "devin", "openai"},
		},
		{
			name:      "one provider needs no headings",
			ids:       []string{"anthropic/a", "anthropic/b"},
			order:     []int{0, 1},
			providers: []string{"", ""},
		},
		{
			name:      "a bare id leaves the whole list as listed",
			ids:       []string{"devin/a", "sonnet", "anthropic/b"},
			order:     []int{0, 1, 2},
			providers: []string{"", "", ""},
		},
		{
			name:      "a slash without both parts names no provider",
			ids:       []string{"/a", "devin/"},
			order:     []int{0, 1},
			providers: []string{"", ""},
		},
		{name: "no models", order: []int{}, providers: []string{}},
	} {
		order, providers := Arrange(tc.ids)
		if !slices.Equal(order, tc.order) || !slices.Equal(providers, tc.providers) {
			t.Errorf("%s: order=%v providers=%v, want %v %v", tc.name, order, providers, tc.order, tc.providers)
		}
	}
}
