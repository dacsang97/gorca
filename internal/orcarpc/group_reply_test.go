package orcarpc

import (
	"slices"
	"testing"
)

func TestGroupReplyPartsDropsOnlyAnAnswerTheReplyAlreadySays(t *testing.T) {
	for _, tc := range []struct {
		reply, answer string
		want          []string
	}{
		{"Done. 42", "42", []string{"Done. 42"}},
		{"142 files", "42", []string{"142 files", "42"}},
		{"", "yes", []string{"yes"}},
		{"ok", "", []string{"ok"}},
		{"", "", nil},
	} {
		if got := GroupReplyParts(tc.reply, tc.answer); !slices.Equal(got, tc.want) {
			t.Errorf("GroupReplyParts(%q, %q) = %q, want %q", tc.reply, tc.answer, got, tc.want)
		}
	}
}
