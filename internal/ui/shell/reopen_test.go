package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui"
)

func TestReopenClosedBrowserInOriginalWorkspace(t *testing.T) {
	a := NewApp(state.NewStore(nil), nil, "")
	for _, id := range []string{"first", "second"} {
		a.Layout.SwitchWorkspace(id)
		a.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabBrowser, ID: id, URL: "https://example.org/" + id}, nil)
		a.closeActiveTab()
	}
	a.Layout.SwitchWorkspace("other")
	for i, id := range []string{"second", "first"} {
		if i == 0 {
			a.HandleAppShortcut(ui.Ctrl|ui.Shift, ui.KeyT)
		} else {
			a.dispatchCommand("tab.reopen", a.Store.Snapshot())
		}
		pane := a.Layout.FindPane(a.Layout.FocusedPaneID)
		if a.Layout.ActiveWorkspaceID != id || pane == nil || len(pane.Tabs) != 1 || pane.Tabs[0].URL != "https://example.org/"+id {
			t.Fatalf("wanted browser in %s, got %s: %+v", id, a.Layout.ActiveWorkspaceID, pane)
		}
	}
}
