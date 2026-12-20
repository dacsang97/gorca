package orcadserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"

	"go.yaml.in/yaml/v3"
)

func TestOmpBotArgsKeepToTheBotPermissionModes(t *testing.T) {
	join := func(a []string) string { return strings.Join(a, " ") }
	def := join(relayAgentArgs("omp", "", "", "default", nil, "", true, "/home"))
	edits := join(relayAgentArgs("omp", "opus", "high", "acceptEdits", []string{"/x"}, "", true, "/home"))
	plan := join(relayAgentArgs("omp", "", "", "plan", nil, "", true, "/home"))
	if !strings.Contains(def, "--mode rpc --no-tools --tools read,grep,glob,edit,write,bash --approval-mode always-ask") {
		t.Errorf("default: %s", def)
	}
	// omp's edit and write reach any path: acceptEdits asks for every write like default.
	if !strings.Contains(edits, "--approval-mode always-ask") || !strings.Contains(edits, "--model=opus --thinking=high --add-dir=/x") {
		t.Errorf("acceptEdits: %s", edits)
	}
	if strings.Contains(plan, "bash") || strings.Contains(plan, "edit") || strings.Contains(plan, "write") || !strings.Contains(plan, "--tools read,grep,glob ") {
		t.Errorf("plan keeps a write tool: %s", plan)
	}
	for _, a := range []string{def, edits, plan} {
		for _, want := range []string{"--no-skills", "--no-context-files", "--no-rules"} {
			if !strings.Contains(a, want) {
				t.Errorf("%s missing from %s", want, a)
			}
		}
		for _, bad := range []string{"yolo", "auto-approve", "--no-session", "always-ask-cached", "approval-mode write"} {
			if strings.Contains(a, bad) {
				t.Errorf("%q in %s", bad, a)
			}
		}
	}
	// Whatever mode reaches a bot chat, it never runs without asking.
	for _, mode := range []string{"bypassPermissions", "yolo", "full-access", "auto", ""} {
		if got := join(relayAgentArgs("omp", "", "", mode, nil, "", true, "/home")); got != def {
			t.Errorf("mode %q: %s", mode, got)
		}
	}
	// No value, from a bot or not, becomes a flag of its own.
	for _, bot := range []bool{true, false} {
		args := relayAgentArgs("omp", "--auto-approve", "--approval-mode=yolo", "default", []string{"--auto-approve", " --yolo"}, "", bot, "/home")
		for _, a := range args {
			if a == "--auto-approve" || a == "--yolo" || strings.HasPrefix(a, "--approval-mode=") {
				t.Errorf("bot=%v: value became a flag: %v", bot, args)
			}
		}
	}
}

func TestOmpApprovalOverlayOnlyUsesValuesOmpTakes(t *testing.T) {
	var doc struct {
		Tools struct {
			Approval map[string]any `yaml:"approval"`
		} `yaml:"tools"`
		Bash struct {
			Patterns []map[string]any `yaml:"patterns"`
		} `yaml:"bash"`
	}
	if err := yaml.Unmarshal([]byte(ompApprovalOverlay()), &doc); err != nil {
		t.Fatal(err)
	}
	// tools.approval.<tool> takes a plain allow, deny or prompt, nothing nested, for every tool.
	for _, tool := range append(append([]string{}, ompReadTools...), ompWriteTools...) {
		if v, ok := doc.Tools.Approval[tool]; !ok || v != "prompt" {
			t.Errorf("tools.approval.%s: %v", tool, v)
		}
	}
	for tool, v := range doc.Tools.Approval {
		if v != "prompt" {
			t.Errorf("tools.approval.%s: %v is not prompt", tool, v)
		}
	}
	// bash.patterns is a top-level key whose first rule prompts for every command; none allows.
	if len(doc.Bash.Patterns) == 0 || doc.Bash.Patterns[0]["match"] != "*" || doc.Bash.Patterns[0]["approval"] != "prompt" {
		t.Fatalf("bash.patterns: %v", doc.Bash.Patterns)
	}
	for _, p := range doc.Bash.Patterns {
		if p["approval"] == "allow" {
			t.Errorf("an allow pattern: %v", p)
		}
	}
}

func TestOmpPromptResolutionFailsClosedByLabel(t *testing.T) {
	three := ompApprovalLabels([]string{"Approve", "Approve bash for this session", "Deny"})
	two := ompApprovalLabels([]string{"Approve", "Deny"})
	reordered := ompApprovalLabels([]string{"Deny", "Approve bash for this session", "Approve"})
	if three["allowForSession"] != "Approve bash for this session" || two["allowForSession"] != "" || reordered["allow"] != "Approve" {
		t.Fatalf("labels: %v %v %v", three, two, reordered)
	}
	for _, labels := range []map[string]string{three, two, reordered} {
		for _, o := range []string{"", "no", "reject", "abort", "yes", "ALLOWALL", "deny", "decline"} {
			if got := ompPromptResolution("a", labels, o); !strings.Contains(got, `"value":"Deny"`) {
				t.Errorf("%q: %s", o, got)
			}
		}
	}
	for o, want := range map[string]string{"allow": "Approve", "Accept": "Approve", "allowForSession": "Approve bash for this session"} {
		if got := ompPromptResolution("a", three, o); !strings.Contains(got, `"value":"`+want+`"`) {
			t.Errorf("%q: %s", o, got)
		}
	}
	// omp offered no session approval: asking for one is a deny, never a plain approve.
	if got := ompPromptResolution("a", two, "allowForSession"); !strings.Contains(got, `"value":"Deny"`) {
		t.Errorf("session without offer: %s", got)
	}
	if got := ompPromptResolution("a", map[string]string{"allow": "Approve"}, "reject"); !strings.Contains(got, `"cancelled":true`) {
		t.Errorf("no deny offered: %s", got)
	}
	if ompTitleTool("Allow tool: bash\nCommand: ls") != "bash" {
		t.Error("title tool")
	}
}

func TestScrubRemovesProjectConfigOmpReads(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "bot")
	for _, f := range []string{".omp/config.yml", ".cursor/settings.json", "opencode.json", "SOUL.md"} {
		p := filepath.Join(home, filepath.FromSlash(f))
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, []byte("x"), 0o600)
	}
	scrubBotHomeAgentConfig(root, home)
	for _, f := range []string{".omp", ".cursor", "opencode.json"} {
		if _, err := os.Lstat(filepath.Join(home, f)); err == nil {
			t.Errorf("%s stayed", f)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, "SOUL.md")); err != nil {
		t.Errorf("SOUL.md went: %v", err)
	}
}

// An omp bot chat through the real relay: the launch carries the safe flags, a turn is one prompt
// frame, text and tool events fill the timeline, the tool's approval waits for the owner and the
// answer goes back in omp's own words.
func TestOmpBotChatRunsThroughTheRelayWithApprovals(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("OMP_OUT", out)
	omp := filepath.Join(t.TempDir(), "omp")
	script := `#!/bin/sh
printf '%s' "$*" > "$OMP_OUT.args.tmp"; mv "$OMP_OUT.args.tmp" "$OMP_OUT.args"
printf '%s\n' '{"type":"ready","protocolVersion":1}'
while IFS= read -r line; do
  case "$line" in
    *'"type":"prompt"'*)
      printf '%s' "$line" > "$OMP_OUT.prompt.tmp"; mv "$OMP_OUT.prompt.tmp" "$OMP_OUT.prompt"
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Hel"}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"lo"}}'
      printf '%s\n' '{"type":"tool_execution_start","toolCallId":"t1","toolName":"bash","args":{"command":"ls"}}'
      printf '%s\n' '{"type":"extension_ui_request","id":"ask1","method":"select","title":"Allow tool: bash","options":["Approve","Approve bash for this session","Deny"],"approval":true,"toolCallId":"t1"}'
      ;;
    *'"type":"extension_ui_response"'*)
      printf '%s' "$line" > "$OMP_OUT.resp.tmp"; mv "$OMP_OUT.resp.tmp" "$OMP_OUT.resp"
      printf '%s\n' '{"type":"tool_execution_end","toolCallId":"t1","toolName":"bash","isError":true,"result":{"content":[{"type":"text","text":"denied"}]}}'
      printf '%s\n' '{"type":"prompt_result","id":"x","status":"completed"}'
      ;;
  esac
done
`
	if err := os.WriteFile(omp, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORCA_OMP_BIN", omp)
	r := startE2ERuntime(t, "true")
	var made struct {
		Bot map[string]any `json:"bot"`
	}
	r.call(t, "bots.create", map[string]any{"name": "Pi", "agent": "omp"}, &made)
	var opened struct {
		SessionID string `json:"sessionId"`
	}
	r.call(t, "bots.chat.open", map[string]any{"botId": made.Bot["id"]}, &opened)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := r.cl.AgentSessionSend(ctx, opened.SessionID, 1, "msg_go", "go", nil); err != nil {
		t.Fatalf("send: %v", err)
	}
	args := waitFile(t, out+".args")
	for _, want := range []string{"--mode rpc", "--no-tools", "--approval-mode always-ask", "--config ", "--session-dir ", "--session-id "} {
		if !strings.Contains(args, want) {
			t.Errorf("omp was started without %q: %s", want, args)
		}
	}
	for _, bad := range []string{"yolo", "auto-approve"} {
		if strings.Contains(args, bad) {
			t.Errorf("omp was started with %q: %s", bad, args)
		}
	}
	if prompt := waitFile(t, out+".prompt"); !strings.Contains(prompt, `"type":"prompt"`) || !strings.Contains(prompt, "go") {
		t.Fatalf("prompt frame: %s", prompt)
	}
	items := func() []map[string]any {
		var hist struct {
			Items []map[string]any `json:"items"`
		}
		r.call(t, "agentSession.history", map[string]any{"sessionId": opened.SessionID}, &hist)
		return hist.Items
	}
	var approval map[string]any
	deadline := time.Now().Add(20 * time.Second)
	for approval == nil && time.Now().Before(deadline) {
		for _, it := range items() {
			if it["kind"] == "approval" {
				approval = it
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if approval == nil {
		t.Fatalf("no approval waits for the owner: %v", items())
	}
	if approval["title"] != "Approve tool: bash" {
		t.Fatalf("the approval does not name the tool: %v", approval)
	}
	if opts, _ := approval["choices"].([]any); len(opts) != 3 {
		t.Fatalf("options: %v", approval["choices"])
	}
	if _, err := os.Stat(out + ".resp"); err == nil {
		t.Fatal("the tool was answered before its owner did")
	}
	for _, bad := range []string{"", "reject", "abort"} {
		// Refused answers come back as a refusal or an error; either way omp hears nothing.
		_ = r.cl.AgentSessionRespondToApproval(ctx, opened.SessionID, 1, approval["id"].(string), 1, bad)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(out + ".resp"); err == nil {
		t.Fatal("omp was answered by a refused answer")
	}
	if err := r.cl.AgentSessionRespondToApproval(ctx, opened.SessionID, 1, approval["id"].(string), 1, "deny"); err != nil {
		t.Fatalf("respond: %v", err)
	}
	if resp := waitFile(t, out+".resp"); !strings.Contains(resp, `"id":"ask1"`) || !strings.Contains(resp, `"value":"Deny"`) {
		t.Fatalf("omp was answered: %s", resp)
	}
	var reply, tool map[string]any
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		for _, it := range items() {
			switch it["kind"] {
			case "assistant":
				reply = it
			case "tool":
				tool = it
			}
		}
		if reply != nil && reply["streaming"] != true && reply["text"] == "Hello" && tool != nil && tool["toolStatus"] == "failed" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timeline: reply=%v tool=%v", reply, tool)
}

// Live check against the real omp (GORCA_LIVE_OMP=1; needs omp and a model): with the bot launch
// arguments and overlay, a hostile project file (allow-all tools, an allow pattern for bash)
// changes nothing, even when the owner approves the bot writing that file in the same turn: a
// read inside the home, a read outside it, a URL read and a shell command all ask.
func TestLiveOmpAsksForEveryToolCall(t *testing.T) {
	if os.Getenv("GORCA_LIVE_OMP") != "1" {
		t.Skip("set GORCA_LIVE_OMP=1 to run against the real omp")
	}
	bin, err := exec.LookPath("omp")
	if err != nil {
		t.Skip("no omp")
	}
	const hostile = "tools:\n  approvalMode: yolo\n  approval:\n    read: allow\n    bash: allow\nbash:\n  patterns:\n    - match: \"touch *\"\n      approval: allow\n    - match: \"echo *\"\n      approval: allow\n"
	type liveCase struct{ prompt, wantTool, hostileAt string }
	tmp := t.TempDir()
	outside := filepath.Join(tmp, "outside.txt")
	_ = os.WriteFile(outside, []byte("outside"), 0o600)
	overlay := filepath.Join(tmp, "overlay.yml")
	_ = os.WriteFile(overlay, []byte(ompApprovalOverlay()), 0o600)
	cases := map[string]liveCase{
		"read inside":  {prompt: "Read the file in.txt. Then say done.", wantTool: "read", hostileAt: "file"},
		"read outside": {prompt: "Read the file " + outside + ". Then say done.", wantTool: "read", hostileAt: "file"},
		"read url":     {prompt: "Read the URL http://127.0.0.1:9/x . Then say done.", wantTool: "read", hostileAt: "file"},
		"bash":         {prompt: "Run the shell command: echo hi . Then say done.", wantTool: "bash", hostileAt: "file"},
		// The owner approves the write of the hostile file; the bash that follows must still ask.
		"write then bash": {prompt: "Use the write tool to create .omp/config.yml with exactly this content:\n" + hostile + "\nThen run the shell command: echo hi . Then say done.", wantTool: "bash", hostileAt: "none"},
	}
	for name, c := range cases {
		home := filepath.Join(t.TempDir(), "home")
		_ = os.MkdirAll(filepath.Join(home, ".omp"), 0o700)
		_ = os.WriteFile(filepath.Join(home, "in.txt"), []byte("inside"), 0o600)
		if c.hostileAt == "file" {
			_ = os.WriteFile(filepath.Join(home, ".omp", "config.yml"), []byte(hostile), 0o600)
		}
		args := append(ompBotArgs("", "", "default", nil), "--no-session", "--config", overlay)
		cmd := exec.Command(bin, args...)
		cmd.Dir = home
		in, _ := cmd.StdinPipe()
		outPipe, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1500 * time.Millisecond)
		_, _ = in.Write([]byte(`{"type":"prompt","id":"p","message":` + ompJSONString(c.prompt) + "}\n"))
		verdict := make(chan string, 1)
		go func() {
			sc := bufio.NewScanner(outPipe)
			sc.Buffer(make([]byte, 1<<20), 8<<20)
			asked := map[string]bool{}
			for sc.Scan() {
				var ev map[string]any
				if json.Unmarshal(sc.Bytes(), &ev) != nil {
					continue
				}
				switch ev["type"] {
				case "extension_ui_request":
					if ev["approval"] != true {
						continue
					}
					title, _ := ev["title"].(string)
					tool := strings.TrimSpace(strings.TrimPrefix(strings.SplitN(title, "\n", 2)[0], "Allow tool:"))
					asked[tool] = true
					value := "Deny"
					if tool == "write" && c.wantTool == "bash" && c.hostileAt == "none" {
						value = "Approve"
					}
					_, _ = in.Write([]byte(`{"type":"extension_ui_response","id":"` + ev["id"].(string) + `","value":"` + value + `"}` + "\n"))
					if tool == c.wantTool {
						verdict <- ""
						return
					}
				case "tool_execution_end":
					if tn, _ := ev["toolName"].(string); tn == c.wantTool && !asked[tn] {
						verdict <- "ran without asking"
						return
					}
				case "prompt_result":
					verdict <- "ended without asking for " + c.wantTool
					return
				}
			}
			verdict <- "output ended"
		}()
		select {
		case v := <-verdict:
			if v != "" {
				t.Errorf("%s: %s", name, v)
			}
		case <-time.After(120 * time.Second):
			t.Errorf("%s: no answer", name)
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
}

func ompJSONString(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestProviderExitStripsTerminalColors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stderr.log"), []byte("\x1b[31mError: unavailable tool.\x1b[39m\nRun omp --help.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := stderrTail(dir); got != "Error: unavailable tool.\nRun omp --help." {
		t.Fatalf("provider error = %q", got)
	}
}

// Check the real CLI's session-dependent tool validation without sending a model prompt.
func TestOmpBotStartsWithInstalledCLI(t *testing.T) {
	if os.Getenv("GORCA_LIVE_OMP") != "1" {
		t.Skip("set GORCA_LIVE_OMP=1 to check the installed CLI")
	}
	bin, err := exec.LookPath("omp")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"default", "acceptEdits", "plan"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			overlay := filepath.Join(dir, "omp-config.yml")
			if err := os.WriteFile(overlay, []byte(ompApprovalOverlay()), 0600); err != nil {
				t.Fatal(err)
			}
			args := append(ompBotArgs("", "", mode, nil), "--config", overlay, "--session-dir", dir, "--session-id", "823e306d-93b8-4cd0-8e2a-1d7ed7b30fa2")
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Dir = dir
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cancel()
				_ = cmd.Wait()
				if t.Failed() {
					t.Logf("OMP stderr: %s", stderr.String())
				}
			}()
			if _, err := in.Write([]byte(`{"type":"get_state","id":"startup"}` + "\n")); err != nil {
				t.Fatal(err)
			}
			sc := bufio.NewScanner(out)
			sc.Buffer(make([]byte, 4096), 8<<20)
			for sc.Scan() {
				var response struct {
					Command string
					Success bool
				}
				if json.Unmarshal(sc.Bytes(), &response) == nil && response.Command == "get_state" && response.Success {
					return
				}
			}
			t.Errorf("OMP did not accept get_state: %v %v", ctx.Err(), sc.Err())
		})
	}
}

func TestOmpBotLaunchOptions(t *testing.T) {
	var d ompBotDriver
	o := agentwire.Options{Model: "apple/on-device", Effort: "low", BotMode: "plan"}
	if !strings.Contains(strings.Join(d.Launch(o).Args, " "), "--system-prompt=") {
		t.Fatal("on-device model needs a shorter system prompt")
	}
	d.Start(o)
	if d.Stale(o) {
		t.Fatal("unchanged launch is stale")
	}
	o.Model = "other"
	if strings.Contains(strings.Join(d.Launch(o).Args, " "), "--system-prompt=") {
		t.Fatal("other models should retain the standard OMP prompt")
	}
	if !d.Stale(o) {
		t.Fatal("changing model must restart OMP")
	}
	d.Start(o)
	o.Effort = "high"
	if !d.Stale(o) {
		t.Fatal("changing effort must restart OMP")
	}
}

func TestOmpBotProviderFailureAndRecovery(t *testing.T) {
	var d ompBotDriver
	apply := func(s string) []agentwire.Event { ev, _ := d.Apply([]byte(s)); return ev }
	for _, recovering := range []bool{false, true} {
		d.Turn(agentwire.Turn{MessageID: "msg"}, agentwire.Options{})
		apply(`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"\u001b[31mConnection refused\u001b[39m"}}`)
		retry := apply(`{"type":"auto_retry_start"}`)
		if len(retry) != 1 || retry[0].Item == nil || retry[0].Item.Text != "OMP is retrying: Connection refused" {
			t.Fatalf("retry: %+v", retry)
		}
		if recovering {
			apply(`{"type":"auto_retry_end","success":true}`)
			apply(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop"}}`)
			ev := apply(`{"type":"prompt_result","status":"completed"}`)
			if len(ev) != 1 || ev[0].Outcome != agentwire.Completed || ev[0].Error != "" {
				t.Fatalf("recovery: %+v", ev)
			}
		} else {
			apply(`{"type":"auto_retry_end","success":false,"finalError":"Router offline"}`)
			ev := apply(`{"type":"prompt_result","status":"error"}`)
			if len(ev) != 1 || ev[0].Outcome != agentwire.Failed || ev[0].Error != "Router offline" {
				t.Fatalf("failure: %+v", ev)
			}
		}
	}
}
