package main

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui"
)

func TestFirstFrameRefreshDoesNotFreezeTabSelection(t *testing.T) {
	store := state.NewStore(nil)
	app := shell.NewApp(store, nil, "")
	var updates windowUpdates
	app.PostUI = updates.post
	app.RefreshVia(updates.post)
	store.SetInvalidate(app.InvalidateViews)
	app.Layout.SwitchWorkspace("work")
	for _, name := range []string{"First", "Second"} {
		app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, WorktreeID: "work", Title: name, TerminalHandle: name}, nil)
	}
	app.SetTerminalAdapter(shell.TerminalAdapter{Render: func(handle string, _ shell.TerminalViewProps) {
		ui.Text("Terminal: " + handle)
	}})

	// Windows can mount the view synchronously before window setup returns.
	view := ui.NewTester(app.View, 1280, 720)
	defer view.Close()
	view.Frame()
	store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: state.RuntimeStatus{LastError: "Waiting for host"}})
	posted := make(chan func(), 16)
	updates.bind(func(fn func()) { posted <- fn })
	frame := func() {
		for len(posted) > 0 {
			(<-posted)()
		}
		view.Frame()
	}
	frame()
	if !view.HasText("Waiting for host") || !view.HasText("Terminal: Second") {
		t.Fatalf("first frame missed a startup update: %v", view.Texts())
	}
	store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: state.RuntimeStatus{Connected: true}})
	frame()
	for _, name := range []string{"First", "Second"} {
		if err := view.Click(name); err != nil {
			t.Fatal(err)
		}
		frame()
		if view.HasText("Waiting for host") || !view.HasText("Terminal: "+name) {
			t.Fatalf("click on %s left stale content: %v", name, view.Texts())
		}
	}
}
