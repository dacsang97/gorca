package orcadserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOmpBotArgsKeepToTheBotPermissionModes(t *testing.T) {
	join := func(a []string) string { return strings.Join(a, " ") }
	def := join(relayAgentArgs("omp", "", "", "default", nil, "", true, "/home"))
	edits := join(relayAgentArgs("omp", "opus", "high", "acceptEdits", []string{"/x"}, "", true, "/home"))
	plan := join(relayAgentArgs("omp", "", "", "plan", nil, "", true, "/home"))
	if !strings.Contains(def, "--mode rpc --no-tools --tools read,grep,find,glob,edit,write,bash --approval-mode always-ask") {
		t.Errorf("default: %s", def)
	}
	if !strings.Contains(edits, "--approval-mode write") || !strings.Contains(edits, "--model opus --thinking high --add-dir /x") {
		t.Errorf("acceptEdits: %s", edits)
	}
	if strings.Contains(plan, "bash") || strings.Contains(plan, "edit") || strings.Contains(plan, "write") || !strings.Contains(plan, "--tools read,grep,find,glob ") {
		t.Errorf("plan keeps a write tool: %s", plan)
	}
	// Whatever mode reaches a bot chat, it never runs without asking.
	for _, mode := range []string{"bypassPermissions", "yolo", "full-access", "auto", ""} {
		got := join(relayAgentArgs("omp", "", "", mode, nil, "", true, "/home"))
		if got != def {
			t.Errorf("mode %q: %s", mode, got)
		}
	}
	for _, a := range []string{def, edits, plan} {
		for _, bad := range []string{"yolo", "auto-approve", "--no-session", "always-ask-cached"} {
			if strings.Contains(a, bad) {
				t.Errorf("%q in %s", bad, a)
			}
		}
	}
	// A project file in the bot's home cannot allow what the mode asks about.
	if o := ompApprovalOverlay("default"); !strings.Contains(o, "bash: ask") || !strings.Contains(o, "edit: ask") || !strings.Contains(o, "write: ask") {
		t.Errorf("overlay: %s", o)
	}
	if o := ompApprovalOverlay("acceptEdits"); !strings.Contains(o, "bash: ask") || strings.Contains(o, "bash: allow") {
		t.Errorf("acceptEdits overlay: %s", o)
	}
	if got := ompPromptResolution("a1", []string{"Approve", "Approve bash for this session", "Deny"}, "deny"); !strings.Contains(got, `"value":"Deny"`) {
		t.Errorf("deny: %s", got)
	}
	if got := ompPromptResolution("a1", []string{"Approve", "Approve bash for this session", "Deny"}, "allow"); !strings.Contains(got, `"value":"Approve"`) {
		t.Errorf("allow: %s", got)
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
	if err := r.cl.AgentSessionSend(ctx, opened.SessionID, 1, "go", nil); err != nil {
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
	if _, err := os.Stat(out + ".resp"); err == nil {
		t.Fatal("the tool was answered before its owner did")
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
