package bots

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestTabConstantsMatchTabNames(t *testing.T) {
	got := []int{TabChat, TabChats, TabItems, TabAutomations, TabConnectors, TabApprovals, TabSettings}
	for i, v := range got {
		if v != i {
			t.Fatalf("tab constant %d = %d", i, v)
		}
	}
	want := []string{"Chat", "Chats", "Items", "Automations", "Connectors", "Approvals", "Settings"}
	if !reflect.DeepEqual(TabNames, want) {
		t.Fatalf("TabNames = %v, want %v", TabNames, want)
	}
	if len(TabNames) != len(got) {
		t.Fatalf("TabNames has %d names for %d tabs", len(TabNames), len(got))
	}
}

func TestAgentChoicesFromParsesBackendChoices(t *testing.T) {
	raw := map[string]any{
		"agents":       []any{"claude", "codex", "omp"},
		"defaultAgent": "claude",
		"permissionModes": map[string]any{
			"claude": []any{"default", "acceptEdits", "plan", "fullAccess"},
			"codex":  []any{"default", "acceptEdits", "plan"},
			"omp":    []any{"default", "acceptEdits", "plan"},
		},
	}
	c := AgentChoicesFrom(raw)
	if c == nil {
		t.Fatal("nil choices")
	}
	if !reflect.DeepEqual(c.Agents, []string{"claude", "codex", "omp"}) || c.DefaultAgent != "claude" {
		t.Fatalf("choices: %+v", c)
	}
	if !reflect.DeepEqual(c.PermissionModes["claude"], []string{"default", "acceptEdits", "plan", "fullAccess"}) {
		t.Fatalf("claude modes: %v", c.PermissionModes["claude"])
	}
	if !reflect.DeepEqual(c.PermissionModes["omp"], []string{"default", "acceptEdits", "plan"}) {
		t.Fatalf("omp modes: %v", c.PermissionModes["omp"])
	}

	// Missing default and per-agent modes fall back safely.
	partial := AgentChoicesFrom(map[string]any{"agents": []any{"omp"}})
	if partial == nil || partial.DefaultAgent != "omp" {
		t.Fatalf("partial default: %+v", partial)
	}
	if !reflect.DeepEqual(partial.PermissionModes["omp"], []string{"default"}) {
		t.Fatalf("partial modes: %v", partial.PermissionModes["omp"])
	}
	if AgentChoicesFrom(map[string]any{"agents": []any{}}) != nil {
		t.Fatal("empty agents should be nil choices")
	}
	if AgentChoicesFrom(nil) != nil {
		t.Fatal("nil payload should be nil choices")
	}
}

func TestAgentOptionsAndPermissionModesFallBackToStoredValues(t *testing.T) {
	s := NewState()
	b := Bot{ID: "b1", Agent: "omp", PermissionMode: "custom"}
	if got := s.AgentOptions(b); !reflect.DeepEqual(got, []string{"omp"}) {
		t.Fatalf("fallback agents: %v", got)
	}
	if got := s.PermissionModesFor("omp"); got != nil {
		t.Fatalf("fallback modes: %v", got)
	}
	s.AgentChoices = &AgentChoices{
		Agents:          []string{"claude", "omp"},
		DefaultAgent:    "claude",
		PermissionModes: map[string][]string{"omp": {"default", "plan"}},
	}
	if got := s.AgentOptions(b); !reflect.DeepEqual(got, []string{"claude", "omp"}) {
		t.Fatalf("agents: %v", got)
	}
	if got := s.PermissionModesFor("omp"); !reflect.DeepEqual(got, []string{"default", "plan"}) {
		t.Fatalf("modes: %v", got)
	}
	// Mutating the returned slices does not change state.
	got := s.AgentOptions(b)
	got[0] = "mutated"
	if s.AgentChoices.Agents[0] != "claude" {
		t.Fatal("AgentOptions leaked the internal slice")
	}
	modes := s.PermissionModesFor("omp")
	modes[0] = "mutated"
	if s.AgentChoices.PermissionModes["omp"][0] != "default" {
		t.Fatal("PermissionModesFor leaked the internal slice")
	}
}

func TestDetailLoadedSurvivesReloadsAndRefreshCarriesChoices(t *testing.T) {
	s := NewState()
	b := Bot{ID: "b1", Name: "Alpha"}
	choices := &AgentChoices{Agents: []string{"claude"}, DefaultAgent: "claude", PermissionModes: map[string][]string{"claude": {"default"}}}
	if !s.Apply(Refresh{Seq: 1, Bots: []Bot{b}, AgentChoices: choices, Details: map[string]*Detail{"b1": {Loaded: map[string]bool{"Chats": true}}}}) {
		t.Fatal("reload not applied")
	}
	if !s.Detail("b1").TabLoaded(TabChats) || s.Detail("b1").TabLoaded(TabItems) {
		t.Fatalf("loaded: %v", s.Detail("b1").Loaded)
	}
	if s.AgentChoices == nil || s.AgentChoices.Agents[0] != "claude" {
		t.Fatalf("choices not applied: %+v", s.AgentChoices)
	}
	// A later list-only reload keeps Loaded and the choices when choices were not read.
	if !s.Apply(Refresh{Seq: 2, Bots: []Bot{b}}) {
		t.Fatal("second reload not applied")
	}
	if !s.Detail("b1").TabLoaded(TabChats) || s.AgentChoices == nil {
		t.Fatalf("reload lost state: loaded=%v choices=%+v", s.Detail("b1").Loaded, s.AgentChoices)
	}
	d := s.Detail("b1")
	d.MarkTabLoaded(TabConnectors)
	if !d.TabLoaded(TabConnectors) {
		t.Fatal("MarkTabLoaded did not record")
	}
}

// Rendering Settings with stored omp and an unoffered mode never calls the write callbacks; the
// callbacks only fire after a click.
func TestSettingsRenderIsReadOnlyUntilAClick(t *testing.T) {
	s := NewState()
	s.AgentChoices = &AgentChoices{
		Agents:       []string{"claude", "codex", "omp"},
		DefaultAgent: "claude",
		PermissionModes: map[string][]string{
			"claude": {"default", "acceptEdits", "plan", "fullAccess"},
			"codex":  {"default", "acceptEdits", "plan"},
			"omp":    {"default", "acceptEdits", "plan"},
		},
	}
	b := BotFromRecord(map[string]any{"id": "b1", "name": "Ops", "agent": "omp", "permissionMode": "unknownMode"})
	s.SetBots([]Bot{b})
	s.SelectedID = b.ID
	s.Tab = TabSettings
	var agents, modes []string
	cb := Callbacks{
		Palette:       theme.Dark,
		OnSetAgent:    func(_ Bot, agent string) { agents = append(agents, agent) },
		OnSetPermMode: func(_ Bot, mode string) { modes = append(modes, mode) },
	}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 800)
	tester.Frame()
	tester.Frame()
	if len(agents) != 0 || len(modes) != 0 {
		t.Fatalf("render called writes: agents=%v modes=%v", agents, modes)
	}
	texts := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(texts, "omp") || !strings.Contains(texts, "unknownMode (not offered)") {
		t.Fatalf("stored values not shown:\n%s", texts)
	}
	if strings.Contains(texts, "fullAccess") {
		t.Fatalf("omp was offered fullAccess:\n%s", texts)
	}
	if s.Bots[0].Agent != "omp" || s.Bots[0].PermissionMode != "unknownMode" {
		t.Fatalf("render mutated the bot: %+v", s.Bots[0])
	}
}
