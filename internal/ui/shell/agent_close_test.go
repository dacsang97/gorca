package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func TestCloseAgentTabClosesOnlyTheAgentsPane(t *testing.T) {
	a := &App{Layout: splittree.NewDefaultLayout()}
	first, _ := a.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, WorktreeID: "wt", TerminalHandle: "term_lead"}, nil)
	a.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabChat, WorktreeID: "wt", SessionID: "sess_chat", RemoteTabID: "second-opening"}, nil)
	if _, ok := a.Layout.SplitPane(first, splittree.AxisHorizontal, splittree.Tab{Kind: splittree.TabTerminal, WorktreeID: "wt", TerminalHandle: "term_helper"}); !ok {
		t.Fatal("split failed")
	}
	open := func() map[string]bool {
		got := map[string]bool{}
		for _, pane := range a.Layout.AllPanes() {
			for _, tab := range pane.Tabs {
				got[tab.TerminalHandle+tab.SessionID] = true
			}
		}
		return got
	}

	if a.closeAgentTab("term_missing", "", "") {
		t.Fatal("an agent without an open tab must fall back to its host")
	}
	if !a.closeAgentTab("term_helper", "", "") {
		t.Fatal("the agent's pane was not found")
	}
	if got := open(); got["term_helper"] || !got["term_lead"] || !got["sess_chat"] {
		t.Fatalf("closing one agent touched other tabs: %v", got)
	}
	if a.closeAgentTab("", "sess_chat", "first-opening") || !open()["sess_chat"] {
		t.Fatal("a stale Activity row closed the reopened chat")
	}
	if !a.closeAgentTab("", "sess_chat", "second-opening") {
		t.Fatal("the agent's chat tab was not found")
	}
	if got := open(); got["sess_chat"] || !got["term_lead"] {
		t.Fatalf("closing a chat agent touched other tabs: %v", got)
	}
}
