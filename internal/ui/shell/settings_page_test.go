package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui"
)

func TestSettingsNavigationPreservesWorkspace(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	defer app.StopSettingsWatch()
	app.Layout.SidebarCollapsed = true
	pane := app.Layout.AllPanes()[0]
	pane.Tabs = []splittree.Tab{{ID: "term", Kind: splittree.TabTerminal, TerminalHandle: "live", Title: "Shell"}}
	pane.ActiveTab = 0
	var visible map[string]bool
	app.SetTerminalAdapter(TerminalAdapter{SetVisibleHandles: func(handles map[string]bool) { visible = handles }})
	tt := newAppTester(app, app.View, MinWorkspaceWidth, 620)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyComma)
	tt.Frame()
	if !tt.HasText("Back to app") || !tt.HasText("Color mode") || visible != nil {
		t.Fatalf("settings should replace the workbench in place: %v", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyD)
	if err := tt.Click("Search Settings"); err != nil {
		t.Fatal(err)
	}
	tt.Type("not a setting")
	if !tt.HasText("No matching settings") {
		t.Fatal("search query was not applied")
	}
	tt.Key(0, ui.KeyEscape)
	if !tt.HasText("Back to app") || tt.HasText("No matching settings") {
		t.Fatal("Escape must clear search before leaving Settings")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if app.currentSection() != apprail.SectionWorkspaces || app.settingsWatchCancel != nil || !visible["live"] {
		t.Fatal("Escape must resume the workspace and stop Settings polling")
	}
	app.dispatchCommand("settings.open", app.Store.Snapshot())
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if !visible["live"] || !app.Layout.SidebarCollapsed || len(app.Layout.AllPanes()) != 1 || len(pane.Tabs) != 1 || pane.Tabs[0].ID != "term" {
		t.Fatal("Settings shortcuts changed the hidden workspace")
	}
}

func TestSettingsReturnAndDeepLinks(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	defer app.stopRemoteAutomationsPoller()
	defer app.StopSettingsWatch()
	tt := newAppTester(app, app.View, 1000, 720)
	for _, label := range []string{"Automations", "Open Settings", "Back to app"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if app.currentSection() != apprail.SectionAutomations {
		t.Fatal("Back to app lost the previous section")
	}
	app.openMachinesSettings(true)
	tt.Frame()
	if app.settings.ActiveTab != settings.TabHosts || !tt.HasText("Back to app") {
		t.Fatal("machine deep link did not open Settings")
	}
	app.openUpdatesSettings()
	tt.Frame()
	if app.settings.ActiveTab != settings.TabUpdates {
		t.Fatal("update deep link did not select Updates")
	}
	app.settings.ShowAppRail = false
	tt.Frame()
	if err := tt.Click("Back to app"); err != nil {
		t.Fatal(err)
	}
	if app.currentSection() != apprail.SectionWorkspaces {
		t.Fatal("hiding the rail in Settings must leave a reachable workspace")
	}
	tt.Key(ui.Cmd, ui.KeyComma)
	tt.Frame()
	if !tt.HasText("Back to app") {
		t.Fatal("hidden rail prevented Settings navigation")
	}
	if err := tt.Click("Close settings"); err != nil || app.currentSection() != apprail.SectionWorkspaces {
		t.Fatalf("close with hidden rail: %v", err)
	}
}
