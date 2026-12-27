package shell

import (
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// The App and most of its models are plain Go values that goroutines change
// under their locks. Views follow revisions instead: whoever changes a value
// asks for a refresh, and one refresh on the UI thread takes in all that
// changed since the one before. A view repaints only when the value it derives
// from the models differs.

// RefreshVia has every request for a refresh, from any goroutine, run Refresh
// through post, which runs a function on the UI thread later. Requests made
// before it runs share it. post may drop the function while there is no
// window: the next one refreshes as it shows.
func (a *App) RefreshVia(post func(fn func())) {
	a.Invalidate = func() {
		if a.refreshing.CompareAndSwap(false, true) {
			post(a.Refresh)
		}
	}
}

// InvalidateViews asks for a refresh of what is on screen. Any goroutine may call it.
func (a *App) InvalidateViews() {
	if a.Invalidate != nil {
		a.Invalidate()
	}
}

// Refresh takes in the events and changes waiting and has the views read the
// models again. It runs on the UI thread.
func (a *App) Refresh() {
	a.refreshing.Store(false) // First: a change made from here on needs another refresh.
	snap := a.Store.Drain()
	a.syncCloudProfile()
	a.syncExplorerWorkspaceScope(snap)
	a.syncSearchScope(snap)
	a.syncDockBadge(snap)
	if !a.migrationRequired() {
		a.Sidebar.SyncMachineScope(a.Layout, a.Layout.SidebarMachineScope)
		a.pollBotsMeta(a.currentSection() == apprail.SectionBots)
		if a.Sidebar.PruneActivityCleared(a.machineCatalogsForSidebar(snap)) {
			a.saveAppPreferences()
		}
	}
	if at := a.botsMeta.itemOpen; at != nil {
		a.itemOpening(at)
	}
	a.openHeldDeepLink()
	a.syncVisibleTerminals()
	a.titles = nil
	a.touchModels()
	a.touch()
}

// Track has the binding running, of a view the App is given, run again when the App changes.
func (a *App) Track() { a.rev.Track() }

// touch has the views read the App again, after a change made on the UI thread.
func (a *App) touch() {
	a.titles = nil
	a.rev.Touch()
}

// layoutChanged shows and saves a change of the layout made on the UI thread.
func (a *App) layoutChanged() {
	a.Layout.Rev.Touch()
	a.saveLayoutSoon()
	a.syncVisibleTerminals()
	a.touch()
}

// touchModels has the views read every model again: a goroutine may have changed any of them.
func (a *App) touchModels() {
	a.Layout.Rev.Touch()
	a.Sidebar.Rev.Touch()
	a.Automations.Rev.Touch()
	a.Bots.Rev.Touch()
	a.Explorer.Rev.Touch()
	a.settings.Rev.Touch()
	a.Pairing.Rev.Touch()
	if tree := a.botsMeta.files.tree; tree != nil {
		tree.Rev.Touch()
	}
	a.mu.RLock()
	touchers := make([]func(), 0, len(a.Browsers)+len(a.Chats)+len(a.Docs))
	for _, st := range a.Browsers {
		touchers = append(touchers, st.Rev.Touch)
	}
	for _, st := range a.Chats {
		touchers = append(touchers, st.Rev.Touch)
	}
	for _, doc := range a.Docs {
		touchers = append(touchers, doc.Rev.Touch)
	}
	a.mu.RUnlock()
	for _, touch := range touchers {
		touch()
	}
}

// follow runs fn now and after every change of the App, for as long as the view calling it lasts.
func (a *App) follow(fn func()) {
	type none = struct{}
	ui.WatchFunc(func() none { a.rev.Track(); return none{} }, func(_, _ none) { fn() }, nil)
}

// snapshot is the state the views show. What reads it runs again when the App changes.
func (a *App) snapshot() state.Snapshot {
	a.rev.Track()
	return a.Store.Snapshot()
}

// activeWorktree is the ID of the workspace open now, for handlers.
func (a *App) activeWorktree() string { return a.Store.Snapshot().ActiveWorktreeID }

func (a *App) syncSearchScope(snap state.Snapshot) {
	scope, _ := a.explorerScopeFor(snap)
	if cl := a.Client(); cl != a.searchClient || scope.ID != a.searchWorktreeID {
		a.searchClient, a.searchWorktreeID = cl, scope.ID
		a.Search.ResetResults()
	}
}

// renderToasts shows the messages waiting, and those to come.
func (a *App) renderToasts() {
	uikit.Toasts(a.palette())
	c := ui.Current()
	a.follow(func() {
		a.mu.Lock()
		toasts, notices := a.pendingToasts, a.pendingNotices
		a.pendingToasts, a.pendingNotices = nil, nil
		a.mu.Unlock()
		for _, msg := range toasts {
			c.Toast(msg)
		}
		for _, t := range notices {
			c.AddToast(t)
		}
	})
}

// palette is the colors of the views. They follow the theme of the window by themselves.
func (a *App) palette() theme.Palette { return theme.Colors }
