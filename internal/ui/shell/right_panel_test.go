package shell

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func TestHostTabRemovalRetiresCleanEditorStateButKeepsDrafts(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	baseline := func(name string) *editorpane.DocState {
		return editorpane.NewDocState("wt", name, "baseline", "", 0, false, 8)
	}
	kept, draft := baseline("keep.md"), baseline("draft.go")
	draft.GoTo(0, 0)
	draft.State.Insert("unsaved ")
	app.Docs["wt:keep.md"] = kept
	app.Docs["wt:draft.go"] = draft
	app.Docs["wt:closed.go"] = baseline("closed.go")
	app.docLoads["wt:loading.go"] = &editorDocLoad{}
	stillOpen := orcarpc.SessionTabItem{ID: "keep", Type: "markdown", FilePath: "keep.md"}
	app.applySessionTabsSnapshot("wt", &orcarpc.SessionTabsSnapshot{Worktree: "wt", Tabs: []orcarpc.SessionTabItem{
		stillOpen,
		{ID: "draft", Type: "file", RelativePath: "draft.go"},
		{ID: "closed", Type: "file", RelativePath: "closed.go"},
		{ID: "loading", Type: "file", RelativePath: "loading.go"},
	}}, nil)
	app.applySessionTabsSnapshot("wt", &orcarpc.SessionTabsSnapshot{Worktree: "wt", Tabs: []orcarpc.SessionTabItem{
		stillOpen,
		{ID: "diff", Type: "file", Mode: "diff", RelativePath: "closed.go"},
	}}, nil)
	if app.Docs["wt:closed.go"] != nil || app.docLoads["wt:loading.go"] != nil {
		t.Fatal("closed editor still has a cached baseline or a publishable load")
	}
	if app.Docs["wt:keep.md"] != kept || app.Docs["wt:draft.go"] != draft || draft.State.Buffer.String() != "unsaved baseline" {
		t.Fatal("host tab removal discarded an open editor or unsaved draft")
	}
}

func TestEditorHydrationCloseReopenDoesNotPublishStaleRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-editor-hydrate-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}

	calls := make(chan fixtureCall, 4)
	go serveFixtureCalls(listener, calls, t.Context().Done())
	client := orcarpc.NewLocalClient(socket, "fixture")
	defer client.Close()
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{Local: client}
	invalidate := make(chan struct{}, 4)
	app.Invalidate = func() { invalidate <- struct{}{} }

	tab := splittree.Tab{Kind: splittree.TabEditor, WorktreeID: "wt", FilePath: "notes.go"}
	key := "wt:notes.go"
	nextRead := func() fixtureCall {
		t.Helper()
		select {
		case call := <-calls:
			if call.req.Method != "files.read" {
				t.Fatalf("hydration called %s, want files.read", call.req.Method)
			}
			return call
		case <-time.After(3 * time.Second):
			t.Fatal("editor hydration did not read the file")
			return fixtureCall{}
		}
	}

	app.hydrateEditorTab(tab)
	first := nextRead()
	app.releaseTabContent(tab)
	app.hydrateEditorTab(tab)
	second := nextRead()

	// Complete the superseded read first. It must not publish or consume the
	// reopened read's token; only the second read may reach the document map.
	first.reply <- []byte(`{"content":"old"}`)
	select {
	case <-invalidate:
		t.Fatal("stale pre-close read published")
	case <-time.After(100 * time.Millisecond):
	}

	second.reply <- []byte(`{"content":"new"}`)
	select {
	case <-invalidate:
	case <-time.After(3 * time.Second):
		t.Fatal("reopened editor read did not publish")
	}
	app.mu.RLock()
	doc := app.Docs[key]
	app.mu.RUnlock()
	if doc == nil || doc.State.Buffer == nil || doc.State.Buffer.String() != "new" {
		t.Fatalf("stale pre-close read replaced the reopened editor: %v", doc)
	}
}
