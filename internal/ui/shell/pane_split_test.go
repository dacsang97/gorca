package shell

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// A pane whose active tab is not a live terminal is split by the host too. A
// pane made only on the desktop is gone with the host's next snapshot, which
// then lays the new terminal over the chat it was to stand beside.
func TestSplittingAChatPaneKeepsTheChatBesideTheNewTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-pane-split-")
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

	chat := orcarpc.SessionTabItem{Type: "agent-session", ID: "chat-tab", SessionID: "chat", Agent: "claude", Title: "Chat"}
	shell := orcarpc.SessionTabItem{Type: "terminal", ID: "shell", ParentTabID: "shell", LeafID: "shell", Terminal: "pty-shell", Status: "ready"}
	added := orcarpc.SessionTabItem{Type: "terminal", ID: "added", ParentTabID: "added", LeafID: "added", Terminal: "pty-added", Status: "ready"}
	single := orcarpc.SessionTabsSnapshot{
		Worktree: "wt", PublicationEpoch: "host", SnapshotVersion: 1, ActiveGroupID: "default", ActiveTabID: chat.ID,
		TabGroups: []orcarpc.SessionTabGroup{{ID: "default", ActiveTabID: chat.ID, TabOrder: []string{chat.ID, shell.ID}}},
		Tabs:      []orcarpc.SessionTabItem{chat, shell},
	}
	split := orcarpc.SessionTabsSnapshot{
		Worktree: "wt", PublicationEpoch: "host", SnapshotVersion: 2, ActiveGroupID: added.ID, ActiveTabID: added.ID,
		TabGroups: []orcarpc.SessionTabGroup{
			{ID: "default", ActiveTabID: chat.ID, TabOrder: []string{chat.ID, shell.ID}},
			{ID: added.ID, ActiveTabID: added.ID, TabOrder: []string{added.ID}},
		},
		TabGroupLayout: &orcarpc.TabGroupLayoutNode{
			Type: "split", Direction: "horizontal", Ratio: 0.5,
			First:  &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "default"},
			Second: &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: added.ID},
		},
		Tabs: []orcarpc.SessionTabItem{chat, shell, added},
	}

	// The fixture is a host that splits the group of the tab it is asked to.
	var mu sync.Mutex
	var asked map[string]any
	calls := make(chan fixtureCall, 8)
	go serveFixtureCalls(listener, calls, t.Context().Done())
	go func() {
		for {
			select {
			case <-t.Context().Done():
				return
			case call := <-calls:
				reply := json.RawMessage(`{}`)
				switch call.req.Method {
				case "session.tabs.createTerminal":
					mu.Lock()
					asked, _ = call.req.Params.(map[string]any)
					mu.Unlock()
					reply, _ = json.Marshal(map[string]any{"tab": added})
				case "session.tabs.list":
					mu.Lock()
					now := single
					if asked != nil {
						now = split
					}
					mu.Unlock()
					reply, _ = json.Marshal(now)
				}
				call.reply <- reply
			}
		}
	}()

	client := orcarpc.NewLocalClient(socket, "fixture")
	defer client.Close()
	app := NewApp(state.NewStore(nil), nil, "")
	t.Cleanup(app.stopRemoteAutomationsPoller)
	app.client = &orcarpc.Client{Local: client}
	app.Invalidate = func() {}
	app.Layout.SwitchWorkspace("wt")
	app.applySessionTabsSnapshot("wt", &single, nil)
	if app.Layout.Root.IsSplit || len(app.Layout.Root.Tabs) != 2 || app.Layout.Root.Tabs[app.Layout.Root.ActiveTab].Kind != splittree.TabChat {
		t.Fatalf("expected one pane showing the chat: %+v", app.Layout.Root)
	}

	app.splitPane(app.Layout.FocusedPaneID, splittree.AxisHorizontal, "wt")

	deadline := time.Now().Add(3 * time.Second)
	for {
		app.Layout.Lock()
		root := app.Layout.Root
		done := root.IsSplit && root.Second != nil && len(root.Second.Tabs) == 1 && root.Second.Tabs[0].TerminalHandle == "pty-added"
		app.Layout.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			app.mu.RLock()
			toasts := app.pendingToasts
			app.mu.RUnlock()
			t.Fatalf("the split did not survive the host's snapshot (toasts %q): %+v", toasts, root)
		}
		time.Sleep(10 * time.Millisecond)
	}
	app.Layout.Lock()
	defer app.Layout.Unlock()
	root := app.Layout.Root
	if root.Axis != splittree.AxisHorizontal || root.First == nil || root.First.IsSplit || len(root.First.Tabs) != 2 ||
		root.First.Tabs[root.First.ActiveTab].Kind != splittree.TabChat {
		t.Fatalf("the chat is not beside the new terminal: %+v", root.First)
	}
	mu.Lock()
	defer mu.Unlock()
	if asked["afterTabId"] != chat.ID || asked["splitDirection"] != "horizontal" || asked["afterLeafId"] != nil {
		t.Fatalf("the host was not asked to split the chat's group: %v", asked)
	}
}
