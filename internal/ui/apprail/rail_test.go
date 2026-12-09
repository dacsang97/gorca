package apprail

import (
	"runtime"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestAppRailNavigationPreservesSidebarCollapsedAndTogglesOnReclick(t *testing.T) {
	section := SectionWorkspaces
	collapsed := false

	// 1. Re-clicking Workspaces while already on Workspaces toggles SidebarCollapsed (`false -> true`)
	section, collapsed = HandleWorkspacesClick(section, collapsed)
	if section != SectionWorkspaces || !collapsed {
		t.Fatalf("expected Workspaces re-click to collapse sidebar, got section=%s collapsed=%v", section, collapsed)
	}

	// 2. Switching to Automations preserves `SidebarCollapsed == true`
	section, collapsed = HandleAutomationsClick(collapsed)
	if section != SectionAutomations || !collapsed {
		t.Fatalf("expected Automations click to preserve collapsed=true, got section=%s collapsed=%v", section, collapsed)
	}

	// 3. Returning to Workspaces from Automations preserves `SidebarCollapsed == true`
	section, collapsed = HandleWorkspacesClick(section, collapsed)
	if section != SectionWorkspaces || !collapsed {
		t.Fatalf("expected return to Workspaces to preserve collapsed=true, got section=%s collapsed=%v", section, collapsed)
	}

	// 4. Re-clicking Workspaces again expands sidebar (`true -> false`)
	section, collapsed = HandleWorkspacesClick(section, collapsed)
	if section != SectionWorkspaces || collapsed {
		t.Fatalf("expected second Workspaces click to expand sidebar, got section=%s collapsed=%v", section, collapsed)
	}
}

func TestAppRailRenderAndDarwinTrafficLightClearance(t *testing.T) {
	active := SectionWorkspaces
	collapsed := false
	pairedOpened := false
	settingsOpened := false

	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, Props{
			ActiveSection:        active,
			SidebarCollapsed:     collapsed,
			AutomationsAttention: true,
			Palette:              theme.Dark,
			OnSelectWorkspaces: func() {
				active, collapsed = HandleWorkspacesClick(active, collapsed)
			},
			OnSelectAutomations: func() {
				active, collapsed = HandleAutomationsClick(collapsed)
			},
			OnOpenPairing:  func() { pairedOpened = true },
			OnOpenSettings: func() { settingsOpened = true },
		})
	}, 40, 640)
	tester.Frame()

	wsRect, ok := tester.Find("Workspaces")
	if !ok {
		t.Fatal("expected Workspaces button in app rail")
	}
	if runtime.GOOS == "darwin" && wsRect.Y < theme.HeaderH {
		t.Fatalf("expected Workspaces button to clear darwin traffic lights (y >= %v), got y=%v", theme.HeaderH, wsRect.Y)
	}

	if err := tester.Click("Automations"); err != nil {
		t.Fatalf("Click(Automations): %v", err)
	}
	tester.Frame()
	if active != SectionAutomations || collapsed {
		t.Fatalf("unexpected state after clicking Automations: active=%s collapsed=%v", active, collapsed)
	}

	if err := tester.Click("Pair Mobile"); err != nil {
		t.Fatalf("Click(Pair Mobile): %v", err)
	}
	if err := tester.Click("Settings"); err != nil {
		t.Fatalf("Click(Settings): %v", err)
	}
	if !pairedOpened || !settingsOpened {
		t.Fatalf("expected bottom rail icons to fire callbacks: pair=%v settings=%v", pairedOpened, settingsOpened)
	}
}
