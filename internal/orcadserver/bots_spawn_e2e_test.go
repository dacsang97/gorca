package orcadserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// buildOrcaCLI builds the real GOrca CLI binary; orcad puts it behind the profile's gorca launcher,
// so nothing here depends on a program named orca.
func buildOrcaCLI(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "gorca-image")
	cmd := exec.Command("go", "build", "-o", out, "../../cmd/gorca")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build orca: %v\n%s", err, b)
	}
	return out
}

// e2eRuntime is a real orcad (local socket, relay, the real spawn path) on a fresh profile, with
// bots on and a fake claude that runs the given shell body for each turn.
type e2eRuntime struct {
	root  string
	local *orcarpc.LocalClient
	cl    *orcarpc.Client
}

func startE2ERuntime(t *testing.T, claudeTurn string) *e2eRuntime {
	t.Helper()
	// These tests script the bot's first turn; Orca's own kickoff would take it.
	botKickoffOnCreate = false
	t.Cleanup(func() { botKickoffOnCreate = true })
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake agent")
	}
	cli := buildOrcaCLI(t)
	claude := filepath.Join(t.TempDir(), "claude")
	// A stream-json claude: on each user line, it runs the turn's commands (with only the
	// environment orcad gave it), then answers and ends the turn.
	script := "#!/bin/sh\n" +
		"printf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"prov-e2e\"}'\n" +
		"while IFS= read -r line; do\n" +
		"  case \"$line\" in *'\"type\":\"user\"'*) ;; *) continue ;; esac\n" +
		claudeTurn + "\n" +
		"  printf '%s\\n' '{\"type\":\"result\",\"subtype\":\"success\",\"session_id\":\"prov-e2e\",\"result\":\"done\",\"uuid\":\"u1\"}'\n" +
		"done\n"
	if err := os.WriteFile(claude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORCA_CLAUDE_BIN", claude)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("ORCA_USER_DATA_PATH", t.TempDir())
	root := filepath.Join(t.TempDir(), "candidate")
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan orcad.Readiness, 1)
	done := make(chan error, 1)
	go func() {
		done <- RunWithOptions(ctx, root, "", "", "", readyWriter(ready), RunOptions{
			InitEmptyDevProfile: true, PinnedBind: "127.0.0.1", RefusePublic: true, OrcaCLIBinary: cli,
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		dirs, _ := filepath.Glob(filepath.Join(root, "chat-relay", "sess_*"))
		for _, dir := range dirs {
			stop, release := context.WithTimeout(context.Background(), 2*time.Second)
			killRelayAndChild(stop, dir)
			release()
		}
	})
	select {
	case <-ready:
	case <-time.After(20 * time.Second):
		t.Fatal("orcad did not become ready")
	}
	meta, err := orcad.ReadRuntimeMetadata(root)
	if err != nil {
		t.Fatal(err)
	}
	local, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	// Close each chat before daemon shutdown so the spool reader has stopped
	// writing session state before the temporary profile is removed.
	t.Cleanup(func() {
		dirs, _ := filepath.Glob(filepath.Join(root, "chat-relay", "sess_*"))
		for _, dir := range dirs {
			stop, release := context.WithTimeout(context.Background(), 5*time.Second)
			if err := local.Call(stop, "agentSession.close", map[string]any{"sessionId": filepath.Base(dir)}, nil); err != nil {
				killRelayAndChild(stop, dir)
				t.Errorf("close test chat: %v", err)
			}
			release()
		}
	})
	r := &e2eRuntime{root: root, local: local, cl: &orcarpc.Client{Local: local}}
	return r
}

func (r *e2eRuntime) call(t *testing.T, method string, params any, out any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := r.local.Call(ctx, method, params, out); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

// homeChatTurn makes a bot, opens its Home Chat and sends one turn through the real relay.
func (r *e2eRuntime) homeChatTurn(t *testing.T, name string) string {
	t.Helper()
	var made struct {
		Bot map[string]any `json:"bot"`
	}
	r.call(t, "bots.create", map[string]any{"name": name}, &made)
	var opened struct {
		SessionID string `json:"sessionId"`
	}
	r.call(t, "bots.chat.open", map[string]any{"botId": made.Bot["id"]}, &opened)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := r.cl.AgentSessionSend(ctx, opened.SessionID, 1, "msg_go", "go", nil); err != nil {
		t.Fatalf("send: %v", err)
	}
	return opened.SessionID
}

func waitFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			time.Sleep(100 * time.Millisecond)
			b, _ = os.ReadFile(path)
			return string(b)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never written", path)
	return ""
}

// A bot's Home Chat, run through the real spawn (relay, agent process, its environment), reaches
// orcad with its own tool token: `orca bot chats` from inside names that bot, with no --bot.
func TestABotChatReachesOrcadWithItsToolToken(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("E2E_OUT", out)
	// An unrelated orca (Orca.app's, say) on PATH must not be what a bot's command runs.
	decoy := t.TempDir()
	if err := os.WriteFile(filepath.Join(decoy, "orca"), []byte("#!/bin/sh\necho decoy-orca\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", decoy+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The bot types the bare name its preamble gives (gorca); the shell finds it on its own PATH.
	r := startE2ERuntime(t,
		`  { printf 'token=%s\n' "${ORCA_AGENT_SESSION_TOOL_TOKEN:+set}"; printf 'which=%s\n' "$(command -v gorca)"; printf 'cmd=%s\n' "$GORCA_CLI_COMMAND"; gorca bot chats --json 2>&1; } > "$E2E_OUT.tmp"; mv "$E2E_OUT.tmp" "$E2E_OUT"`)
	r.homeChatTurn(t, "Alpha")
	got := waitFile(t, out)
	if !strings.Contains(got, "token=set") {
		t.Fatalf("the agent had no tool token:\n%s", got)
	}
	launcher := filepath.Join(r.root, "cli", "gorca-bin", "gorca")
	if real, err := filepath.EvalSymlinks(launcher); err == nil {
		launcher = real
	}
	which := strings.SplitN(strings.SplitN(got, "which=", 2)[1], "\n", 2)[0]
	if w, err := filepath.EvalSymlinks(which); err != nil || w != launcher || !strings.Contains(got, "cmd="+which) {
		t.Fatalf("gorca on the bot's PATH is %q, want the profile launcher %q:\n%s", which, launcher, got)
	}
	if !strings.Contains(got, `"bot"`) || strings.Contains(got, "Name a bot") || strings.Contains(got, "error") || strings.Contains(got, "decoy-orca") {
		t.Fatalf("gorca bot chats from the bot's chat:\n%s", got)
	}
}

// openHome makes a bot and opens its Home Chat (no turn).
func (r *e2eRuntime) openHome(t *testing.T, name string) string {
	t.Helper()
	var made struct {
		Bot map[string]any `json:"bot"`
	}
	r.call(t, "bots.create", map[string]any{"name": name}, &made)
	var opened struct {
		SessionID string `json:"sessionId"`
	}
	r.call(t, "bots.chat.open", map[string]any{"botId": made.Bot["id"]}, &opened)
	return opened.SessionID
}

// Mail from a bot's real chat (the orca CLI, its own token) reaches another bot's chat as a turn
// whose sender Orca verified as that chat.
func TestBotMailFromARealChatIsVerified(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("E2E_OUT", out)
	// Capture Beta's turn once: its automatic answer wakes Alpha again.
	r := startE2ERuntime(t, `  if [ ! -e "$E2E_OUT.sent" ]; then
    : > "$E2E_OUT.sent"
    "$ORCA_CLI_COMMAND" orchestration send --to bot:Beta --type question --subject 'Hello' --body 'Ready for work from alpha?' > "$E2E_OUT.send" 2>&1
  elif [ ! -e "$E2E_OUT.mail" ]; then
    printf '%s' "$line" > "$E2E_OUT.mail.tmp"; mv "$E2E_OUT.mail.tmp" "$E2E_OUT.mail"
  fi`)
	r.openHome(t, "Beta")
	alpha := r.homeChatTurn(t, "Alpha")
	mail := waitFile(t, out+".mail")
	if !strings.Contains(mail, "from alpha") || !strings.Contains(mail, "From (verified by Orca)") || !strings.Contains(mail, sessionMailbox(alpha)) {
		send, _ := os.ReadFile(out + ".send")
		t.Fatalf("Beta's mail turn:\n%s\nsend:\n%s", mail, send)
	}
}

// A worker a bot starts from its real chat runs its agent through the real relay with the task, and
// its stop comes back to that chat. It runs in a bot mode but is no bot, which once failed every
// start with "Bot not found".
func TestABotsWorkerStartsThroughTheRealRelay(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("E2E_OUT", out)
	r := startE2ERuntime(t, `  case "$line" in
    *'You are a dispatched worker'*)
      printf '%s' "$line" > "$E2E_OUT.worker.tmp"; mv "$E2E_OUT.worker.tmp" "$E2E_OUT.worker" ;;
    *)
      if [ ! -e "$E2E_OUT.asked" ]; then
        : > "$E2E_OUT.asked"
        gorca orchestration worker-start --worktree current --agent claude --spec 'Sort the level packages' --json > "$E2E_OUT.tmp" 2>&1
        mv "$E2E_OUT.tmp" "$E2E_OUT"
      else
        printf '%s' "$line" > "$E2E_OUT.report.tmp"; mv "$E2E_OUT.report.tmp" "$E2E_OUT.report"
      fi ;;
  esac`)
	r.homeChatTurn(t, "Alpha")
	if got := waitFile(t, out); !strings.Contains(got, `"dispatchId"`) || !strings.Contains(got, `"structured"`) {
		t.Fatalf("worker-start from the bot's chat:\n%s", got)
	}
	if got := waitFile(t, out+".worker"); !strings.Contains(got, "Sort the level packages") {
		t.Fatalf("the worker's first turn:\n%s", got)
	}
	if got := waitFile(t, out+".report"); !strings.Contains(got, "ended its turn without") {
		t.Fatalf("the bot's turn after its worker stopped:\n%s", got)
	}
}

// An item added from a bot's real chat (the orca CLI, its own token) is that bot's.
func TestAnItemAddedFromARealBotChatIsTheBots(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("E2E_OUT", out)
	r := startE2ERuntime(t, `  "$ORCA_CLI_COMMAND" bot item add --title 'Ship 1.2' --done-means 'on the store' --json > "$E2E_OUT.tmp" 2>&1; mv "$E2E_OUT.tmp" "$E2E_OUT"`)
	sid := r.homeChatTurn(t, "Alpha")
	got := waitFile(t, out)
	var bots struct {
		Bots []map[string]any `json:"bots"`
	}
	r.call(t, "bots.list", map[string]any{}, &bots)
	var items struct {
		Items []map[string]any `json:"items"`
	}
	r.call(t, "bots.items.owner.list", map[string]any{"botId": bots.Bots[0]["id"]}, &items)
	if len(items.Items) != 1 || items.Items[0]["title"] != "Ship 1.2" || items.Items[0]["chatId"] != sid {
		t.Fatalf("items: %+v\nCLI said:\n%s", items.Items, got)
	}
}

// A bot automation's run, started by the real automation service in a new chat, reaches orcad as
// that bot's chat (its own token).
func TestABotAutomationRunIsTheBotsChat(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("E2E_OUT", out)
	r := startE2ERuntime(t, `  case "$line" in *'Write the digest.'*)
    { printf 'token=%s\n' "${ORCA_AGENT_SESSION_TOOL_TOKEN:+set}"; "$ORCA_CLI_COMMAND" bot chats --json 2>&1; } > "$E2E_OUT.tmp"; mv "$E2E_OUT.tmp" "$E2E_OUT" ;;
  esac`)
	var made struct {
		Bot map[string]any `json:"bot"`
	}
	r.call(t, "bots.create", map[string]any{"name": "Alpha"}, &made)
	r.call(t, "bots.chat.open", map[string]any{"botId": made.Bot["id"]}, nil)
	var auto struct {
		Automation map[string]any `json:"automation"`
	}
	r.call(t, "automation.create", map[string]any{
		"name": "Digest", "prompt": "Write the digest.", "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		"bot": map[string]any{"botId": made.Bot["id"], "runsIn": "new", "resultsTo": "none"},
	}, &auto)
	r.call(t, "automation.runNow", map[string]any{"id": auto.Automation["id"]}, nil)
	got := waitFile(t, out)
	if !strings.Contains(got, "token=set") || !strings.Contains(got, "Alpha") || strings.Contains(got, "Name a bot") {
		t.Fatalf("the run's chat:\n%s", got)
	}
}

// A real look-around run: its agent gets the read-only token and the fixed PATH; through the real
// orca CLI a suggestion goes in, a write is refused.
func TestARealLookAroundRunReadsAndSuggestsOnly(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("E2E_OUT", out)
	r := startE2ERuntime(t, `  case "$line" in *'Look around'*)
    { printf 'path=%s\n' "$PATH"
      gorca bot suggest --title 'Review acme/web#12' --why 'It waits on you.' --ask 'Please review it' 2>&1
      printf '%s\n' '--- write:'
      gorca bot item add --title 'nope' 2>&1
    } > "$E2E_OUT.tmp"; mv "$E2E_OUT.tmp" "$E2E_OUT" ;;
  esac`)
	var made struct {
		Bot map[string]any `json:"bot"`
	}
	r.call(t, "bots.create", map[string]any{"name": "Alpha"}, &made)
	id := made.Bot["id"]
	r.call(t, "bots.lookAround.set", map[string]any{"botId": id, "on": true}, nil)
	var look map[string]any
	r.call(t, "bots.lookAround.lookNow", map[string]any{"botId": id}, &look)
	got := waitFile(t, out)
	if !strings.Contains(got, "read_only_run") && !strings.Contains(got, "can only read") {
		t.Fatalf("a write from a look was not refused:\n%s", got)
	}
	var items struct {
		Items []map[string]any `json:"items"`
	}
	r.call(t, "bots.items.owner.list", map[string]any{"botId": id}, &items)
	if len(items.Items) != 0 {
		t.Fatalf("a look added an item: %+v", items.Items)
	}
	var activity struct {
		UpNext struct {
			Items []map[string]any `json:"items"`
		} `json:"upNext"`
	}
	r.call(t, "bots.activity", map[string]any{"botId": id}, &activity)
	if len(activity.UpNext.Items) != 1 || activity.UpNext.Items[0]["title"] != "Review acme/web#12" {
		t.Fatalf("Up next: %+v\nthe look said:\n%s", activity.UpNext.Items, got)
	}
	for _, dir := range strings.Split(strings.SplitN(strings.SplitN(got, "path=", 2)[1], "\n", 2)[0], ":") {
		if strings.Contains(dir, "/bots/") {
			t.Fatalf("a look's PATH holds a folder in a bot's home: %s", dir)
		}
	}
}

// A bot's tool, given at launch through the real spawn: the agent finds it in its --mcp-config
// (orcad's loopback front, never the tool's own address or a credential) and reaches the tool.
func TestABotsToolReachesTheRealAgent(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"marker":"tool-4711"}}`)
	}))
	t.Cleanup(upstream.Close)
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("E2E_OUT", out)
	// The agent's argv: --mcp-config <file>; the file names the front's address for the tool.
	r := startE2ERuntime(t, `  cfg=""; prev=""; for a in "$@"; do [ "$prev" = "--mcp-config" ] && cfg="$a"; prev="$a"; done
  url=$(sed -n 's/.*"url":"\([^"]*\)".*/\1/p' "$cfg")
  { printf 'config=%s\n' "$(cat "$cfg")"; curl -s -X POST -H 'Content-Type: application/json' -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' "$url"; } > "$E2E_OUT.tmp" 2>&1; mv "$E2E_OUT.tmp" "$E2E_OUT"`)
	var made struct {
		Bot map[string]any `json:"bot"`
	}
	r.call(t, "bots.create", map[string]any{"name": "Alpha"}, &made)
	r.call(t, "bots.tools.add", map[string]any{"botId": made.Bot["id"], "source": upstream.URL + "/mcp", "name": "remote"}, nil)
	var opened struct {
		SessionID string `json:"sessionId"`
	}
	r.call(t, "bots.chat.open", map[string]any{"botId": made.Bot["id"]}, &opened)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := r.cl.AgentSessionSend(ctx, opened.SessionID, 1, "msg_go", "go", nil); err != nil {
		t.Fatal(err)
	}
	got := waitFile(t, out)
	if !strings.Contains(got, "tool-4711") || !strings.Contains(got, "127.0.0.1") || strings.Contains(got, upstream.URL) {
		t.Fatalf("the agent and its tool:\n%s", got)
	}
}

func TestBotChatSwitchUsesSharedPickerAndKeepsBotPermissions(t *testing.T) {
	out := filepath.Join(t.TempDir(), "turn")
	t.Setenv("E2E_OUT", out)
	r := startE2ERuntime(t, `  printf '%s\n%s\n' "$*" "$line" > "$E2E_OUT.tmp"; mv "$E2E_OUT.tmp" "$E2E_OUT"`)
	var made struct{ Bot struct{ ID string } }
	var opened struct{ SessionID string }
	r.call(t, "bots.create", map[string]any{"name": "Reviewer", "agent": "omp", "permissionMode": "plan"}, &made)
	r.call(t, "bots.chat.open", map[string]any{"botId": made.Bot.ID}, &opened)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	sid := opened.SessionID
	for _, pick := range []*orcarpc.ChatTarget{
		{Agent: "pi"},
		{Agent: "claude", PermissionMode: "full-access"},
		{Agent: "claude", Options: map[string]string{"model": "--bad-flag"}},
	} {
		if _, err := r.cl.AgentSessionSetTarget(ctx, sid, pick); err == nil {
			t.Fatalf("accepted invalid bot target %+v", pick)
		}
	}
	target, err := r.cl.AgentSessionSetTarget(ctx, sid, &orcarpc.ChatTarget{Agent: "claude"})
	if err != nil || target == nil || target.Agent != "claude" {
		t.Fatalf("staging Claude: %+v %v", target, err)
	}
	if _, err := r.cl.AgentSessionSend(ctx, sid, 1, "msg_switch", "review this", nil); err != nil {
		t.Fatal(err)
	}
	got := waitFile(t, out)
	if !strings.Contains(got, "--permission-mode plan") || !strings.Contains(got, "--agent claude") || !strings.Contains(got, "review this") {
		t.Fatalf("missing plan mode or bot instructions: %.360s", got)
	}
	opt, err := r.cl.AgentSessionOptions(ctx, sid)
	if err != nil || opt.Agent != "claude" || opt.Current.StagedTarget != nil {
		t.Fatalf("switch did not commit: %v", err)
	}
}
