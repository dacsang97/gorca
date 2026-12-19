package bots

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestAutomationWhenReadsSchedulesAndEventRules(t *testing.T) {
	rec := map[string]any{
		"id": "a1", "name": "Review", "enabled": true, "rrule": "FREQ=DAILY;BYHOUR=0;BYMINUTE=0", "dtstart": float64(eventOnlyDTStart),
		"on": []any{map[string]any{"source": "github", "event": "pr_opened", "in": "acme/web"}, map[string]any{"source": "discord", "event": "mentioned"}},
	}
	a := ParseAutomationRecord(rec)
	want := []string{"When a pull request is opened in acme/web", "When mentioned in Discord"}
	if got := WhenLines(a); !reflect.DeepEqual(got, want) {
		t.Fatalf("event-only automation lines = %v, want %v", got, want)
	}
	sched := Automation{RRule: "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=9;BYMINUTE=0", DTStart: 1}
	if got := WhenLines(sched); len(got) != 1 || got[0] != "Weekdays at 9:00" {
		t.Fatalf("weekday schedule = %v", got)
	}
	if got := DescribeRRule("FREQ=WEEKLY;BYDAY=FR;BYHOUR=16;BYMINUTE=30"); got != "Every Fri at 16:30" {
		t.Fatalf("weekly = %q", got)
	}
	if got := DescribeRRule("*/15 * * * *"); got != "*/15 * * * *" {
		t.Fatalf("an unknown rule must stay visible, got %q", got)
	}
	once := Automation{OnceBy: time.Date(2027, 1, 2, 15, 4, 0, 0, time.Local).UnixMilli()}
	if got := WhenLines(once); len(got) != 1 || !strings.HasPrefix(got[0], "Once, by Jan 2 15:04") {
		t.Fatalf("one-time = %v", got)
	}
}

func TestWontFireNamesTheMissingConnectorOnlyOnceTheListIsLoaded(t *testing.T) {
	a := Automation{Enabled: true, Triggers: []AutomationTrigger{{Source: "github", Event: "pr_opened"}}}
	d := &Detail{Loaded: map[string]bool{}}
	if got := WontFireReason(d, a); got != "" {
		t.Fatalf("an unloaded connector list must not claim a missing connector: %q", got)
	}
	d.MarkTabLoaded(TabConnectors)
	if got := WontFireReason(d, a); got != "Won’t run: needs the GitHub connector" {
		t.Fatalf("missing connector = %q", got)
	}
	d.Connectors = []ConnectorEntry{{Kind: "github", On: true}}
	if got := WontFireReason(d, a); got != "" {
		t.Fatalf("connected connector = %q", got)
	}
	a.Triggers = []AutomationTrigger{{Source: "webhook", Event: "call"}}
	if got := WontFireReason(d, a); got == "" {
		t.Fatal("a webhook rule with no hook should say it won't run")
	}
	d.Hooks = []Hook{{HookID: "h1", State: "active"}}
	if got := WontFireReason(d, a); got != "" {
		t.Fatalf("webhook with a hook = %q", got)
	}
	a.Enabled = false
	a.Triggers = []AutomationTrigger{{Source: "discord", Event: "mentioned"}}
	if WontFireReason(d, a) != "" {
		t.Fatal("a paused automation is not 'won't run'")
	}
}

func TestAutomationDeleteNeedsAConfirmClick(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b1", Name: "Alpha", Agent: "claude"}})
	s.Details["b1"] = &Detail{Loaded: map[string]bool{}, Automations: []Automation{{ID: "a1", Name: "Digest", Enabled: true, BotID: "b1", IsBot: true}}}
	s.SelectedID, s.Tab = "b1", TabAutomations
	var deleted []string
	cb := Callbacks{Palette: theme.Dark, OnAutomationDelete: func(_ Bot, a Automation) { deleted = append(deleted, a.ID) }}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 800)
	tester.Frame()
	if err := tester.Click("Delete Digest"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(deleted) != 0 {
		t.Fatal("the first click deleted without a confirm")
	}
	if err := tester.Click("Confirm delete Digest"); err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 1 || deleted[0] != "a1" {
		t.Fatalf("deleted = %v", deleted)
	}
}
