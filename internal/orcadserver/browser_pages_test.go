package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// A desktop opens a page's pop-up as a page of its Browser tab and closes
// pages; the host keeps the list, so the tab comes back with its pages.
func TestUpdateBrowserSavesTheTabsPages(t *testing.T) {
	ctx := context.Background()
	node := startLivePairedTestNode(t, "rt_browser_pages")
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	call := func(method string, params any, out any) *orcarpc.RPCError {
		t.Helper()
		raw, _ := json.Marshal(params)
		res, rpcErr := node.server.dispatchLocal(ctx, localrpc.Request{ID: method, Method: method, Params: raw})
		if rpcErr == nil && out != nil {
			b, _ := json.Marshal(res)
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatal(err)
			}
		}
		return rpcErr
	}
	if err := call("repo.add", map[string]string{"path": dir, "kind": "folder"}, nil); err != nil {
		t.Fatal(err)
	}
	var wl struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := call("worktree.list", map[string]any{}, &wl); err != nil || len(wl.Worktrees) != 1 {
		t.Fatalf("worktree.list: %v %+v", err, wl)
	}
	wt := "id:" + wl.Worktrees[0].ID
	var created struct {
		Tab orcarpc.SessionTabItem `json:"tab"`
	}
	if err := call("session.tabs.createBrowser", map[string]any{"worktree": wt, "url": "http://localhost:3000", "title": "App"}, &created); err != nil {
		t.Fatal(err)
	}
	first := created.Tab.ActivePageID
	if first == "" {
		t.Fatalf("created browser tab has no page: %+v", created.Tab)
	}

	pages := func() orcarpc.SessionTabItem {
		t.Helper()
		var snap orcarpc.SessionTabsSnapshot
		if err := call("session.tabs.list", map[string]any{"worktree": wt}, &snap); err != nil {
			t.Fatal(err)
		}
		for _, tab := range snap.Tabs {
			if tab.ID == created.Tab.ID {
				return tab
			}
		}
		t.Fatalf("browser tab missing: %+v", snap.Tabs)
		return orcarpc.SessionTabItem{}
	}

	if err := call("session.tabs.updateBrowser", map[string]any{
		"worktree": wt, "tabId": created.Tab.ID, "activePageId": "popup",
		"pages": []map[string]string{{"id": first, "url": "http://localhost:3000/login", "title": "Sign in"}, {"id": "popup", "url": "https://accounts.example/auth"}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	got := pages()
	if got.ActivePageID != "popup" || len(got.Pages) != 2 || got.Pages[0].ID != first || got.Pages[0].URL != "http://localhost:3000/login" ||
		got.Pages[0].Title != "Sign in" || got.Pages[1].ID != "popup" || got.Pages[1].URL != "https://accounts.example/auth" {
		t.Fatalf("pages not saved: active %q %+v", got.ActivePageID, got.Pages)
	}

	if err := call("session.tabs.updateBrowser", map[string]any{
		"worktree": wt, "tabId": created.Tab.ID, "activePageId": first,
		"pages": []map[string]string{{"id": first, "url": "http://localhost:3000/login"}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if got := pages(); got.ActivePageID != first || len(got.Pages) != 1 || got.Pages[0].Title != "Sign in" {
		t.Fatalf("closing a page: active %q %+v", got.ActivePageID, got.Pages)
	}

	for name, bad := range map[string]any{
		"unsafe url":      []map[string]string{{"id": first, "url": "file:///etc/passwd"}},
		"duplicate ids":   []map[string]string{{"id": first, "url": "https://a.test"}, {"id": first, "url": "https://b.test"}},
		"no active page":  []map[string]string{{"id": "other", "url": "https://a.test"}},
		"empty page list": []map[string]string{},
		"page without id": []map[string]string{{"id": "", "url": "https://a.test"}},
	} {
		if err := call("session.tabs.updateBrowser", map[string]any{"worktree": wt, "tabId": created.Tab.ID, "activePageId": first, "pages": bad}, nil); err == nil || err.Code != "invalid_argument" {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
}
