package orcadserver

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// fakeOmpLookScript is an `omp acp` that plays one scenario for a look: it records how it was
// started, then answers the handshake and, on the prompt, runs scenario (shell, with ask and upd
// to hand). The conversation is the one real omp 19.8 has.
func fakeOmpLookScript(out, scenario string) string {
	return `#!/bin/sh
OUT='` + out + `'
case "$1" in --version) echo "omp/19.8.12"; exit 0 ;; esac
printf '%s\n' "$*" > "$OUT.args"
export -p > "$OUT.env"
pwd > "$OUT.cwd"
echo $$ > "$OUT.pid"
ask() {
  printf '%s\n' "{\"jsonrpc\":\"2.0\",\"id\":\"$1\",\"method\":\"session/request_permission\",\"params\":{\"sessionId\":\"provider\",\"toolCall\":{\"toolCallId\":\"$2\",\"title\":\"t\",\"kind\":\"$4\",\"rawInput\":$3},\"options\":[{\"optionId\":\"allow_once\",\"name\":\"Allow\",\"kind\":\"allow_once\"},{\"optionId\":\"allow_always\",\"name\":\"Always\",\"kind\":\"allow_always\"},{\"optionId\":\"reject_once\",\"name\":\"Reject\",\"kind\":\"reject_once\"}]}}"
  while IFS= read -r l; do
    case "$l" in *"\"id\":\"$1\""*) printf '%s %s\n' "$2" "$l" >> "$OUT.resp"; break ;; esac
  done
}
form() {
  printf '%s\n' '{"jsonrpc":"2.0","id":"form1","method":"elicitation/create","params":{"sessionId":"provider","mode":"form","message":"Which?","requestedSchema":{"type":"object","properties":{"a":{"type":"string","title":"A"}}}}}'
  while IFS= read -r l; do
    case "$l" in *'"id":"form1"'*) printf 'form %s\n' "$l" >> "$OUT.resp"; break ;; esac
  done
}
upd() { printf '%s\n' "{\"jsonrpc\":\"2.0\",\"method\":\"session/update\",\"params\":{\"sessionId\":\"provider\",\"update\":$1}}"; }
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}' ;;
    *'"method":"session/new"'*) echo new >> "$OUT.methods"; echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"provider"}}' ;;
    *'"method":"session/load"'*) echo load >> "$OUT.methods" ;;
    *'"method":"session/prompt"'*)
` + scenario + `
      echo '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}'
      ;;
  esac
done
`
}

type ompLookRun struct {
	r  *e2eRuntime
	id any
	// out is the prefix of the files the fake omp writes.
	out string
}

// startOmpLook makes an omp bot with Look around on and omp a script playing scenario.
func startOmpLook(t *testing.T, scenario string) *ompLookRun {
	t.Helper()
	withTestedOmp(t, "19.8.12")
	out := filepath.Join(t.TempDir(), "omp")
	t.Setenv("INHERITED_SECRET", "must-not-reach-a-look")
	r := startE2ERuntime(t, "true")
	script := filepath.Join(t.TempDir(), "omp")
	if err := os.WriteFile(script, []byte(fakeOmpLookScript(out, scenario)), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORCA_OMP_BIN", script)
	var made struct {
		Bot map[string]any `json:"bot"`
	}
	r.call(t, "bots.create", map[string]any{"name": "Looker", "agent": "omp"}, &made)
	run := &ompLookRun{r: r, id: made.Bot["id"], out: out}
	r.call(t, "bots.lookAround.set", map[string]any{"botId": run.id, "on": true}, nil)
	return run
}

// look asks for a look and waits for it to end; it returns the bot's Look around state.
func (o *ompLookRun) look(t *testing.T) (state map[string]any, info map[string]any) {
	t.Helper()
	var started map[string]any
	o.r.call(t, "bots.lookAround.lookNow", map[string]any{"botId": o.id}, &started)
	if started["started"] != true {
		t.Fatalf("look now: %+v", started)
	}
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		var activity struct {
			UpNext struct {
				State map[string]any `json:"state"`
			} `json:"upNext"`
			LookAround map[string]any `json:"lookAround"`
		}
		o.r.call(t, "bots.activity", map[string]any{"botId": o.id}, &activity)
		st := activity.UpNext.State
		if (st != nil && st["running"] == false && st["lastLookedAt"] != nil) || (st == nil && activity.LookAround["on"] == false) {
			return st, activity.LookAround
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the look did not end")
	return nil, nil
}

func (o *ompLookRun) read(name string) string {
	b, _ := os.ReadFile(o.out + "." + name)
	return string(b)
}

const askedScenario = `
      upd '{"sessionUpdate":"tool_call","toolCallId":"t1","name":"bash","title":"gh","kind":"execute","status":"pending","rawInput":{"command":"gh pr view 12"}}'
      ask ask1 t1 '{"command":"gh pr view 12"}' execute
      upd '{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"in_progress"}'
      upd '{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"completed","rawOutput":"PR 12"}'
      upd '{"sessionUpdate":"tool_call","toolCallId":"t2","name":"write","title":"w","kind":"edit","status":"pending","rawInput":{"path":"MEMORY.md"}}'
      ask ask2 t2 '{"path":"MEMORY.md"}' edit
      upd '{"sessionUpdate":"tool_call_update","toolCallId":"t2","status":"failed"}'
      upd '{"sessionUpdate":"tool_call","toolCallId":"t3","name":"bash","title":"rm","kind":"execute","status":"pending","rawInput":{"command":"rm -rf /","name":"svc"}}'
      ask ask3 t3 '{"command":"rm -rf /","name":"svc"}' execute
      upd '{"sessionUpdate":"tool_call_update","toolCallId":"t3","status":"failed"}'
      form
      upd '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"NO_REPLY"}}'
`

// A look on omp through the real spawn: the launch is the read-only one, always a new session, with
// the allow-listed environment; every call is answered by orcad from its own input.
func TestAnOmpLookIsLaunchedReadOnlyAndAnswersFromTheCallsInput(t *testing.T) {
	o := startOmpLook(t, askedScenario)
	state, info := o.look(t)
	if e, _ := state["error"].(string); e != "" || info["on"] != true {
		t.Fatalf("the look ended badly: %v %v", state, info)
	}
	args := o.read("args")
	for _, want := range []string{"acp --no-tools --tools bash ", "--approval-mode always-ask", "--config ", "omp-config.yml", "--session-dir ", "omp-session", "--no-context-files"} {
		if !strings.Contains(args, want) {
			t.Errorf("omp was started without %q: %s", want, args)
		}
	}
	for _, bad := range []string{"read", "grep", "glob", "edit", "yolo", "auto-approve", "--resume", "--session ", "--continue"} {
		if strings.Contains(args, bad) {
			t.Errorf("omp was started with %q: %s", bad, args)
		}
	}
	if m := o.read("methods"); strings.Contains(m, "load") || strings.Count(m, "new") != 1 {
		t.Errorf("a look reopened a session: %q", m)
	}
	env := o.read("env")
	if strings.Contains(env, "INHERITED_SECRET") {
		t.Errorf("orcad's environment reached a look:\n%s", env)
	}
	if !strings.Contains(env, "look-bin") || !strings.Contains(env, "look-home") {
		t.Errorf("the look's PATH and HOME are not orcad's:\n%s", env)
	}
	for _, line := range strings.Split(env, "\n") {
		if strings.HasPrefix(line, "export PATH=") && strings.Contains(line, ":") {
			t.Errorf("a PATH of more than orcad's folder: %s", line)
		}
	}
	if cwd := strings.TrimSpace(o.read("cwd")); !strings.Contains(cwd, "/bots/") {
		t.Errorf("a look runs in %q, not in the bot's home", cwd)
	}
	resp := o.read("resp")
	for _, want := range []string{
		`t1 {"jsonrpc":"2.0","id":"ask1","result":{"outcome":{"outcome":"selected","optionId":"allow_once"}}}`,
		`"id":"ask2","result":{"outcome":{"outcome":"selected","optionId":"reject_once"}}`, `"id":"ask3","result":{"outcome":{"outcome":"selected","optionId":"reject_once"}}`,
	} {
		if !strings.Contains(resp, want) {
			t.Errorf("answers missing %s:\n%s", want, resp)
		}
	}
	if !strings.Contains(resp, `form {"jsonrpc":"2.0","id":"form1","result":{"action":"cancel"}}`) {
		t.Errorf("a form was not cancelled at once:\n%s", resp)
	}
	if strings.Contains(resp, "always") {
		t.Errorf("an always answer:\n%s", resp)
	}
	// The next look is a session of its own: nothing is reopened.
	o.look(t)
	if m := o.read("methods"); strings.Contains(m, "load") || strings.Count(m, "new") != 2 {
		t.Errorf("the second look reopened a session: %q", m)
	}
	// The agent does not outlive its look.
	pid := strings.TrimSpace(o.read("pid"))
	waitFor2(t, "the agent to end", func() bool { return !processAlive(pid) })
}

const unaskedScenario = `
      upd '{"sessionUpdate":"tool_call","toolCallId":"t1","name":"bash","title":"gh","kind":"execute","status":"pending","rawInput":{"command":"gh pr view 12"}}'
      upd '{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"completed","rawOutput":"ran with no one asked"}'
      sleep 30
`

// A tool that ran without orcad's allow ends the look at once: the agent is killed, the error is
// recorded, Look around is off for the bot, and it does not run again.
func TestAToolThatRunsUnaskedKillsTheLookAndTurnsItOff(t *testing.T) {
	o := startOmpLook(t, unaskedScenario)
	state, info := o.look(t)
	if info["on"] != false || !strings.Contains(strings.ToLower(info["error"].(string)), "ran without") {
		t.Fatalf("the look was not ended: %v %v", state, info)
	}
	pid := strings.TrimSpace(o.read("pid"))
	waitFor2(t, "the agent to be killed", func() bool { return !processAlive(pid) })
	var again map[string]any
	o.r.call(t, "bots.lookAround.lookNow", map[string]any{"botId": o.id}, &again)
	if again["started"] != false || again["refused"] != "off" {
		t.Fatalf("a look ran again: %+v", again)
	}
	// The owner turning it on again is the only way back.
	o.r.call(t, "bots.lookAround.set", map[string]any{"botId": o.id, "on": true}, nil)
	_, info2 := o.look(t)
	if info2["on"] != false {
		t.Fatalf("after turning it on, unasked tool did not end the look again: %+v", info2)
	}
	pid2 := strings.TrimSpace(o.read("pid"))
	waitFor2(t, "the second agent to be killed", func() bool { return !processAlive(pid2) })
}

func waitFor2(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// processAlive says whether the process a test script wrote its pid for still runs.
func processAlive(pid string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(pid))
	if err != nil || n <= 0 {
		return false
	}
	_, alive := orcad.ProcessStartTimeMS(n)
	return alive
}
