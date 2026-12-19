// Package modelgroup arranges an agent's models by provider for a picker.
package modelgroup

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Provider is the provider part of a `provider/model` id, "" when the id
// names none.
func Provider(id string) string {
	provider, model, ok := strings.Cut(id, "/")
	if !ok || provider == "" || model == "" {
		return ""
	}
	return provider
}

// spelled is how a word of a provider id is written when it is not simply
// capitalised.
var spelled = map[string]string{
	"openai": "OpenAI", "deepseek": "DeepSeek", "xai": "xAI", "aws": "AWS", "gcp": "GCP",
	"github": "GitHub", "openrouter": "OpenRouter", "opencode": "OpenCode", "ai": "AI",
	"api": "API", "llm": "LLM", "gpt": "GPT", "zai": "Z.ai", "togetherai": "Together AI",
	"lmstudio": "LM Studio", "huggingface": "Hugging Face", "minimax": "MiniMax",
}

// Label is a provider id written for reading: `openai-codex` is
// "OpenAI Codex", `aws-pro6000` is "AWS Pro6000".
func Label(provider string) string {
	words := strings.FieldsFunc(provider, func(r rune) bool { return r == '-' || r == '_' || r == '.' || r == ' ' })
	for i, word := range words {
		if name, ok := spelled[strings.ToLower(word)]; ok {
			words[i] = name
		} else {
			first, size := utf8.DecodeRuneInString(word)
			words[i] = string(unicode.ToUpper(first)) + word[size:]
		}
	}
	return strings.Join(words, " ")
}

// Arrange reports the order to list models in so each provider's models sit
// together, and the provider of each listed model. Providers and their
// models keep the order the agent listed them in. A list is only grouped
// when every id names a provider and at least two providers appear:
// otherwise order is the identity and every provider is "".
func Arrange(ids []string) (order []int, providers []string) {
	order = make([]int, len(ids))
	providers = make([]string, len(ids))
	for i := range order {
		order[i] = i
	}
	rank := map[string]int{}
	for i, id := range ids {
		provider := Provider(id)
		if provider == "" {
			return order, make([]string, len(ids))
		}
		if _, seen := rank[provider]; !seen {
			rank[provider] = len(rank)
		}
		providers[i] = provider
	}
	if len(rank) < 2 {
		return order, make([]string, len(ids))
	}
	slices.SortStableFunc(order, func(a, b int) int { return rank[providers[a]] - rank[providers[b]] })
	sorted := make([]string, len(ids))
	for at, i := range order {
		sorted[at] = providers[i]
	}
	return order, sorted
}
