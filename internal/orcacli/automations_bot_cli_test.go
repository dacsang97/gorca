package orcacli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// prepareAutomation maps argv like the CLI does and returns the RPC params, or the CLI's error.
func prepareAutomation(t *testing.T, tr *cliTransport, argv ...string) (map[string]any, *CLIError) {
	t.Helper()
	specs := effectiveCommandSpecs()
	p := NormalizeCommandPositionals(specs, ParseArgs(argv, specs))
	if vErr := ValidateCommandAndFlags(specs, p); vErr != nil {
		return nil, vErr
	}
	key := strings.Join(p.CommandPath, " ")
	_, rp, _, err := mapCLICommandToRPC(key, p, ".", strings.NewReader(""))
	if err != nil {
		return nil, err
	}
	pm := rp.(map[string]any)
	if tr == nil {
		tr = &cliTransport{}
	}
	if pErr := prepareRuntimeParams(context.Background(), tr, key, pm, "."); pErr != nil {
		return nil, pErr
	}
	return pm, nil
}

func TestBotAutomationFlagsBecomeOrcasTarget(t *testing.T) {
	by := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	pm, err := prepareAutomation(t, nil, "automations", "create", "--bot", "Alpha", "--name", "Call", "--prompt", "Call Nora", "--once", "--by", by, "--item", "4")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(pm)
	bot := pm["bot"].(map[string]any)
	once := pm["once"].(map[string]any)
	if bot["botId"] != "Alpha" || bot["runsIn"] != "chat" || bot["resultsTo"] != "chat" || pm["runsInDefault"] != true || once["by"] == nil || pm["item"] != "4" {
		t.Fatalf("a reminder: %s", b)
	}
	if _, ok := pm["rrule"]; ok {
		t.Fatalf("a wait has no schedule: %s", b)
	}
	if _, ok := pm["agentId"]; ok {
		t.Fatalf("a bot's automation runs on the bot's agent: %s", b)
	}

	pm, err = prepareAutomation(t, nil, "automations", "create", "--bot", "Alpha", "--name", "Daily", "--prompt", "x", "--trigger", "daily", "--runs-in", "chat:sess_1", "--results-to", "none")
	if err != nil {
		t.Fatal(err)
	}
	bot = pm["bot"].(map[string]any)
	chat, _ := bot["chat"].(map[string]any)
	if bot["runsIn"] != "chat" || chat["sessionId"] != "sess_1" || bot["resultsTo"] != "none" || pm["rrule"] == nil || pm["runsInDefault"] != nil {
		t.Fatalf("a named chat: %+v", pm)
	}

	for _, bad := range [][]string{
		{"--bot", "A", "--name", "x", "--prompt", "x", "--trigger", "daily", "--repo", "r"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--trigger", "daily", "--provider", "claude"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--trigger", "daily", "--agent", "codex"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--trigger", "daily", "--results-to", "thread"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--trigger", "daily", "--results-to", "channel:C1"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--trigger", "daily", "--runs-in", "somewhere"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--once", "--by", by, "--trigger", "daily"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--by", by},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--once", "--by", "tomorrow"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--once", "--by", "2001-01-01T00:00:00Z"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--on", "github.pr_merged"},
		{"--name", "x", "--prompt", "x", "--provider", "claude", "--trigger", "daily", "--once"},
	} {
		if _, err := prepareAutomation(t, nil, append([]string{"automations", "create"}, bad...)...); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestBotAutomationEditSendsTheWholeTarget(t *testing.T) {
	var asked []string
	tr := &cliTransport{callFn: func(_ context.Context, method string, params any) (json.RawMessage, string, *CLIError) {
		asked = append(asked, method)
		return json.RawMessage(`{"automation":{"id":"a1","bot":{"botId":"b1","runsIn":"new","resultsTo":"chat"}}}`), "", nil
	}}
	pm, err := prepareAutomation(t, tr, "automations", "edit", "a1", "--results-to", "none")
	if err != nil {
		t.Fatal(err)
	}
	updates := pm["updates"].(map[string]any)
	bot := updates["bot"].(map[string]any)
	if pm["id"] != "a1" || bot["botId"] != "b1" || bot["runsIn"] != "new" || bot["resultsTo"] != "none" || len(asked) != 1 || asked[0] != "automation.show" {
		t.Fatalf("edit: %+v (asked %v)", pm, asked)
	}
	if _, err := prepareAutomation(t, tr, "automations", "edit", "a1", "--name", "y"); err != nil {
		t.Fatalf("a plain edit: %v", err)
	}
}

func TestAutomationTriggerOptionsSaysWhatStartsARun(t *testing.T) {
	specs := effectiveCommandSpecs()
	var out bytes.Buffer
	p := NormalizeCommandPositionals(specs, ParseArgs([]string{"automations", "trigger-options", "--bot", "Alpha"}, specs))
	code, err, handled := runLocalSkillsCommand("automations trigger-options", p, false, &out)
	if !handled || err != nil || code != 0 {
		t.Fatalf("handled=%v err=%v code=%d", handled, err, code)
	}
	for _, want := range []string{"--trigger", "--once --by", "Events (--on): none yet", "--runs-in", "--results-to"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("trigger-options lacks %q:\n%s", want, out.String())
		}
	}
}

func TestAutomationCreateAndUpdateCarryTheCallersChat(t *testing.T) {
	for _, m := range []string{"automation.create", "automation.update", "automation.delete", "automation.runNow", "automation.cancelRun"} {
		p := map[string]any{"callerToolToken": "forged", "callerInAgentSession": false, "callerSessionId": "sess_x"}
		attachCallerIdentity(m, p, "tt_real", true)
		if p["callerToolToken"] != "tt_real" || p["callerInAgentSession"] != true || p["callerSessionId"] != "sess_x" {
			t.Fatalf("%s: %+v", m, p)
		}
		p = map[string]any{"callerToolToken": "forged", "callerInAgentSession": true}
		attachCallerIdentity(m, p, "", false)
		if _, ok := p["callerToolToken"]; ok || p["callerInAgentSession"] != nil {
			t.Fatalf("%s from the owner's shell keeps a named token: %+v", m, p)
		}
	}
	p := map[string]any{"callerToolToken": "forged"}
	attachCallerIdentity("automation.list", p, "tt_real", true)
	if p["callerToolToken"] != "forged" {
		t.Fatalf("other methods are left alone: %+v", p)
	}
}

func TestAutomationCallsCarryTheCallersTerminal(t *testing.T) {
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_w1")
	t.Setenv("ORCA_TERMINAL_TOKEN", "tok_w1")
	for _, argv := range [][]string{
		{"automations", "remove", "a1"},
		{"automations", "run", "a1"},
		{"automations", "cancel-run", "a1", "--run", "r1"},
		{"automations", "edit", "a1", "--name", "y"},
	} {
		pm, err := prepareAutomation(t, nil, argv...)
		if err != nil {
			t.Fatalf("%v: %v", argv, err)
		}
		if pm["callerTerminal"] != "term_w1" || pm["callerTerminalToken"] != "tok_w1" {
			t.Fatalf("%v: %+v", argv, pm)
		}
	}
	pm, err := prepareAutomation(t, nil, "automations", "list")
	if err != nil || pm["callerTerminal"] != nil {
		t.Fatalf("a read: %+v %v", pm, err)
	}
}
