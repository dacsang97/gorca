package shell

import (
	"context"
	"crypto/rand"
	"slices"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// renderBrowserTab shows the Browser tab at leaf's active index.
func (a *App) renderBrowserTab(c *ui.Context, leaf *splittree.Node, tab splittree.Tab, p theme.Palette) {
	st := a.ensureBrowserTabState(tab)
	stateKey := browserStateKey(tab)
	idx := leaf.ActiveTab
	update := func(fn func(t *splittree.Tab)) {
		if idx >= 0 && idx < len(leaf.Tabs) && leaf.Tabs[idx].ID == tab.ID {
			fn(&leaf.Tabs[idx])
		}
	}
	a.followBrowserPage(st, tab, update)

	var live func(string) (browserpane.Live, bool)
	var command func(string, browserpane.Command)
	var answer func(string, browserpane.PromptAnswer)
	if bm := a.BrowserManager; bm != nil {
		live, command, answer = bm.Live, bm.Command, bm.Answer
	}
	browserpane.Render(c, st, browserpane.Callbacks{
		Palette: p,
		OnNavigate: func(nextURL string) {
			update(func(t *splittree.Tab) {
				t.URL = nextURL
				t.DocFilePath = ""
				t.BrowserPages = slices.Clone(st.Pages)
			})
			a.navigateBrowser(st.PageKey(), nextURL)
			a.saveBrowserTab(tab, nextURL, "", st.ActivePageID)
			a.persistLayoutAsync()
		},
		OnRetryDocument: func() {
			a.loadBrowserDocument(a.Client(), stateKey, st, true)
		},
		OnSelectPage: func(pg splittree.BrowserPage) {
			// Each page keeps its own WebView, which shows where the page was.
			update(func(t *splittree.Tab) {
				t.ActivePageID = pg.ID
				t.URL = pg.URL
				t.DocFilePath = pg.DocFilePath
			})
			if pg.DocFilePath != "" {
				a.loadBrowserDocument(a.Client(), stateKey, st, false)
			}
			a.saveBrowserTab(tab, pg.URL, "", pg.ID)
			a.persistLayoutAsync()
		},
		OnClosePage: func(pg splittree.BrowserPage) {
			next, ok := st.RemovePage(pg.ID)
			if !ok {
				return
			}
			if a.BrowserManager != nil && a.BrowserManager.Close != nil {
				a.BrowserManager.Close(browserpane.PageKey(stateKey, pg.ID))
			}
			update(func(t *splittree.Tab) {
				t.BrowserPages = slices.Clone(st.Pages)
				t.ActivePageID = next.ID
				t.URL = next.URL
				t.DocFilePath = next.DocFilePath
			})
			a.saveBrowserPages(tab, st)
			a.persistLayoutAsync()
		},
		OnOpenExternal: a.OpenExternalURL,
		RenderWebView: func(c *ui.Context, key, url string) bool {
			return a.renderBrowserWebView(c, key, url, p)
		},
		Live:      live,
		OnCommand: command,
		OnAnswer:  answer,
	})
}

// followBrowserPage takes what the tab's page did on its own (a link, a
// redirect, its title) into the tab, and saves it on the host.
func (a *App) followBrowserPage(st *browserpane.State, tab splittree.Tab, update func(func(*splittree.Tab))) {
	if a.BrowserManager == nil || a.BrowserManager.Live == nil || st.CurrentURL == "" {
		return
	}
	live, ok := a.BrowserManager.Live(st.PageKey())
	if !ok || live.URL == "" {
		return
	}
	urlChanged, titleChanged := st.FollowLive(a.displayBrowserURL(live.URL), live.Title)
	if !urlChanged && !titleChanged {
		return
	}
	update(func(t *splittree.Tab) {
		t.URL = st.CurrentURL
		t.BrowserPages = slices.Clone(st.Pages)
		if titleChanged {
			t.Title = st.Title
		}
	})
	title := ""
	if titleChanged {
		title = st.Title
	}
	a.saveBrowserTab(tab, st.CurrentURL, title, st.ActivePageID)
	a.persistLayoutAsync()
}

// saveBrowserTab saves a Browser tab's active page on its host.
func (a *App) saveBrowserTab(tab splittree.Tab, url, title, activePageID string) {
	if tab.RemoteTabID == "" || tab.WorktreeID == "" {
		return
	}
	if _, ok := browserpane.SafeBrowserURL(url); !ok {
		url = ""
	}
	go func(cl *orcarpc.Client) {
		if cl != nil {
			_ = cl.SessionTabsUpdateBrowser(context.Background(), tab.WorktreeID, tab.RemoteTabID, url, title, activePageID)
		}
	}(a.Client())
}

// saveBrowserPages saves a Browser tab's page list on its host.
func (a *App) saveBrowserPages(tab splittree.Tab, st *browserpane.State) {
	if tab.RemoteTabID == "" || tab.WorktreeID == "" {
		return
	}
	pages := make([]orcarpc.BrowserTabPage, 0, len(st.Pages))
	for _, pg := range st.Pages {
		if pg.ID == "" {
			return // a tab the host never gave pages to
		}
		u, _ := browserpane.SafeBrowserURL(pg.URL)
		pages = append(pages, orcarpc.BrowserTabPage{ID: pg.ID, URL: u, Title: pg.Title})
	}
	activePageID := st.ActivePageID
	go func(cl *orcarpc.Client) {
		if cl != nil {
			_ = cl.SessionTabsSetBrowserPages(context.Background(), tab.WorktreeID, tab.RemoteTabID, activePageID, pages)
		}
	}(a.Client())
}

// openBrowserPopup opens a link a page opened in a new window (target=_blank,
// window.open, or "Open Link in New Page") as a page of the page's Browser
// tab. It reports false when no desktop tab shows the page of key.
func (a *App) openBrowserPopup(key, rawURL string) bool {
	safe, ok := browserpane.SafeBrowserURL(a.displayBrowserURL(rawURL))
	if !ok {
		return false
	}
	a.mu.RLock()
	var st *browserpane.State
	for _, s := range a.Browsers {
		if s.PageKey() == key || slices.ContainsFunc(s.Pages, func(p splittree.BrowserPage) bool { return browserpane.PageKey(s.StateKey, p.ID) == key }) {
			st = s
			break
		}
	}
	a.mu.RUnlock()
	if st == nil {
		return false
	}
	a.Layout.Lock()
	var tab splittree.Tab
	found := false
	for _, pane := range a.Layout.AllWorkspacePanes() {
		for i := range pane.Tabs {
			t := &pane.Tabs[i]
			if t.Kind != splittree.TabBrowser || browserStateKey(*t) != st.StateKey {
				continue
			}
			page := splittree.BrowserPage{ID: newBrowserPageID(), URL: safe, Title: safe}
			st.AddPage(page)
			t.BrowserPages = slices.Clone(st.Pages)
			t.ActivePageID = page.ID
			t.URL = safe
			t.DocFilePath = ""
			pane.ActiveTab = i
			a.Layout.FocusedPaneID = pane.PaneID
			tab, found = *t, true
			break
		}
		if found {
			break
		}
	}
	a.Layout.Unlock()
	if !found {
		return false
	}
	a.saveBrowserPages(tab, st)
	a.persistLayoutAsync()
	a.InvalidateViews()
	return true
}

func newBrowserPageID() string {
	return "page-" + rand.Text()
}

// closeBrowserWebViews closes the WebViews of every page of a Browser tab.
func (a *App) closeBrowserWebViews(tab splittree.Tab) {
	if a.BrowserManager == nil || a.BrowserManager.Close == nil {
		return
	}
	stateKey := browserStateKey(tab)
	a.mu.RLock()
	st := a.Browsers[stateKey]
	var pages []splittree.BrowserPage
	if st != nil {
		pages = slices.Clone(st.Pages)
	}
	a.mu.RUnlock()
	closed := map[string]bool{}
	closeKey := func(k string) {
		if k != "" && !closed[k] {
			closed[k] = true
			a.BrowserManager.Close(k)
		}
	}
	closeKey(stateKey)
	closeKey(tab.ActivePageID)
	for _, pg := range append(pages, tab.BrowserPages...) {
		closeKey(browserpane.PageKey(stateKey, pg.ID))
	}
}
