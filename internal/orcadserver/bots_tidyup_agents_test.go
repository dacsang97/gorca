package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTidyUpUsesSelectedAgentWithoutChatAccess(t *testing.T) {
	for _, agent := range botAgents {
		t.Run(agent, func(t *testing.T) {
			owner := t.TempDir()
			t.Setenv("HOME", owner)
			t.Setenv("USERPROFILE", owner)
			e := newMailEnv(t)
			const line = "- 2026-12-03: First warm the cache."
			e.seedMemory(t, "# Memory\n"+line+"\n")
			reply := fmt.Sprintf(`[{"op":"demote","lines":["L2#%s"],"topic":"deploy"}]`, shortHash(line))
			if agent == "antigravity" {
				writeFixtureFile(t, filepath.Join(owner, ".gemini", "config", "hooks.json"), "host hooks")
				writeFixtureFile(t, filepath.Join(owner, ".gemini", "antigravity-cli", "settings.json"), "host settings")
				reply = `{"event":"step_update","step":{"notes":[]}}` + "\n" + fmt.Sprintf(`{"event":"result","result":{"status":"SUCCESS","response":%q}}`, reply)
			}
			log := t.TempDir()
			bin := filepath.Join(log, agent)
			writeFixtureFile(t, bin, `#!/bin/sh
set -eu
case "${1:-}" in
  --version) echo 19.9.0; exit ;;
  --print=)
    [ ! -f "$HOME/.gemini/config/hooks.json" ]
    [ ! -f "$HOME/.gemini/antigravity-cli/settings.json" ]
    ;;
  --print|exec|-p) ;;
  *) exit ;;
esac
log=`+shellQuote(log)+`
[ -z "${ORCA_AGENT_SESSION_TOOL_TOKEN:-}${NODE_OPTIONS:-}" ]
[ ! -f MEMORY.md ] && [ ! -f .mcp.json ] || exit 1
pwd > "$log/cwd"
printf '%s\n' "$@" > "$log/args"
cat > "$log/input"
printf '%s\n' `+shellQuote(reply)+"\n")
			t.Setenv("GORCA_"+strings.ToUpper(agent)+"_BIN", bin)
			e.appCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": agent}})
			t.Setenv("ORCA_AGENT_SESSION_TOOL_TOKEN", "must-not-inherit")
			t.Setenv("NODE_OPTIONS", "must-not-inherit")
			out := e.mustCall(t, "bots.tidyUp.now", map[string]any{"botId": e.alpha})
			e.srv.botWork.Wait()
			if out["started"] != true {
				t.Fatalf("did not start: %v", out)
			}
			if st := e.srv.tidyUpState(e.alpha); st.Error != nil {
				t.Fatal(*st.Error)
			}
			if !strings.Contains(e.homeFile(t, e.alpha, "memory/deploy.md"), line) || strings.Contains(e.homeFile(t, e.alpha, "MEMORY.md"), line) {
				t.Fatal("did not apply the selected provider's operation")
			}
			read := func(name string) string {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(log, name))
				if err != nil {
					t.Fatal(err)
				}
				return strings.TrimSpace(string(b))
			}
			if _, err := os.Stat(read("cwd")); !os.IsNotExist(err) {
				t.Fatalf("upkeep left its workspace behind: %v", err)
			}
			args, prompt := strings.ReplaceAll(read("args"), "\n", " "), read("input")
			var required []string
			switch agent {
			case "claude":
				required = []string{"--tools  ", "--strict-mcp-config", "--no-session-persistence", `"disableAllHooks":true`}
			case "codex":
				required = []string{"--sandbox read-only", "--ignore-user-config", "--ignore-rules", "--ephemeral", `web_search="disabled"`, "features.hooks=false", "features.plugins=false", "features.shell_tool=false", "features.unified_exec=false", "mcp_servers={}"}
			case "omp", "pi":
				required = []string{"--no-tools", "--no-extensions", "--no-session", "--no-context-files", "--no-skills"}
				if agent == "omp" {
					required = append(required, "--no-rules", "--untrusted-project")
				} else {
					required = append(required, "--no-mcp")
				}
				if strings.Contains(args, "--tools") {
					t.Fatal("re-enabled built-in tools")
				}
			case "antigravity":
				required = []string{"--no-server", "--sandbox", "--disable-slash-commands", `"toolPermission":"strict"`, `"read_file(*)"`, `"write_file(*)"`, `"command(*)"`, `"mcp(*)"`, `"unsandboxed(*)"`}
				var wire struct {
					Event   string
					Message struct{ Content []struct{ Text string } }
				}
				if json.Unmarshal([]byte(prompt), &wire) != nil || wire.Event != "user" || len(wire.Message.Content) != 1 {
					t.Fatal("expected a single user prompt")
				}
				prompt = wire.Message.Content[0].Text
			default:
				t.Fatalf("missing isolation policy for %s", agent)
			}
			if strings.Contains(args, line) || !strings.Contains(prompt, line) {
				t.Fatal("notes must go through stdin alone")
			}
			for _, flag := range required {
				if !strings.Contains(args, flag) {
					t.Errorf("missing %s in %s", flag, args)
				}
			}
		})
	}
}

func TestTidyUpAntigravityRejectsFailedAndAmbiguousResults(t *testing.T) {
	ok := `{"event":"result","result":{"status":"SUCCESS","response":"[]"}}`
	for _, stream := range []string{
		`{"event":"step_update","step":{"notes":[]}}`,
		`{"event":"result","result":{"status":"ERROR","response":"[]"}}`,
		ok + "\n" + ok,
		ok + "\n{",
	} {
		if _, err := tidyUpAntigravityReply([]byte(stream)); err == nil {
			t.Fatalf("accepted invalid reply: %s", stream)
		}
	}
}

func TestTidyUpRefusesUnavailableAgentWithoutFallingBack(t *testing.T) {
	e := newMailEnv(t)
	e.appCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": "codex"}})
	// A relative command would resolve against the daemon or the run directory.
	t.Chdir(t.TempDir())
	writeFixtureFile(t, "local-codex", "#!/bin/sh\nexit 1\n")
	t.Setenv("GORCA_CODEX_BIN", "local-codex")
	if out := e.mustCall(t, "bots.tidyUp.now", map[string]any{"botId": e.alpha}); out["refused"] != "unavailable" || out["started"] != false {
		t.Fatalf("unexpected launch decision: %v", out)
	}
	if st := e.srv.tidyUpState(e.alpha); st.LastRunAt != 0 || st.Failures != 0 {
		t.Fatalf("refusal spent a slot or counted as a failure: %+v", st)
	}
}

func TestTidyUpBotOptionsCannotReenableTools(t *testing.T) {
	for _, agent := range botAgents {
		args, err := tidyUpArgs(agent, &botLaunch{
			Model:   "--dangerously-skip-permissions",
			Options: map[string]string{"effort": `low" --tools bash`, "permissionMode": "full-access"},
		})
		if err != nil {
			t.Fatal(err)
		}
		line := strings.Join(args, " ")
		if strings.Contains(line, "skip-permissions") || strings.Contains(line, "full-access") || strings.Contains(line, "bash") {
			t.Fatalf("%s: unsafe launch option survived: %s", agent, line)
		}
	}
}

func TestTidyUpManualStartReservesSlot(t *testing.T) {
	e := newMailEnv(t)
	done := make(chan struct{})
	old := tidyUpAgentRun
	tidyUpAgentRun = func(context.Context, string, string, *botLaunch, string) (string, error) {
		<-done
		return "[]", nil
	}
	defer func() {
		close(done)
		e.srv.botWork.Wait()
		tidyUpAgentRun = old
	}()
	params := map[string]any{"botId": e.alpha}
	if out := e.mustCall(t, "bots.tidyUp.now", params); out["started"] != true {
		t.Fatal(out)
	}
	if out := e.mustCall(t, "bots.tidyUp.now", params); out["refused"] != "running" || out["started"] != false {
		t.Fatalf("a second run was admitted: %v", out)
	}
}

func TestTidyUpRejectsOversizedReplyInsteadOfApplyingPrefix(t *testing.T) {
	fakeAgentBinary(t, "codex")
	bin := os.Getenv("GORCA_CODEX_BIN")
	writeFixtureFile(t, bin, "#!/bin/sh\ncat >/dev/null\nprintf '[]%300000s' x\n")
	if _, err := tidyUpAgentRun(context.Background(), bin, "codex", nil, "notes"); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized provider output: %v", err)
	}
}
