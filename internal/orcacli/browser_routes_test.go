package orcacli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestBrowserRouteMethodsMatchReference(t *testing.T) {
	path := filepath.Join("..", "..", "tests", "e2e", "testdata", "orcad-reference.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read reference: %v", err)
	}
	var reference struct {
		RPC []struct {
			Name string `json:"name"`
		} `json:"rpc"`
	}
	if err := json.Unmarshal(raw, &reference); err != nil {
		t.Fatalf("parse reference: %v", err)
	}
	catalog := make(map[string]bool, len(reference.RPC))
	for _, rpc := range reference.RPC {
		catalog[rpc.Name] = true
	}
	currentOrcaAdditions := map[string]bool{
		"browser.profileImportSitesFromBrowser": true,
		"browser.profileRefreshCookies":         true,
		"browser.profileSetDefault":             true,
	}
	for key, method := range browserRPCMethods {
		if !catalog[method] && !currentOrcaAdditions[method] {
			t.Errorf("%q maps to %q, which is not in the pinned RPC catalog", key, method)
		}
	}
}

func TestBrowserRouteBuildsHandlerParams(t *testing.T) {
	t.Setenv("ORCA_WORKTREE_ID", "")
	t.Setenv("ORCA_TAB_ID", "")
	for _, tc := range []struct {
		name   string
		key    string
		parsed ParsedArgs
		params map[string]any
		method string
		want   string
	}{
		{
			name: "snapshot target and typed options",
			key:  "snapshot",
			params: map[string]any{
				"compact":  true,
				"depth":    "4",
				"full":     true,
				"page":     "BrowserPageId: page-1\nTitle: Example",
				"selector": "main",
				"urls":     true,
				"worktree": "all",
			},
			method: "browser.snapshot",
			want:   `{"compact":true,"depth":4,"full":true,"page":"page-1","selector":"main","urls":true}`,
		},
		{
			name: "navigation target keeps expected URL",
			key:  "goto",
			parsed: ParsedArgs{Flags: map[string]FlagValue{
				"worktree": {Str: "id:worktree-1"},
			}},
			params: map[string]any{
				"expectUrl": "https://example.test/old",
				"page":      "page-2",
				"url":       "https://example.test/new",
				"worktree":  "id:worktree-1",
			},
			method: "browser.goto",
			want:   `{"expectUrl":"https://example.test/old","page":"page-2","url":"https://example.test/new","worktree":"id:worktree-1"}`,
		},
		{
			name:   "element selector alias",
			key:    "click",
			params: map[string]any{"selector": "button.submit", "worktree": "repo-1"},
			method: "browser.click",
			want:   `{"element":"button.submit","worktree":"repo-1"}`,
		},
		{
			name:   "check and uncheck encode their state",
			key:    "uncheck",
			params: map[string]any{"element": "@e3", "worktree": "repo-1"},
			method: "browser.check",
			want:   `{"checked":false,"element":"@e3","worktree":"repo-1"}`,
		},
		{
			name:   "image format alias and flags",
			key:    "screenshot",
			params: map[string]any{"annotate": true, "format": "JPG", "ifChanged": true, "page": "page-3"},
			method: "browser.screenshot",
			want:   `{"annotate":true,"format":"jpeg","ifChanged":true,"page":"page-3"}`,
		},
		{
			name:   "full screenshot defaults format",
			key:    "full-screenshot",
			params: map[string]any{},
			method: "browser.fullScreenshot",
			want:   `{"format":"png"}`,
		},
		{
			name: "cookie set preserves empty values and types options",
			key:  "cookie set",
			parsed: ParsedArgs{Flags: map[string]FlagValue{
				"worktree": {Str: "repo-1"},
			}},
			params: map[string]any{"name": "session", "value": "", "expires": "0", "secure": true, "httpOnly": true, "sameSite": "Lax", "path": "/", "page": "page-4", "worktree": "repo-1"},
			method: "browser.cookie.set",
			want:   `{"expires":0,"httpOnly":true,"name":"session","page":"page-4","path":"/","sameSite":"Lax","secure":true,"value":"","worktree":"repo-1"}`,
		},
		{
			name: "cookie import shape",
			key:  "cookie import",
			parsed: ParsedArgs{Flags: map[string]FlagValue{
				"domain": {Str: "example.com" + RepeatedFlagSeparator + "example.org"},
			}},
			params: map[string]any{
				"browserProfile": "Profile 1",
				"domain":         []string{"example.com", "example.org"},
				"from":           "chrome",
				"page":           "page-5",
				"profileId":      "isolated",
				"worktree":       "ignored-when-profile-is-explicit",
			},
			method: "browser.profileImportSitesFromBrowser",
			want:   `{"browserFamily":"chrome","browserPageId":"page-5","browserProfile":"Profile 1","profileId":"isolated","sites":["example.com","example.org"]}`,
		},
		{
			name:   "cookie refresh explicit profile",
			key:    "cookie refresh",
			params: map[string]any{"profileId": "isolated", "page": "page-6", "includeChanged": true},
			method: "browser.profileRefreshCookies",
			want:   `{"browserPageId":"page-6","includeChanged":true,"profileId":"isolated"}`,
		},
		{
			name:   "tab create placement split and focus",
			key:    "tab create",
			params: map[string]any{"url": "https://example.test", "profileId": "isolated", "split": "right", "headless": true, "focus": true, "worktree": "id:worktree-1"},
			method: "browser.tabCreate",
			want:   `{"activate":true,"navigation":"all","placement":{"kind":"server"},"profileId":"isolated","split":"right","url":"https://example.test","worktree":"id:worktree-1"}`,
		},
		{
			name:   "tab profile create defaults scope",
			key:    "tab profile create",
			params: map[string]any{"label": "Staging"},
			method: "browser.profileCreate",
			want:   `{"label":"Staging","scope":"isolated"}`,
		},
		{
			name:   "viewport reset",
			key:    "viewport",
			params: map[string]any{"reset": true, "width": "900", "height": "700", "mobile": true, "page": "page-7"},
			method: "browser.viewport",
			want:   `{"page":"page-7","reset":true}`,
		},
		{
			name:   "storage namespace route",
			key:    "storage local set",
			params: map[string]any{"key": "theme", "value": "dark", "page": "page-8", "expectUrl": "https://example.test/", "worktree": "all"},
			method: "browser.storage.local.set",
			want:   `{"expectUrl":"https://example.test/","key":"theme","page":"page-8","value":"dark"}`,
		},
		{
			name:   "browser namespace alias",
			key:    "browser storage session get",
			params: map[string]any{"key": "state"},
			method: "browser.storage.session.get",
			want:   `{"key":"state"}`,
		},
		{
			name:   "numeric mouse values",
			key:    "mouse wheel",
			params: map[string]any{"dx": "0.5", "dy": "120", "page": "page-9"},
			method: "browser.mouseWheel",
			want:   `{"dx":0.5,"dy":120,"page":"page-9"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := cloneBrowserParams(tc.params)
			method, ok := browserRoute(tc.key, tc.parsed, params)
			if !ok || method != tc.method {
				t.Fatalf("route = %q, %t; want %q", method, ok, tc.method)
			}
			assertBrowserJSON(t, params, tc.want)
		})
	}
}

func TestBrowserRouteAddsCallerTabContext(t *testing.T) {
	t.Setenv("ORCA_TAB_ID", "tab-caller")
	for _, tc := range []struct {
		key, wantMethod, want string
	}{
		{"open-url", "browser.openUrl", `{"fromTabId":"tab-caller","url":"https://example.test"}`},
		{"tab create", "browser.tabCreate", `{"split":"right","splitFromTabId":"tab-caller"}`},
	} {
		t.Run(tc.key, func(t *testing.T) {
			params := map[string]any{}
			if tc.key == "open-url" {
				params["url"] = "https://example.test"
			} else {
				params["split"] = "right"
			}
			method, ok := browserRoute(tc.key, ParsedArgs{}, params)
			if !ok || method != tc.wantMethod {
				t.Fatalf("route = %q, %t; want %q", method, ok, tc.wantMethod)
			}
			assertBrowserJSON(t, params, tc.want)
		})
	}
}

func TestBrowserRouteLeavesMultiCallFlowsToLocalHandling(t *testing.T) {
	for _, key := range []string{"cookie import", "cookie refresh", "tab profile use-default"} {
		t.Run(key, func(t *testing.T) {
			params := map[string]any{"page": "page-1", "worktree": "repo-1"}
			method, ok := browserRoute(key, ParsedArgs{}, params)
			if ok || method != "" {
				t.Fatalf("route = %q, %t; want no single-RPC route", method, ok)
			}
			if !reflect.DeepEqual(params, map[string]any{"page": "page-1", "worktree": "repo-1"}) {
				t.Fatalf("parameters changed on declined route: %#v", params)
			}
		})
	}
}

func cloneBrowserParams(params map[string]any) map[string]any {
	clone := make(map[string]any, len(params))
	for key, value := range params {
		clone[key] = value
	}
	return clone
}

func assertBrowserJSON(t *testing.T, actual any, expected string) {
	t.Helper()
	encoded, err := json.Marshal(actual)
	if err != nil {
		t.Fatalf("marshal actual params: %v", err)
	}
	var got, want any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatalf("parse actual params: %v", err)
	}
	if err := json.Unmarshal([]byte(expected), &want); err != nil {
		t.Fatalf("parse expected params: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("params = %s, want %s", encoded, expected)
	}
}
