package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func TestUnforwardedURLShowsTheServersPort(t *testing.T) {
	remote := func(localPort int) (string, int, bool) {
		switch localPort {
		case 5555:
			return "localhost", 3000, true
		case 6666:
			return "localhost", 80, true
		case 7777:
			return "::1", 443, true
		}
		return "", 0, false
	}
	for raw, want := range map[string]string{
		"http://127.0.0.1:5555/app?x=1#h": "http://localhost:3000/app?x=1#h",
		"http://127.0.0.1:6666/":          "http://localhost/",
		"https://127.0.0.1:7777/x":        "https://[::1]/x",
		"http://127.0.0.1:9999/":          "http://127.0.0.1:9999/", // not a forward of ours
		"https://example.com/":            "https://example.com/",
	} {
		if got := unforwardedURL(raw, remote); got != want {
			t.Errorf("unforwardedURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

// A link a page opens in a new window becomes a page of its Browser tab,
// right after the page that opened it.
func TestBrowserPopupOpensAsPageOfItsTab(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	tab := splittree.Tab{
		ID: "browser-ws", Kind: splittree.TabBrowser, WorktreeID: "wt", BrowserWorkspaceID: "ws",
		URL: "https://app.test", ActivePageID: "p1", BrowserPages: []splittree.BrowserPage{{ID: "p1", URL: "https://app.test"}},
	}
	other := splittree.Tab{ID: "term", Kind: splittree.TabTerminal}
	pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
	pane.Tabs = []splittree.Tab{tab, other}
	pane.ActiveTab = 1
	st := app.ensureBrowserTabState(tab)

	if app.openBrowserPopup("unknown-page", "https://x.test") {
		t.Fatal("opened a pop-up for a page no tab shows")
	}
	if app.openBrowserPopup("p1", "javascript:alert(1)") {
		t.Fatal("opened an unsafe pop-up")
	}
	if !app.openBrowserPopup("p1", "https://accounts.test/auth") {
		t.Fatal("pop-up of a shown page was not opened")
	}
	got := pane.Tabs[0]
	if pane.ActiveTab != 0 || len(got.BrowserPages) != 2 || got.ActivePageID != got.BrowserPages[1].ID ||
		got.BrowserPages[1].URL != "https://accounts.test/auth" || got.URL != "https://accounts.test/auth" {
		t.Fatalf("pop-up page: active tab %d, %+v", pane.ActiveTab, got)
	}
	if st.PageKey() != got.ActivePageID || st.CurrentURL != "https://accounts.test/auth" {
		t.Fatalf("pane state did not move to the pop-up: %q %q", st.PageKey(), st.CurrentURL)
	}
	if browserpane.PageKey(st.StateKey, "p1") != "p1" {
		t.Fatal("the opener's page changed WebView")
	}
}

func TestParseLoopbackURLNamesServerPort(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		host    string
		port    int
		forward string
	}{
		{"http://localhost:3000/app?q=1#top", "localhost", 3000, "http://127.0.0.1:5555/app?q=1#top"},
		{"http://0.0.0.0:5173/", "localhost", 5173, "http://127.0.0.1:5555/"},
		{"http://[::]:8080", "localhost", 8080, "http://127.0.0.1:5555"},
		{"http://app.localhost:4000/x", "localhost", 4000, "http://127.0.0.1:5555/x"},
		{"https://LOCALHOST", "localhost", 443, "https://127.0.0.1:5555"},
		{"http://127.0.0.1", "127.0.0.1", 80, "http://127.0.0.1:5555"},
		{"http://[::1]:9229/json", "::1", 9229, "http://127.0.0.1:5555/json"},
	} {
		u, target, ok := parseLoopbackURL(tc.raw)
		if !ok || target.host != tc.host || target.port != tc.port {
			t.Errorf("parseLoopbackURL(%q) = %+v, %v; want %s:%d", tc.raw, target, ok, tc.host, tc.port)
			continue
		}
		if got := forwardedURL(u, 5555); got != tc.forward {
			t.Errorf("forwardedURL(%q) = %q, want %q", tc.raw, got, tc.forward)
		}
	}
	for _, raw := range []string{
		"https://github.com/dacsang97/gorca",
		"http://192.168.1.5:3000",
		"http://localhost.example.com:3000",
		"http://user:pw@localhost:3000",
		"file:///tmp/x.html",
		"http://localhost:99999",
		"localhost:3000",
	} {
		if _, _, ok := parseLoopbackURL(raw); ok {
			t.Errorf("parseLoopbackURL(%q) named a loopback port", raw)
		}
	}
}
