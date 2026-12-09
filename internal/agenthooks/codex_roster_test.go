package agenthooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	codexTestRoot  = "019a8f4b-2c1d-7e00-9a00-000000000000"
	codexTestChild = "019a8f4b-2c1d-7e00-9a00-000000000001"
	codexTestStart = `{"type":"event_msg","timestamp":"2026-11-25T00:00:01.000Z","payload":{"type":"task_started","turn_id":"turn-child"}}` + "\n"
	codexTestEnd   = `{"type":"event_msg","timestamp":"2026-11-25T00:00:03.000Z","payload":{"type":"task_complete","turn_id":"turn-child"}}` + "\n"
)

func codexRosterFixtures(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	dir := filepath.Join(home, "sessions", "2026", "11", "25")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "rollout-2026-11-25T00-00-00-"+codexTestRoot+".jsonl")
	child := filepath.Join(dir, "rollout-2026-11-25T00-00-01-"+codexTestChild+".jsonl")
	appendCodexFixture(t, root, `{"type":"session_meta","payload":{"id":"`+codexTestRoot+`","source":"cli"}}`+"\n")
	appendCodexFixture(t, child, `{"type":"session_meta","payload":{"id":"`+codexTestChild+`","source":{"subagent":{"thread_spawn":{"parent_thread_id":"`+codexTestRoot+`","agent_path":"/root/researcher","agent_nickname":"Researcher"}}}}}`+"\n")
	return root, child
}

func appendCodexFixture(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(line)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("write %s: %v; close: %v", path, err, closeErr)
	}
}

func TestCodexRosterReadsLegacyAndPaginatedActivity(t *testing.T) {
	for _, format := range []string{"legacy", "paginated"} {
		t.Run(format, func(t *testing.T) {
			root, child := codexRosterFixtures(t)
			activity := func(kind string) string {
				fields := `,"kind":"` + kind + `","agent_thread_id":"` + codexTestChild + `","agent_path":"/root/researcher"`
				if format == "legacy" {
					return `{"type":"event_msg","payload":{"type":"sub_agent_activity"` + fields + `}}` + "\n"
				}
				return `{"type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-lead","item":{"type":"SubAgentActivity"` + fields + `}}}` + "\n"
			}
			appendCodexFixture(t, root, `{"type":"event_msg","payload":{"type":"task_started","turn_id":"turn-lead"}}`+"\n"+activity("started"))
			appendCodexFixture(t, child, codexTestStart)
			var reader CodexRosterReader
			updates, partial := reader.Read(root, codexTestRoot, nil)
			if partial || len(updates) != 1 || updates[0].ID != codexTestChild || updates[0].State != "working" || updates[0].Label != "researcher" || updates[0].AtMS == 0 {
				t.Fatalf("missing working child after spawn: updates=%+v partial=%v", updates, partial)
			}
			// The parent's turn can end while the child's is still open. A partial JSONL line is not completion.
			appendCodexFixture(t, root, `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"turn-lead"}}`+"\n")
			split := len(codexTestEnd) / 2
			appendCodexFixture(t, child, codexTestEnd[:split])
			if updates, partial = reader.Read(root, codexTestRoot, nil); !partial || len(updates) != 0 {
				t.Fatalf("partial record ended child: updates=%+v partial=%v", updates, partial)
			}
			appendCodexFixture(t, child, codexTestEnd[split:])
			if updates, partial = reader.Read(root, codexTestRoot, nil); partial || len(updates) != 1 || updates[0].State != "done" {
				t.Fatalf("child completion not observed after parent turn ended: updates=%+v partial=%v", updates, partial)
			}
			appendCodexFixture(t, root, activity("interacted"))
			if updates, _ = reader.Read(root, codexTestRoot, nil); len(updates) != 0 {
				t.Fatalf("message without a new child turn resurrected completed child: %+v", updates)
			}
		})
	}
}

func TestCodexRosterRetiresInterruptedChildWithoutResurrectingCopiedTurn(t *testing.T) {
	root, child := codexRosterFixtures(t)
	appendCodexFixture(t, root, `{"type":"event_msg","payload":{"type":"task_started","turn_id":"turn-lead"}}`+"\n")
	appendCodexFixture(t, child, `{"type":"event_msg","payload":{"type":"task_started","turn_id":"turn-lead"}}`+"\n")
	var reader CodexRosterReader
	if updates, _ := reader.Read(root, codexTestRoot, []string{codexTestChild}); len(updates) != 0 {
		t.Fatalf("copied lead turn was treated as a child turn: %+v", updates)
	}
	appendCodexFixture(t, child, codexTestStart)
	if updates, _ := reader.Read(root, codexTestRoot, []string{codexTestChild}); len(updates) != 1 || updates[0].State != "working" {
		t.Fatalf("missing child's own turn: %+v", updates)
	}
	appendCodexFixture(t, root, `{"type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-lead","item":{"type":"SubAgentActivity","kind":"interrupted","agent_thread_id":"`+codexTestChild+`"}}}`+"\n")
	if updates, _ := reader.Read(root, codexTestRoot, []string{codexTestChild}); len(updates) != 1 || updates[0].ID != codexTestChild || updates[0].State != "done" {
		t.Fatalf("parent interrupt did not retire the direct-hook child: %+v", updates)
	}
	appendCodexFixture(t, root, `{"type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-lead","item":{"type":"SubAgentActivity","kind":"interacted","agent_thread_id":"`+codexTestChild+`"}}}`+"\n")
	if updates, _ := reader.Read(root, codexTestRoot, nil); len(updates) != 0 {
		t.Fatalf("message resurrected child still on its interrupted turn: %+v", updates)
	}
	appendCodexFixture(t, child, `{"type":"event_msg","payload":{"type":"task_started","turn_id":"next-child-turn"}}`+"\n")
	if updates, _ := reader.Read(root, codexTestRoot, nil); len(updates) != 1 || updates[0].State != "working" {
		t.Fatalf("new child turn did not revive interrupted child: %+v", updates)
	}
}

func TestCodexRosterRejectsRolloutsOutsideSessionsAndBoundsTail(t *testing.T) {
	root, child := codexRosterFixtures(t)
	foreign := filepath.Join(t.TempDir(), filepath.Base(root))
	appendCodexFixture(t, foreign, `{"type":"session_meta","payload":{"id":"`+codexTestRoot+`","source":"cli"}}`+"\n")
	var reader CodexRosterReader
	if updates, partial := reader.Read(foreign, codexTestRoot, nil); !partial || len(updates) != 0 {
		t.Fatalf("out-of-tree rollout was accepted: %+v / partial=%v", updates, partial)
	}
	appendCodexFixture(t, root, strings.Repeat("x", codexRootScanBytes)+"\n")
	appendCodexFixture(t, child, codexTestStart)
	appendCodexFixture(t, root, `{"type":"event_msg","payload":{"type":"sub_agent_activity","kind":"started","agent_thread_id":"`+codexTestChild+`"}}`+"\n")
	if updates, partial := reader.Read(root, codexTestRoot, nil); !partial || len(updates) != 1 || updates[0].State != "working" {
		t.Fatalf("recent records lost after bounded suffix read: updates=%+v partial=%v", updates, partial)
	}
}

func TestCodexChildRolloutIdentityAndApprovalReviewer(t *testing.T) {
	root, child := codexRosterFixtures(t)
	appendCodexFixture(t, child, `{"type":"turn_context","payload":{"approvals_reviewer":"auto_review"}}`+"\n")
	raw := []byte(`{"hook_event_name":"PermissionRequest","session_id":"` + codexTestChild + `","transcript_path":` + jsonLine(t, child) + `,"tool_name":"Bash"}`)
	ev := NormalizeCodexPayload(raw, "rt", 0)
	if ev == nil || ev.Kind != KindChildUpdate || ev.ChildParentSessionID != codexTestRoot || ev.ChildID != codexTestChild || ev.ChildLabel != "researcher" || ev.ChildState != "working" {
		t.Fatalf("automatic reviewer or child identity was not read from the rollout: %+v", ev)
	}
	appendCodexFixture(t, child, `{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"approvals_reviewer":"user"}}}`+"\n")
	if ev = NormalizeCodexPayload(raw, "rt", 0); ev == nil || ev.Kind != KindChildUpdate || ev.ChildState != "waiting" {
		t.Fatalf("child human approval was suppressed: %+v", ev)
	}
	parent := []byte(`{"hook_event_name":"Stop","session_id":"` + codexTestRoot + `","transcript_path":` + jsonLine(t, root) + `}`)
	if ev := NormalizeCodexPayload(parent, "rt", 0); ev == nil || ev.Kind != KindTurnEnd || ev.CodexTranscriptPath != root || ev.ChildID != "" {
		t.Fatalf("foreground Stop lost the parent transcript binding or became a child: %+v", ev)
	}
}
