//go:build !windows

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// updateTestAgent is a stream-json claude. Each turn says it started, waits for the test's go
// file, then answers with the process it ran in. With an ask file, the first turn asks for
// approval instead of waiting, and says in its answer whether it was allowed.
const updateTestAgent = `#!/bin/sh
printf '%s\n' '{"type":"system","subtype":"init","session_id":"prov-update"}'
n=0
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*) ;; *) continue ;; esac
  n=$((n+1))
  printf '%s\n' "$$" > "$UPDATE_TEST_DIR/started-$n"
  said=reply
  if [ "$n" = 1 ] && [ -e "$UPDATE_TEST_DIR/ask" ]; then
    printf '%s\n' '{"type":"control_request","request_id":"ask-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"true"},"tool_use_id":"toolu_1"}}'
    while IFS= read -r answer; do
      case "$answer" in
        *'"control_response"'*'"allow"'*) said="allowed reply"; break ;;
        *'"control_response"'*) said="denied reply"; break ;;
      esac
    done
  else
    while [ ! -e "$UPDATE_TEST_DIR/go-$n" ]; do sleep 0.05; done
  fi
  printf '%s\n' "{\"type\":\"assistant\",\"uuid\":\"a$n\",\"session_id\":\"prov-update\",\"message\":{\"id\":\"m$n\",\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"$said $n from $$\"}]}}"
  printf '%s\n' "{\"type\":\"result\",\"subtype\":\"success\",\"session_id\":\"prov-update\",\"result\":\"$said $n from $$\",\"uuid\":\"r$n\"}"
  : > "$UPDATE_TEST_DIR/answered-$n"
done
`

// An update replaces gorcad while an agent is in the middle of a turn. The agent keeps running,
// its answer lands in the chat, and the message that waited behind it runs next.
//
// GORCA_TEST_PREVIOUS_ORCAD_BIN names the previous release's gorcad, which then hosts the turn:
// what it wrote must be readable by this build. That one is stopped outright, since a release may
// still refuse to restart during a turn.
func TestRuntimeUpdateKeepsARunningTurn(t *testing.T) {
	bin, cli, _, _ := resolveTestRuntimeBinaries(t)
	previous := strings.TrimSpace(os.Getenv("GORCA_TEST_PREVIOUS_ORCAD_BIN"))
	for _, tc := range []struct {
		name string
		from string
		// whileDown: the turn ends while no gorcad runs.
		whileDown bool
		// approval: the turn waits for the user's approval across the update.
		approval bool
	}{
		{name: "answers after the update", from: bin},
		{name: "answers during the update", from: bin, whileDown: true},
		{name: "waits for approval", from: bin, approval: true},
		{name: "from the previous release", from: previous},
		{name: "from the previous release, answers during the update", from: previous, whileDown: true},
		{name: "from the previous release, waits for approval", from: previous, approval: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.from == "" {
				t.Skip("set GORCA_TEST_PREVIOUS_ORCAD_BIN to update from the previous release")
			}
			runUpdateDuringTurn(t, tc.from, bin, cli, tc.whileDown, tc.approval, tc.from == bin)
		})
	}
}

func runUpdateDuringTurn(t *testing.T, from, to, cli string, whileDown, approval, guarded bool) {
	base := makeShortTempDir(t, "gupd-")
	profile := filepath.Join(base, "profile")
	agent := filepath.Join(base, "claude")
	if err := os.WriteFile(agent, []byte(updateTestAgent), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", base)
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(base, "source"))
	t.Setenv("ORCA_USER_DATA", filepath.Join(base, "source"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(base, "claude-config"))
	t.Setenv("GORCA_CLAUDE_BIN", agent)
	t.Setenv("UPDATE_TEST_DIR", base)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	var chatID string
	start := func(bin string) (*orcarpc.Client, <-chan error) {
		cmd, _, meta, done := startGoOrcadProcess(t, bin, ptyhost.NativePTYBinarySentinel, "", profile,
			"--bind", "127.0.0.1", "--json", "-allow-deferred-import", "-orca-cli", cli)
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		local, err := orcarpc.NewLocalClientFromMetadata(meta)
		if err != nil {
			t.Fatal(err)
		}
		client := &orcarpc.Client{Local: local}
		t.Cleanup(func() { _ = client.Close() })
		return client, done
	}
	call := func(client *orcarpc.Client, method string, params, out any) {
		t.Helper()
		if err := client.Call(ctx, method, params, out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	waitForFile := func(name string) string {
		t.Helper()
		for ctx.Err() == nil {
			if b, err := os.ReadFile(filepath.Join(base, name)); err == nil && (len(b) > 0 || strings.HasPrefix(name, "answered")) {
				return strings.TrimSpace(string(b))
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("the agent never wrote %s", name)
		return ""
	}
	letGo := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(base, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	readRecord := func() string {
		raw, _ := os.ReadFile(filepath.Join(profile, "agent-sessions", chatID+".json"))
		return string(raw)
	}
	waitForRecord := func(parts ...string) string {
		t.Helper()
		record := ""
		for ctx.Err() == nil {
			record = readRecord()
			if !slices.ContainsFunc(parts, func(s string) bool { return !strings.Contains(record, s) }) {
				return record
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("the chat never held %q: %s", parts, record)
		return ""
	}

	if approval {
		letGo("ask")
	}
	old, oldDone := start(from)
	call(old, "repo.add", map[string]string{"path": t.TempDir(), "kind": "folder"}, nil)
	var worktrees struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	call(old, "worktree.list", nil, &worktrees)
	if len(worktrees.Worktrees) != 1 {
		t.Fatalf("isolated workspace: %+v", worktrees)
	}
	var chat struct {
		SessionID string `json:"sessionId"`
	}
	call(old, "agentSession.create", map[string]any{"worktree": "id:" + worktrees.Worktrees[0].ID, "agent": "claude"}, &chat)
	chatID = chat.SessionID
	if _, err := old.AgentSessionSend(ctx, chatID, 1, "msg_one", "one", nil); err != nil {
		t.Fatal(err)
	}
	agentPID := waitForFile("started-1")
	if queued, err := old.AgentSessionSend(ctx, chatID, 1, "msg_two", "two", nil); err != nil || !queued {
		t.Fatalf("the second message did not wait: queued=%v err=%v", queued, err)
	}

	if approval {
		waitForRecord(`"prompt_ask-1"`)
	}
	if guarded {
		call(old, "gorca.update.restartIfIdle", nil, nil)
	} else {
		call(old, "orcad.control.stop", nil, nil)
	}
	_ = old.Close()
	select {
	case <-oldDone:
	case <-ctx.Done():
		t.Fatal("gorcad did not exit for the update")
	}
	if whileDown {
		letGo("go-1")
		waitForFile("answered-1")
	}

	updated, _ := start(to)
	t.Cleanup(func() {
		stop, release := context.WithTimeout(context.Background(), 5*time.Second)
		defer release()
		_ = updated.Call(stop, "agentSession.close", map[string]any{"sessionId": chatID}, nil)
	})
	letGo("go-1")
	letGo("go-2")
	first := "reply 1 from " + agentPID
	if approval {
		if err := updated.AgentSessionRespondToApproval(ctx, chatID, 1, "prompt_ask-1", 1, "allow"); err != nil {
			t.Fatalf("answer the approval after the update: %v", err)
		}
		first = "allowed " + first
	}
	record := waitForRecord(first, "reply 2 from ")
	if strings.Contains(record, "restarted while this turn was running") || strings.Contains(record, `"outcome":"failure"`) {
		t.Fatalf("the update failed a turn: %s", record)
	}
}
