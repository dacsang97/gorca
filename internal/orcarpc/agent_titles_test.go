package orcarpc

import (
	"encoding/json"
	"testing"
)

func TestNormalizeAndConversationTitleFiltering(t *testing.T) {
	if got := NormalizeAgentTitle("◐"); got != "" {
		t.Fatalf("pure quarter-circle spinner = %q, want empty", got)
	}
	if got := NormalizeAgentTitle("◐ Fix remote sidebar title"); got != "Fix remote sidebar title" {
		t.Fatalf("quarter-circle prefix = %q", got)
	}
	if got := NormalizeAgentTitle("* Claude Code"); got != "Claude Code" {
		t.Fatalf("legacy star prefix = %q", got)
	}

	nonConversations := []struct {
		raw   string
		agent string
	}{
		{"Terminal", "claude"},
		{"Terminal 1", "claude"},
		{"✳ Claude Code", "claude"},
		{"◐ Claude Code", "claude"},
		{"Codex working", "codex"},
		{"Gemini CLI", "gemini"},
		{"Ready", "claude"},
		{"Idle (main)", "claude"},
		{"Agent", "claude"},
		{"~/Documents/Code/nakube", "claude"},
		{"/Users/evan1/project", "claude"},
		{"orca/workspaces", "claude"},
		{`C:\Users\evan\repo`, "codex"},
	}
	for _, tc := range nonConversations {
		if got := ConversationTitleOrEmpty(tc.raw, tc.agent); got != "" {
			t.Errorf("ConversationTitleOrEmpty(%q, %q) = %q, want empty", tc.raw, tc.agent, got)
		}
	}

	valid := []string{
		"Fix sidebar agent title",
		"✳ Say hi in one word",
		"Build shell",
		"Live agent title",
	}
	for _, raw := range valid {
		if got := ConversationTitleOrEmpty(raw, "claude"); got == "" {
			t.Errorf("ConversationTitleOrEmpty(%q) unexpectedly empty", raw)
		}
	}
}

func TestWorktreePSResolvesActivityAndPromptTitles(t *testing.T) {
	rawJSON := `{
		"worktrees": [{
			"worktreeId": "repo1::main",
			"repoId": "repo1",
			"displayName": "main",
			"path": "/srv/project",
			"agents": [
				{
					"paneKey": "tab1:tab1",
					"address": "term_prompt_only",
					"state": "working",
					"agentType": "claude",
					"prompt": "Fix remote agent title mismatch.\nExtra details",
					"conversationName": "✳ Claude Code",
					"updatedAt": 1000
				},
				{
					"paneKey": "tab2:tab2",
					"address": "term_verdict",
					"state": "working",
					"agentType": "codex",
					"prompt": "Fallback prompt",
					"activity": {
						"listed": true,
						"title": "◐ Verdict conversation title"
					},
					"updatedAt": 1000
				},
				{
					"paneKey": "tab3:tab3",
					"address": "term_hookless",
					"state": "working",
					"agentType": "claude",
					"prompt": "",
					"conversationName": "Terminal",
					"updatedAt": 1000
				}
			]
		}]
	}`

	var wrapped struct {
		Worktrees []WorktreePSSummary `json:"worktrees"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &wrapped); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	wt := wrapped.Worktrees[0]
	if len(wt.Agents) != 3 {
		t.Fatalf("agents len = %d, want 3", len(wt.Agents))
	}

	resolve := func(ag WorktreeAgentRow) string {
		var activityTitle string
		if ag.Activity != nil {
			activityTitle = NormalizeAgentTitle(ag.Activity.Title)
		}
		return firstNonEmpty(
			activityTitle,
			ConversationTitleOrEmpty(ag.ConversationName, ag.AgentType),
			ConversationTitleOrEmpty(ag.DisplayName, ag.AgentType),
			NormalizeAgentTitle(ag.TaskTitle),
			PromptDerivedTitle(ag.Prompt),
			NormalizeAgentTitle(ag.AgentType),
			"Agent",
		)
	}

	if got := resolve(wt.Agents[0]); got != "Fix remote agent title mismatch" {
		t.Fatalf("prompt-only agent resolved to %q, want %q", got, "Fix remote agent title mismatch")
	}
	if got := resolve(wt.Agents[1]); got != "Verdict conversation title" {
		t.Fatalf("verdict agent resolved to %q, want %q", got, "Verdict conversation title")
	}
	if got := resolve(wt.Agents[2]); got != "claude" {
		t.Fatalf("hookless generic-terminal agent resolved to %q, want %q", got, "claude")
	}
}

func TestConversationTitleRejectsClaudeManagementScreen(t *testing.T) {
	for _, raw := range []string{"claude agents", `"/usr/local/bin/claude" agents`, "claude.exe agents"} {
		if got := ConversationTitleOrEmpty(raw, "claude"); got != "" {
			t.Errorf("ConversationTitleOrEmpty(%q) = %q, want empty", raw, got)
		}
	}
	if got := ConversationTitleOrEmpty("Review claude agents config", "claude"); got == "" {
		t.Error("task text mentioning claude agents must stay a conversation title")
	}
}

func TestConversationTitleRejectsCLIInvocations(t *testing.T) {
	rejected := []struct {
		raw   string
		agent string
	}{
		{"agy --dangerously-skip-permissions", "antigravity"},
		{"agy --dangerously...", "antigravity"},
		{"/opt/homebrew/bin/agy -r conv-123", "antigravity"},
		{"agy.exe --model gemini", "antigravity"},
		{"claude --dangerously-skip-permissions", "claude"},
		{"codex --full-auto", "codex"},
	}
	for _, tc := range rejected {
		if got := ConversationTitleOrEmpty(tc.raw, tc.agent); got != "" {
			t.Errorf("ConversationTitleOrEmpty(%q, %q) = %q, want empty", tc.raw, tc.agent, got)
		}
	}
	kept := []struct {
		raw   string
		agent string
	}{
		{"agy title update", "antigravity"},
		{"Fix agy --dangerously flag", "antigravity"},
		{"claude - fix sidebar", "claude"},
	}
	for _, tc := range kept {
		if got := ConversationTitleOrEmpty(tc.raw, tc.agent); got == "" {
			t.Errorf("ConversationTitleOrEmpty(%q, %q) unexpectedly empty", tc.raw, tc.agent)
		}
	}
}
