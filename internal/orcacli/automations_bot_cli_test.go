package orcacli

import (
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
		{"--bot", "A", "--name", "x", "--prompt", "x", "--trigger", "daily", "--agent", "codex", "--runs-in", "chat"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--trigger", "daily", "--results-to", "thread"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--trigger", "daily", "--results-to", "channel:C1"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--trigger", "daily", "--runs-in", "somewhere"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--once", "--by", by, "--trigger", "daily"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--by", by},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--once", "--by", "tomorrow"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--once", "--by", "2001-01-01T00:00:00Z"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--on", "webhook.call", "--results-to", "thread"},
		{"--bot", "A", "--name", "x", "--prompt", "x", "--on", "discord.dm", "--results-to", "thread", "--runs-in", "chat"},
		{"--name", "x", "--prompt", "x", "--provider", "claude", "--on", "github.pr_merged in=o/r"},
		{"--name", "x", "--prompt", "x", "--provider", "claude", "--trigger", "daily", "--once"},
	} {
		if _, err := prepareAutomation(t, nil, append([]string{"automations", "create"}, bad...)...); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestBotAutomationDeadlineTimezone(t *testing.T) {
	for _, tc := range []struct {
		name, by, zone string
		want           time.Time
	}{
		{"named zone", "2099-07-15T09:30", "America/New_York", time.Date(2099, 7, 15, 13, 30, 0, 0, time.UTC)},
		{"absolute offset wins", "2099-07-15T09:30:00+02:00", "America/New_York", time.Date(2099, 7, 15, 7, 30, 0, 0, time.UTC)},
		{"local date", "2099-07-15", "", time.Date(2099, 7, 15, 0, 0, 0, 0, time.Local)},
		{"invalid date", "2099-02-30", "America/New_York", time.Time{}},
		{"invalid zone", "2099-07-15", "Not/AZone", time.Time{}},
		{"past date", "2001-01-01", "America/New_York", time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"automations", "create", "--bot", "Alpha", "--name", "Call", "--prompt", "Call Nora", "--once", "--by", tc.by}
			if tc.zone != "" {
				args = append(args, "--timezone", tc.zone)
			}
			pm, err := prepareAutomation(t, nil, args...)
			if tc.want.IsZero() {
				if err == nil {
					t.Fatalf("accepted invalid deadline %q", tc.by)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := pm["once"].(map[string]any)["by"]; got != tc.want.UnixMilli() {
				t.Fatalf("deadline = %v, want %d (%v)", got, tc.want.UnixMilli(), tc.want)
			}
		})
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

func TestBotAutomationEditCombinesAndClearsTriggers(t *testing.T) {
	created, createErr := prepareAutomation(t, nil, "automations", "create", "--bot", "Alpha", "--name", "Review", "--prompt", "Summarize", "--on", "github.pr_merged in=o/r", "--trigger", "daily", "--results-to", "thread")
	if createErr != nil || created["rrule"] == nil || created["on"] == nil || created["bot"].(map[string]any)["resultsTo"] != "thread" || created["bot"].(map[string]any)["runsIn"] != "new" || created["runsInDefault"] != nil {
		t.Fatalf("mixed creation: %+v %v", created, createErr)
	}
	edit := func(args ...string) map[string]any {
		t.Helper()
		pm, err := prepareAutomation(t, nil, append([]string{"automations", "edit", "a1"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return pm["updates"].(map[string]any)
	}
	const event = "github.comment subject=o/r#5"
	u := edit("--trigger", "daily", "--time", "00:00", "--on", event)
	on, _ := u["on"].([]string)
	if len(on) != 1 || on[0] != event || u["rrule"] != "FREQ=DAILY;BYHOUR=0;BYMINUTE=0" || u["dtstart"].(int64) >= 253370764800000 {
		t.Fatalf("mixed midnight schedule: %+v", u)
	}
	u = edit("--trigger", "none")
	if u["rrule"] != "FREQ=DAILY;BYHOUR=0;BYMINUTE=0" || u["dtstart"] != int64(253370764800000) || u["on"] != nil {
		t.Fatalf("removing only the schedule: %+v", u)
	}
	u = edit("--on", "none")
	if on, ok := u["on"].([]string); !ok || on == nil || len(on) != 0 || u["rrule"] != nil {
		t.Fatalf("removing only events: %+v", u)
	}
	for _, flags := range [][]string{{"--on", "none", "--on", event}, {"--trigger", "none", "--time", "09:00"}} {
		if _, err := prepareAutomation(t, nil, append([]string{"automations", "edit", "a1"}, flags...)...); err == nil {
			t.Errorf("accepted contradictory edit %v", flags)
		}
	}
}

func TestBotAutomationOnRulesAndWatchPR(t *testing.T) {
	pm, err := prepareAutomation(t, nil, "automations", "create", "--bot", "Alpha", "--name", "CI", "--prompt", "x",
		"--on", "github.ci_failed subject=o/r#5", "--on", `github.comment subject=o/r#5 contains="fix it"`)
	if err != nil {
		t.Fatal(err)
	}
	on, _ := pm["on"].([]string)
	if len(on) != 2 || on[1] != `github.comment subject=o/r#5 contains="fix it"` || pm["rrule"] != nil {
		t.Fatalf("--on: %+v", pm)
	}
	if bot := pm["bot"].(map[string]any); bot["runsIn"] != "new" {
		t.Fatalf("recurring events run in a new chat by default: %+v", bot)
	}
	by := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	pm, err = prepareAutomation(t, nil, "automations", "watch-pr", "o/r#5", "--bot", "Alpha", "--by", by, "--runs-in", "chat:sess_1")
	if err != nil {
		t.Fatal(err)
	}
	if pm["pr"] != "o/r#5" || pm["bot"] != "Alpha" || pm["by"] == nil || pm["runsIn"] != "chat" || pm["chat"] == nil {
		t.Fatalf("watch-pr: %+v", pm)
	}
	if _, supplied := pm["prompt"]; supplied {
		t.Fatalf("omitted --prompt was sent: %+v", pm)
	}
	pm, err = prepareAutomation(t, nil, "automations", "watch-pr", "o/r#5", "--bot", "Alpha", "--for", "1h30m", "--prompt", "Check CI")
	if err != nil || pm["forMs"] != int64(90*60*1000) || pm["prompt"] != "Check CI" {
		t.Fatalf("watch with deadline and custom prompt: %+v %v", pm, err)
	}
	pm, err = prepareAutomation(t, nil, "automations", "watch-pr", "o/r#5", "--bot", "Alpha", "--for", "8760h")
	if err != nil || pm["forMs"] != int64(8760*60*60*1000) {
		t.Fatalf("watch with one-year deadline: %+v %v", pm, err)
	}
	for _, prompt := range []string{"", " \t "} {
		_, err := prepareAutomation(t, nil, "automations", "watch-pr", "o/r#5", "--bot", "Alpha", "--prompt", prompt)
		if err == nil || err.Code != "invalid_argument" {
			t.Errorf("watch with blank prompt %q: %+v", prompt, err)
		}
	}
	for _, bad := range [][]string{
		{"o/r#5"},
		{"o/r#5", "--bot", "A", "--for", "soon"},
		{"o/r#5", "--bot", "A", "--for", "8760h1m"},
		{"o/r#5", "--bot", "A", "--for", "1h", "--by", by},
		{"o/r#5", "--bot", "A", "--agent", "codex"},
	} {
		if _, err := prepareAutomation(t, nil, append([]string{"automations", "watch-pr"}, bad...)...); err == nil {
			t.Errorf("accepted watch-pr %v", bad)
		}
	}
	specs := effectiveCommandSpecs()
	for argv, want := range map[string]string{
		"automations trigger-options --bot Alpha": "automation.triggerOptions",
		"automations watch-pr o/r#5 --bot Alpha":  "automation.watchPr",
		"bot connectors":                          "bots.connectors",
	} {
		p := NormalizeCommandPositionals(specs, ParseArgs(strings.Fields(argv), specs))
		if m, _, _, err := mapCLICommandToRPC(strings.Join(p.CommandPath, " "), p, ".", strings.NewReader("")); err != nil || m != want {
			t.Errorf("%s maps to %q (%v), want %q", argv, m, err, want)
		}
	}
}

func TestAutomationCreateAndUpdateCarryTheCallersChat(t *testing.T) {
	for _, m := range []string{"automation.create", "automation.update", "automation.delete", "automation.runNow", "automation.cancelRun", "automation.watchPr"} {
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

func TestWebhooksCommandsMapToOrcasMethods(t *testing.T) {
	specs := effectiveCommandSpecs()
	for _, c := range []struct {
		argv   string
		method string
		want   map[string]any
	}{
		{"webhooks list --bot Alpha", "webhooks.list", map[string]any{"bot": "Alpha"}},
		{"webhooks show --hook wh_AAAAAAAAAAAAAAAA", "webhooks.card", map[string]any{"hookId": "wh_AAAAAAAAAAAAAAAA"}},
		{"webhooks calls --hook wh_AAAAAAAAAAAAAAAA", "webhooks.calls", map[string]any{"hookId": "wh_AAAAAAAAAAAAAAAA"}},
		{"webhooks calls --hook wh_AAAAAAAAAAAAAAAA --call call_BBBBBBBBBBBBBBBBBBBB", "webhooks.call", map[string]any{"callId": "call_BBBBBBBBBBBBBBBBBBBB"}},
	} {
		p := NormalizeCommandPositionals(specs, ParseArgs(strings.Fields(c.argv), specs))
		m, params, _, err := mapCLICommandToRPC(strings.Join(p.CommandPath, " "), p, ".", strings.NewReader(""))
		if err != nil || m != c.method {
			t.Fatalf("%s: %q %v", c.argv, m, err)
		}
		pm := params.(map[string]any)
		for k, v := range c.want {
			if pm[k] != v {
				t.Errorf("%s: %s = %v", c.argv, k, pm[k])
			}
		}
	}
	if !botCallerMethod("webhooks.list") {
		t.Fatal("webhooks calls don't carry the chat's tool token")
	}
}
