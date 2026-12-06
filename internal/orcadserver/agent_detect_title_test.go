package orcadserver

import "testing"

func TestDetectAgentFromTitleClaudeQuarterCircleTurn(t *testing.T) {
	// Titles captured across one Claude Code 2.1.228+ turn.
	cases := []struct {
		title   string
		agent   string
		working bool
	}{
		{"✳ Claude Code", "claude", false},
		{"◐ Claude Code", "claude", true},
		{"◑ Claude Code", "claude", true},
		{"✳ Say hi in one word", "claude", false},
	}
	for _, tc := range cases {
		ag, working := detectAgentFromTitle(tc.title)
		if ag != tc.agent || working != tc.working {
			t.Errorf("detectAgentFromTitle(%q) = (%q, %v), want (%q, %v)", tc.title, ag, working, tc.agent, tc.working)
		}
	}
}

func TestDetectAgentFromTitleQuarterCircleProvesActivityNotOwner(t *testing.T) {
	// A conversation title carries no agent name; the pane's process decides who it is.
	for _, title := range []string{"◐ Say hi in one word", "◒ Thứ tự Agents trong Sidebar"} {
		if ag, working := detectAgentFromTitle(title); ag != "" || !working {
			t.Errorf("detectAgentFromTitle(%q) = (%q, %v), want (\"\", true)", title, ag, working)
		}
	}
}

func TestDetectAgentFromTitleLegacyDotAndStarPrefixes(t *testing.T) {
	if ag, working := detectAgentFromTitle(". Claude Code"); ag != "claude" || !working {
		t.Fatalf(`". " prefix: got (%q, %v), want (claude, true)`, ag, working)
	}
	if ag, working := detectAgentFromTitle("* Claude Code"); ag != "claude" || working {
		t.Fatalf(`"* " prefix: got (%q, %v), want (claude, false)`, ag, working)
	}
}

func TestDetectAgentFromTitleBrailleSpinnerStillWorking(t *testing.T) {
	if ag, working := detectAgentFromTitle("⠋ codex"); ag != "codex" || !working {
		t.Fatalf("braille spinner: got (%q, %v), want (codex, true)", ag, working)
	}
}
