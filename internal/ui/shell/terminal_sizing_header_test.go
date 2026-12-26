package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestWorkspaceHeaderShowsDaemonSizingOwner(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt")
	app.applySessionTabsSnapshot("wt", &orcarpc.SessionTabsSnapshot{
		Worktree: "wt",
		Tabs: []orcarpc.SessionTabItem{
			{ID: "term", Type: "terminal", Terminal: "pty-1", Status: "ready", Title: "Shell"},
		},
	}, nil)

	owner := TerminalSizingMobile
	var restored []string
	app.SetTerminalAdapter(TerminalAdapter{
		SizingOwner: func(handle string) TerminalSizingOwner { return owner },
		RestoreFit:  func(handle string) { restored = append(restored, handle) },
	})

	tester := newAppTester(app, func() { app.renderWorkspaceTabs(theme.Dark) }, 900, 50)
	if !tester.HasText("Sized by phone") {
		t.Fatalf("phone sizing indicator missing: %v", tester.Texts())
	}
	if err := tester.Click("Take back"); err != nil {
		t.Fatalf("Take back action missing: %v", err)
	}
	if len(restored) != 1 || restored[0] != "pty-1" {
		t.Fatalf("Take back did not reclaim the terminal: %v", restored)
	}

	// A disconnected phone leaves its fit held, but no longer owns the size.
	owner = TerminalSizingNone
	tester.changed()
	if tester.HasText("Sized by phone") {
		t.Fatalf("indicator stayed after ownership released: %v", tester.Texts())
	}

	owner = TerminalSizingOtherWindow
	tester.changed()
	if !tester.HasText("Sized by another window") {
		t.Fatalf("other-window sizing indicator missing: %v", tester.Texts())
	}
	if err := tester.Click("Fit this window"); err != nil {
		t.Fatalf("Fit this window action missing: %v", err)
	}
	if len(restored) != 2 || restored[1] != "pty-1" {
		t.Fatalf("Fit this window did not reclaim the terminal: %v", restored)
	}
}
