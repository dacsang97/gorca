package orcarpc

import (
	"encoding/json"
	"testing"
)

// Orca's worktree agent rows carry workingMode only while working; mobile shows a working
// row with workingMode "monitoring" as monitoring (mobile/src/worktree/agent-row-display.ts:34-35).
func TestWorktreeAgentRowWorkingModeOnlyWhileWorking(t *testing.T) {
	decode := func(r WorktreeAgentRow) map[string]any {
		t.Helper()
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return m
	}
	if m := decode(WorktreeAgentRow{PaneKey: "p", State: "working", WorkingMode: "monitoring"}); m["workingMode"] != "monitoring" {
		t.Fatalf("working row = %v, want workingMode monitoring", m)
	}
	if m := decode(WorktreeAgentRow{PaneKey: "p", State: "done", WorkingMode: "monitoring"}); m["workingMode"] != nil {
		t.Fatalf("done row leaked workingMode: %v", m)
	}
}
