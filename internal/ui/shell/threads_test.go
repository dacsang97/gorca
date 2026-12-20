package shell

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
)

func TestThreadsKeepMachineIdentityAndPreferActualTabs(t *testing.T) {
	const wt = "repo::/checkout"
	live := &state.AgentItem{ID: "conversation", SessionID: "conversation", WorktreeID: wt, Name: "Live name", StateSince: time.Unix(10, 0)}
	cached := []orcarpc.AgentHistoryThread{{SessionID: live.SessionID, WorktreeID: wt, Title: "Stale title", UpdatedAt: time.Unix(1, 0), TabOpen: true}}
	rows := map[sidebar.ThreadKey]sidebar.Thread{}
	for _, machine := range []string{"laptop", "studio"} {
		var tabs []orcarpc.SessionTabItem
		if machine == "studio" {
			tabs = []orcarpc.SessionTabItem{{ID: "studio-tab", Type: "agent-session", SessionID: live.SessionID}}
		}
		collectMachineThreads(rows, sidebar.MachineCatalog{ID: machine, Spaces: []state.Worktree{{ID: wt}}, Agents: []*state.AgentItem{live}},
			cached, []hostTabSnapshot{{snap: &orcarpc.SessionTabsSnapshot{Worktree: wt, Tabs: tabs}}})
	}
	laptop := rows[sidebar.ThreadKey{Machine: "laptop", Workspace: wt, Session: live.SessionID}]
	studio := rows[sidebar.ThreadKey{Machine: "studio", Workspace: wt, Session: live.SessionID}]
	if len(rows) != 2 || !laptop.Closed || studio.Closed || studio.Agent.Name != "Live name" || !studio.Latest.Equal(live.StateSince) {
		t.Fatalf("thread identity, tab authority or activity was lost: %#v", rows)
	}
}

func TestThreadsReopenOnlyTheRequestedConversationInItsWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name      string
		listed    bool
		reopened  string
		wantError bool
	}{
		{"open tab", true, "", false},
		{"retired chat", false, "repo::/target", false},
		{"moved chat", false, "repo::/elsewhere", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const wt, conversation = "repo::/target", "chat-to-open"
			var calls []string
			var mu sync.Mutex
			cl := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
				var got map[string]string
				_ = json.Unmarshal(req.Params, &got)
				mu.Lock()
				calls = append(calls, req.Method)
				revealed := slices.Contains(calls, "agentSession.reveal")
				mu.Unlock()
				switch {
				case req.Method == "session.tabs.list" && got["worktree"] == "id:"+wt:
					snap := orcarpc.SessionTabsSnapshot{Worktree: wt, Tabs: []orcarpc.SessionTabItem{{ID: "other", Type: "agent-session", SessionID: "not-our-chat"}}}
					if tc.listed || revealed {
						snap.Tabs = append(snap.Tabs, orcarpc.SessionTabItem{ID: "native-tab", Type: "agent-session", SessionID: conversation})
					}
					return snap, nil
				case req.Method == "agentSession.reveal" && got["sessionId"] == conversation:
					return map[string]any{"ok": true, "sessionId": conversation, "workspaceId": tc.reopened, "agent": "codex"}, nil
				default:
					return nil, &orcarpc.RPCError{Code: "unexpected_call", Message: "wrong route"}
				}
			})
			t.Cleanup(func() { _ = cl.Close() })
			ag := state.AgentItem{SessionID: conversation, WorktreeID: wt, Provider: "claude"}
			err := resolveThreadOpen(t.Context(), cl, &ag)
			wantCalls := []string{"session.tabs.list"}
			if !tc.listed {
				wantCalls = append(wantCalls, "agentSession.reveal")
				if !tc.wantError {
					wantCalls = append(wantCalls, "session.tabs.list")
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if (err != nil) != tc.wantError || !slices.Equal(calls, wantCalls) {
				t.Fatalf("history routing: calls=%v err=%v", calls, err)
			}
			if !tc.wantError && ag.ChatTabID != "native-tab" {
				t.Fatalf("open did not retain the tab identity returned by the host: %+v", ag)
			}
			if !tc.listed && !tc.wantError && (ag.WorktreeID != wt || ag.Provider != "codex") {
				t.Fatalf("reveal did not preserve workspace and adopt the provider: %+v", ag)
			}
		})
	}
}
