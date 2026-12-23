package bots

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func projectsTester(t *testing.T, b Bot, cb Callbacks) (*State, *ui.Tester, func(string)) {
	t.Helper()
	s := NewState()
	s.SetBots([]Bot{b})
	s.Panel.openPreferences(b, "")
	cb.Palette = theme.Dark
	tt := mountBot(t, s, cb, b.ID, (*view).settings, 320, 1300)
	return s, tt, func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
}

func TestSettingsRowsCountWhatTheBotHas(t *testing.T) {
	b := BotFromRecord(map[string]any{"id": "b", "name": "Alpha", "agent": "claude", "folderWorkspaceId": "ws1", "projectId": "repo-1"})
	cb := Callbacks{
		LoadSkillScan: func(_ Bot, done func(SkillScan, error)) {
			done(SkillScan{
				Projects:  []SkillProjectView{{RepoID: "repo-2", Name: "Docs"}},
				Available: []SkillProjectView{{RepoID: "repo-1", Name: "Backend"}, {RepoID: "repo-2", Name: "Docs"}},
			}, nil)
		},
		LoadSkills: func(_ Bot, done func([]string, error)) { done([]string{"review", "deploy"}, nil) },
		LoadTopics: func(_ Bot, done func([]string, error)) { done([]string{"people.md"}, nil) },
		LoadConnectors: func(_ Bot, _ bool, done func(ConnectorStatus, error)) {
			done(ConnectorStatus{Connectors: []connectorSummary{{Kind: "webhooks"}, {Kind: "github"}}}, nil)
		},
	}
	_, tt, _ := projectsTester(t, b, cb)
	tt.Frame()
	for _, want := range []string{"Backend", "1 topic file", "2 own · 1 from projects", "2"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %v", want, tt.Texts())
		}
	}
	if tt.HasText("GitHub, Webhooks") {
		t.Fatal("the Connectors row still shows fixed text instead of a count")
	}
}

func TestSettingsRowsStayBlankUntilTheirDataArrives(t *testing.T) {
	b := Bot{ID: "b", Name: "Alpha", Agent: "claude", WorkspaceID: "folder:ws1", ProjectID: "repo-1"}
	var finishScan func(SkillScan, error)
	cb := Callbacks{
		LoadSkillScan:  func(_ Bot, done func(SkillScan, error)) { finishScan = done },
		LoadConnectors: func(_ Bot, _ bool, _ func(ConnectorStatus, error)) {},
	}
	_, tt, _ := projectsTester(t, b, cb)
	if tt.HasText("Unavailable") || tt.HasText("None") {
		t.Fatalf("a row claimed a value before its data was read: %v", tt.Texts())
	}
	finishScan(SkillScan{Available: []SkillProjectView{{RepoID: "other", Name: "Other"}}}, nil)
	tt.Frame()
	if !tt.HasText("Unavailable") {
		t.Fatalf("a project that is no longer registered must say so: %v", tt.Texts())
	}
}

func TestChangingTheBoundProjectAsksFirstWhenItClearsSecretGrants(t *testing.T) {
	scan := SkillScan{Available: []SkillProjectView{{RepoID: "r1", Name: "Backend"}, {RepoID: "r2", Name: "Docs"}}}
	var bound []string
	cb := Callbacks{
		LoadSkillScan: func(_ Bot, done func(SkillScan, error)) { done(scan, nil) },
		OnBindProject: func(_ Bot, id string) { bound = append(bound, id) },
	}
	b := Bot{ID: "b", Name: "Alpha", Agent: "claude", ProjectID: "r1", ProjectGrantCount: 2}
	_, tt, click := projectsTester(t, b, cb)
	click("Open Bound project")
	click("Use Docs")
	if len(bound) != 0 || !tt.HasText("Change project") {
		t.Fatalf("bound without asking: %v %v", bound, tt.Texts())
	}
	click("Cancel")
	if len(bound) != 0 {
		t.Fatal("cancel bound the project")
	}
	click("Use Docs")
	click("Change project")
	if !slices.Equal(bound, []string{"r2"}) {
		t.Fatalf("bound = %v", bound)
	}
}

func TestUnbindingAsksFirstWhenItClearsSecretGrants(t *testing.T) {
	scan := SkillScan{Available: []SkillProjectView{{RepoID: "r1", Name: "Backend"}}}
	var bound []string
	cb := Callbacks{
		LoadSkillScan: func(_ Bot, done func(SkillScan, error)) { done(scan, nil) },
		OnBindProject: func(_ Bot, id string) { bound = append(bound, id) },
	}
	b := Bot{ID: "b", Name: "Alpha", Agent: "claude", ProjectID: "r1", ProjectGrantCount: 2}
	_, tt, click := projectsTester(t, b, cb)
	click("Open Bound project")
	click("Use None")
	if len(bound) != 0 || !tt.HasText("Change project") {
		t.Fatalf("None did not ask: %v %v", bound, tt.Texts())
	}
	click("Cancel")
	if len(bound) != 0 || tt.HasText("Change project") {
		t.Fatalf("cancel: %v %v", bound, tt.Texts())
	}
	click("Use None")
	click("Change project")
	if !slices.Equal(bound, []string{""}) {
		t.Fatalf("bound = %q", bound)
	}
}

func TestBindingWithoutGrantsAndUnbindingNeedNoConfirmation(t *testing.T) {
	scan := SkillScan{Available: []SkillProjectView{{RepoID: "r1", Name: "Backend"}}}
	var bound []string
	cb := Callbacks{
		LoadSkillScan: func(_ Bot, done func(SkillScan, error)) { done(scan, nil) },
		OnBindProject: func(_ Bot, id string) { bound = append(bound, id) },
	}
	b := Bot{ID: "b", Name: "Alpha", Agent: "claude"}
	_, _, click := projectsTester(t, b, cb)
	click("Open Bound project")
	click("Use Backend")
	if !slices.Equal(bound, []string{"r1"}) {
		t.Fatalf("bound = %v", bound)
	}
}

func TestBotRecordCarriesItsBoundProject(t *testing.T) {
	b := BotFromRecord(map[string]any{"id": "b", "projectId": "r1", "projectSecretGrantCount": float64(3)})
	if b.ProjectID != "r1" || b.ProjectGrantCount != 3 {
		t.Fatalf("%+v", b)
	}
}
