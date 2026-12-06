package orcadserver

import "testing"

func TestDetectAgentFromTitleClaudeQuarterCircleTurn(t *testing.T) {
	// Titles captured across one Claude Code 2.1.228+ turn.
	cases := []struct {
		title   string
		working bool
	}{
		{"✳ Claude Code", false},
		{"◐ Claude Code", true},
		{"◓ Say hi in one word", true},
		{"◑ Say hi in one word", true},
		{"◒ Thứ tự Agents trong Sidebar", true},
		{"✳ Say hi in one word", false},
	}
	for _, tc := range cases {
		ag, working := detectAgentFromTitle(tc.title)
		if ag != "claude" || working != tc.working {
			t.Errorf("detectAgentFromTitle(%q) = (%q, %v), want (claude, %v)", tc.title, ag, working, tc.working)
		}
	}
}

func TestDetectAgentFromTitleBrailleSpinnerStillWorking(t *testing.T) {
	if ag, working := detectAgentFromTitle("⠋ codex"); ag != "codex" || !working {
		t.Fatalf("braille spinner: got (%q, %v), want (codex, true)", ag, working)
	}
}
