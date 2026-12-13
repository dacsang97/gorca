package orcadserver

import "testing"

func TestTerminalPlainTextRemovesCSIWithSubparameters(t *testing.T) {
	const output = "\x1b[4:3mUnderlined\x1b[0m \x1b[38:2::255:0:12mred\x1b[0m"
	if got := ansiEscapePattern.ReplaceAllString(output, ""); got != "Underlined red" {
		t.Fatalf("plain terminal output = %q, want %q", got, "Underlined red")
	}
}
