package bots

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestConnectorsTabRendersCardsAndWritesOnlyOnClick(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b1", Name: "Scout", Agent: "claude", PermissionMode: "default"}})
	s.SelectedID, s.Tab = "b1", TabConnectors
	s.Details = map[string]*Detail{"b1": {
		Loaded: map[string]bool{},
		Connectors: []ConnectorEntry{
			{Kind: "discord", Title: "Discord", Instance: "123", Place: "Acme HQ", State: "on", On: true, HowToAsk: "Mention @Scout in a channel"},
			{Kind: "github", Title: "GitHub", Instance: "github", State: "off", On: false, HowToAsk: "Mention @orca-bots scout on an issue"},
			{Kind: "webhooks", Title: "Webhooks", State: "error", LastError: "socket refused", On: true, HowToAsk: "Mention @scout in a channel"},
		},
	}}
	var calls []string
	cb := Callbacks{
		Palette: theme.Dark,
		OnConnectorAddOpen: func(_ Bot, open bool) {
			calls = append(calls, "add:"+map[bool]string{true: "open", false: "close"}[open])
		},
		OnConnectorCall: func(_ Bot, method string, _ map[string]any) {
			calls = append(calls, method)
		},
		OnConnectorToggle: func(_ Bot, kind string, on bool) {
			calls = append(calls, "toggle:"+kind)
		},
		OnConnectorRemove: func(_ Bot, kind string) {
			calls = append(calls, "remove:"+kind)
		},
	}
	var open bool
	tester := ui.NewTester(func(c *ui.Context) {
		if s.AddConnectorOpen || open {
			// Render reflects the dialog state the shell holds.
		}
		Render(c, s, cb)
	}, 1280, 820)
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{"Connectors", "Add connector", "Discord", "Acme HQ", "How to ask: Mention @Scout in a channel", "GitHub", "Webhooks", "Diagnostics: socket refused", "Remove connector"} {
		if !strings.Contains(all, want) {
			t.Fatalf("connectors tab lacks %q:\n%s", want, all)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("render fired writes: %v", calls)
	}
	if err := tester.Click("Add connector"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(calls) != 1 || calls[0] != "add:open" {
		t.Fatalf("Add connector click: %v", calls)
	}
	if _, ok := tester.Find("Try it"); ok {
		t.Fatal("instructions are still presented as a live test")
	}
}

func connectorSetupTester(t *testing.T, kind string, cb Callbacks) (*State, *ui.Tester) {
	t.Helper()
	s := NewState()
	b := Bot{ID: "b1", HostID: "host1", Name: "Scout", Agent: "claude"}
	s.SetBots([]Bot{b})
	s.SelectedID, s.Tab = b.ID, TabConnectors
	s.ConnectorDrafts[ConnectorOpenKey(b, kind)] = "1"
	cb.Palette = theme.Dark
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 1000)
	tester.Frame()
	return s, tester
}

func clickConnectorControl(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.Click(label); err != nil {
		t.Fatalf("%s: %v\n%s", label, err, textsOf(tester))
	}
	tester.Frame()
}

func putConnectorReply(t *testing.T, result any, body any) {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, result); err != nil {
		t.Fatal(err)
	}
}

func TestParseConnectorEntriesBuildsHowToAsk(t *testing.T) {
	b := Bot{ID: "b1", Name: "Scout"}
	entries := ParseConnectorEntries(map[string]any{"connectors": []any{
		map[string]any{"kind": "github", "state": "on"},
		map[string]any{"kind": "discord", "state": "off", "on": false, "place": "Acme"},
	}}, b)
	if len(entries) != 2 {
		t.Fatalf("entries: %+v", entries)
	}
	if !strings.Contains(entries[0].HowToAsk, "@orca-bots scout") || entries[0].Title != "GitHub" {
		t.Fatalf("github entry: %+v", entries[0])
	}
	if entries[1].On || entries[1].Title != "Discord" {
		t.Fatalf("discord entry: %+v", entries[1])
	}
}

func TestEmptyConnectorsTabOffersAdd(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b1", Name: "Scout", Agent: "claude"}})
	s.SelectedID, s.Tab = "b1", TabConnectors
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, Callbacks{Palette: theme.Dark}) }, 1280, 820)
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(all, "No connectors yet") || !strings.Contains(all, "Add connector") {
		t.Fatalf("empty tab:\n%s", all)
	}
}
