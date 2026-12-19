package orcadserver

import "testing"

func TestTerminalPlainTextRemovesShortAndIncompleteEscapes(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"before\x1b(Bafter", "beforeafter"},
		{"a\x1b(`b\x1b`c\x1b([d", "abcd"},
		{"a\x1bcb\x1b7c\x1b8d\x1b%Ge", "abcde"},
		{"before\x1b[12", "before"},
		{"before\x1b(", "before"},
		{"a\x1b]0;title\x07b\x1b]0;title\x1b\\c", "abc"},
	} {
		if got := ansiEscapePattern.ReplaceAllString(tc.input, ""); got != tc.want {
			t.Errorf("plain terminal output for %q = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestTerminalPlainTextRemovesCSIWithSubparameters(t *testing.T) {
	const output = "\x1b[4:3mUnderlined\x1b[0m \x1b[38:2::255:0:12mred\x1b[0m"
	if got := ansiEscapePattern.ReplaceAllString(output, ""); got != "Underlined red" {
		t.Fatalf("plain terminal output = %q, want %q", got, "Underlined red")
	}
}
