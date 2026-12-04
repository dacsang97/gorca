package profile

import (
	"strings"
	"testing"
)

func TestProjectSessionSalvagesKnownTabFieldsWithoutSensitiveState(t *testing.T) {
	session, err := projectSession([]byte(`{
		"tabsByWorktree":{"wt":[
			{"id":"terminal-entity","ptyId":"live-pty-secret","worktreeId":"wt","title":"Shell","customTitle":"Saved shell"},
			{"id":"","worktreeId":"wt","title":"invalid"}
		]},
		"unifiedTabs":{"wt":[
			{"id":"tab-1","entityId":"terminal-entity","groupId":"g","worktreeId":"wt","contentType":"terminal","label":"Shell","customLabel":null,"sortOrder":0,"createdAt":1},
			{"id":"bad","entityId":"bad","groupId":"g","worktreeId":"wt","contentType":"future-secret-tab","label":"bad","sortOrder":1,"createdAt":2}
		]},
		"tabGroups":{"wt":[{"id":"g","worktreeId":"wt","activeTabId":"tab-1","tabOrder":["tab-1"]}]},
		"tabGroupLayouts":{"wt":{"type":"leaf","groupId":"g"}},
		"openFilesByWorktree":{"wt":[{"filePath":"/repo/main.go","relativePath":"main.go","worktreeId":"wt","language":"go","dirtyDraftContent":"draft-secret"}]},
		"browserTabsByWorktree":{"wt":[{"id":"browser-1","worktreeId":"wt","url":"https://example.test","title":"Example","loading":false,"sessionPartition":"partition-secret"}]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(session.SavedTerminalTabs["wt"]) != 1 || len(session.SavedUnifiedTabs["wt"]) != 1 || len(session.SavedTabGroups["wt"]) != 1 {
		t.Fatalf("valid tab records were not independently salvaged: %#v", session)
	}
	if session.OpenFilesByWorktree["wt"][0].FilePath != "/repo/main.go" || session.BrowserTabsByWorktree["wt"][0].URL != "https://example.test" {
		t.Fatalf("known file/browser fields were not retained: %#v", session)
	}
	for _, forbidden := range []string{"live-pty-secret", "draft-secret", "partition-secret", "future-secret-tab"} {
		if strings.Contains(string(session.Payload), forbidden) {
			t.Fatalf("unapproved saved-session field %q survived projection: %s", forbidden, session.Payload)
		}
	}
}
