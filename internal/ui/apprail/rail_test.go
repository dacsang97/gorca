package apprail

import (
	"runtime"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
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
	active := ui.NewSignal(SectionWorkspaces)
	collapsed := ui.NewSignal(false)
	pairedOpened := false
	settingsOpened := false

	tester := ui.NewTester(func() {
		Render(Props{
			ActiveSection:        active.Get,
			SidebarCollapsed:     collapsed.Get,
			AutomationsAttention: rx.Const(true),
			Palette:              theme.Colors,
			OnSelectWorkspaces: func() {
				section, fold := HandleWorkspacesClick(active.Peek(), collapsed.Peek())
				active.Set(section)
				collapsed.Set(fold)
			},
			OnSelectAutomations: func() {
				section, fold := HandleAutomationsClick(collapsed.Peek())
				active.Set(section)
				collapsed.Set(fold)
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
	if brand, ok := tester.Find("GOrca"); !ok || brand.Y+brand.H > wsRect.Y {
		t.Fatalf("the brand mark must sit above Workspaces: brand=%+v (found=%v) workspaces=%+v", brand, ok, wsRect)
	}
	if runtime.GOOS == "darwin" {
		if wsRect.Y < theme.HeaderH {
			t.Fatalf("expected Workspaces button to clear darwin traffic lights (y >= %v), got y=%v", theme.HeaderH, wsRect.Y)
		}
		img := tester.Image()
		topEdge := img.RGBAAt(int(RailWidth)-1, int(theme.HeaderH)/2)
		bodyEdge := img.RGBAAt(int(RailWidth)-1, int(theme.HeaderH)+40)
		bgSample := img.RGBAAt(4, int(theme.HeaderH)/2)
		if topEdge != bgSample {
			t.Fatalf("expected no vertical divider in darwin traffic-light band (y < %v): got %v, want bg %v", theme.HeaderH, topEdge, bgSample)
		}
		if bodyEdge == bgSample {
			t.Fatalf("expected vertical divider below darwin traffic-light band (y > %v), got bg %v", theme.HeaderH, bodyEdge)
		}
	}

	if err := tester.Click("Automations"); err != nil {
		t.Fatalf("Click(Automations): %v", err)
	}
	tester.Frame()
	if active.Peek() != SectionAutomations || collapsed.Peek() {
		t.Fatalf("unexpected state after clicking Automations: active=%s collapsed=%v", active.Peek(), collapsed.Peek())
	}

	if err := tester.Click("Pair Orca Mobile"); err != nil {
		t.Fatalf("Click(Pair Orca Mobile): %v", err)
	}
	if err := tester.Click("Open Settings"); err != nil {
		t.Fatalf("Click(Open Settings): %v", err)
	}
	if !pairedOpened || !settingsOpened {
		t.Fatalf("expected bottom rail icons to fire callbacks: pair=%v settings=%v", pairedOpened, settingsOpened)
	}
	if u := append(tester.Untracked(), tester.OwnedWrites()...); len(u) > 0 {
		t.Fatalf("untracked reads or owned writes: %v", u)
	}
}
