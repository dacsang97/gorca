package uikit

import (
	"slices"
	"testing"

	"golang.org/x/text/unicode/norm"
)

func TestMentionQueryFindsTheMentionTheCaretCompletes(t *testing.T) {
	for text, want := range map[string]struct {
		start int
		query string
		ok    bool
	}{
		"@":                {0, "", true},
		"hỏi @Trợ Lý":      {4, "Trợ Lý", true},
		"(@sage":           {1, "sage", true},
		"mail bob@example": {},
		"see /@sage":       {},
		"@ sage":           {},
		"@sage\nmore":      {},
		"nothing here":     {},
	} {
		start, query, ok := mentionQuery(text, len([]rune(text)))
		if ok != want.ok || start != want.start || query != want.query {
			t.Errorf("%q: got %d %q %v, want %+v", text, start, query, ok, want)
		}
	}
	// The caret, not the end of the text, decides.
	if start, query, ok := mentionQuery("é @Al and @Be", 5); !ok || start != 2 || query != "Al" {
		t.Errorf("at the caret: %d %q %v", start, query, ok)
	}
}

func TestMatchMentions(t *testing.T) {
	all := []MentionCandidate{{Name: "Sage"}, {Name: "Sage Bot"}, {Name: "Trợ Lý"}, {Name: "release-watch"}}
	names := func(q string) (out []string) {
		for _, c := range matchMentions(all, q) {
			out = append(out, c.Name)
		}
		return out
	}
	for q, want := range map[string][]string{
		"":     {"Sage", "Sage Bot", "Trợ Lý", "release-watch"},
		"sag":  {"Sage", "Sage Bot"},
		"bot":  {"Sage Bot"},
		"watc": {"release-watch"},
		// A finished name closes the list; the longer name opens it again.
		"Sage ":                        nil,
		"Sage B":                       {"Sage Bot"},
		norm.NFD.String("trợ l"):       {"Trợ Lý"},
		"LÝ":                           {"Trợ Lý"},
		"nobody":                       nil,
		"Sage and then more of a line": nil,
	} {
		if got := names(q); !slices.Equal(got, want) {
			t.Errorf("%q: got %v, want %v", q, got, want)
		}
	}
}
