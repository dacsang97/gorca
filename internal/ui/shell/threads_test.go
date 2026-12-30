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

func TestThreadRecentProjectPlacement(t *testing.T) {
	a := NewApp(state.NewStore(nil), nil, "")
	a.LoadMachineCatalog = func(context.Context, string, func(sidebar.MachineCatalog)) error { return nil }
	a.machineOrder = []string{"", "studio"}
	a.machineCatalogs = map[string]sidebar.MachineCatalog{"studio": {Name: "Studio", Projects: []state.Project{{ID: "p", Kind: "git"}}, Spaces: []state.Worktree{
		{ID: "main", RepoID: "p", IsMain: true}, {ID: "branch", RepoID: "p"}, {ID: "bot", RepoID: "p", BotID: "b"},
	}}}
	a.Sidebar.LastChatWorkspace = map[string]string{sidebar.BotHomeKey("studio", "p"): "branch"}
	if _, repo := a.recentThreadTarget("studio", "main"); repo != "p" {
		t.Fatal("expected a separate checkout")
	}
	a.Sidebar.ThreadsView = true
	if id, repo := a.recentThreadTarget("studio", "main"); id != "branch" || repo != "" {
		t.Fatalf("expected last visit, got %q %q", id, repo)
	}
	a.Sidebar.LastChatWorkspace[sidebar.BotHomeKey("studio", "p")] = "bot"
	if id, _ := a.recentThreadTarget("studio", "main"); id != "main" {
		t.Fatalf("bot workspace selected: %q", id)
	}
	a.Sidebar.NewChatsStartIn = "new"
	queued := make(chan func(), 4)
	a.PostUI = func(fn func()) { queued <- fn }
	a.ConnectMachine = func(_ context.Context, machine string) (*orcarpc.Client, error) {
		if machine != "studio" {
			t.Errorf("wrong host: %s", machine)
		}
		return newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			var p map[string]any
			_ = json.Unmarshal(req.Params, &p)
			switch req.Method {
			case "worktree.create":
				if p["repo"] == "id:p" && p["baseBranch"] == "feature/review" {
					return map[string]any{"worktree": map[string]string{"id": "fresh"}}, nil
				}
			case "agentSession.create":
				if p["worktree"] == "id:fresh" {
					return map[string]any{"ok": true, "value": map[string]string{"sessionId": "new-chat"}}, nil
				}
			}
			return nil, &orcarpc.RPCError{Code: "unexpected_call", Message: req.Method}
		}), nil
	}
	id, repo := a.recentThreadTarget("studio", "main")
	a.startBranchThreadChat("studio", id, "omp", "review", repo, "feature/review")
	select {
	case <-queued:
		a.mu.RLock()
		defer a.mu.RUnlock()
		if !slices.ContainsFunc(a.threads.history["studio"].rows, func(row orcarpc.AgentHistoryThread) bool {
			return row.SessionID == "new-chat" && row.WorktreeID == "fresh"
		}) {
			t.Fatal("chat not routed to the new checkout")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("workspace launch did not complete")
	}
}

func TestThreadHomeLaunchAndProjectRouting(t *testing.T) {
	for _, tc := range []struct {
		name, selected, workspace, preferred, wantAgent string
	}{
		{"Home", "", "folder:shared", "codex", "codex"},
		{"project", "repo::/checkout", "repo::/checkout", "missing", "omp"},
		{"ordinary folder", "folder:mine", "folder:mine", "disabled", "omp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
				var params map[string]any
				_ = json.Unmarshal(req.Params, &params)
				switch req.Method {
				case "agentSession.agents":
					return []map[string]any{{"agent": "disabled", "available": false}, {"agent": "omp"}, {"agent": "codex"}}, nil
				case "settings.get":
					return map[string]any{"settings": map[string]string{"defaultTuiAgent": tc.preferred}}, nil
				case "folderWorkspace.create":
					if tc.selected == "" && params["projectGroupId"] == "orca:thread-home" {
						return map[string]any{"folder": map[string]string{"id": "shared"}}, nil
					}
				case "agentSession.create":
					if params["worktree"] == "id:"+tc.workspace && params["agent"] == tc.wantAgent {
						return map[string]any{"ok": true, "value": map[string]string{"sessionId": "new-chat"}}, nil
					}
				}
				return nil, &orcarpc.RPCError{Code: "unexpected_call", Message: req.Method + ": " + string(req.Params)}
			})
			defer host.Close()
			chat, err := createThread(t.Context(), host, tc.selected)
			if err != nil || chat.SessionID != "new-chat" || chat.WorktreeID != tc.workspace || chat.Agent != tc.wantAgent {
				t.Fatalf("created %+v, error %v", chat, err)
			}
		})
	}
}

func TestThreadHomeStaysInHistoryAcrossMachineSwitch(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.activeMachineID = "remote"
	queued := make(chan func(), 4)
	app.PostUI = func(fn func()) { queued <- fn }
	app.ConnectMachine = func(_ context.Context, machine string) (*orcarpc.Client, error) {
		if machine != "" {
			t.Errorf("selected local Home, connected to %q", machine)
		}
		return newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			switch req.Method {
			case "agentSession.agents":
				return []orcarpc.RegisteredAgent{{Agent: "omp"}}, nil
			case "folderWorkspace.create":
				return map[string]any{"folder": map[string]string{"id": "shared"}}, nil
			case "agentSession.create":
				return map[string]any{"ok": true, "value": map[string]string{"sessionId": "new-chat"}}, nil
			}
			return nil, &orcarpc.RPCError{Code: "unexpected_call", Message: req.Method}
		}), nil
	}
	app.OnActivateMachine = func(MachineActivation) { t.Error("late launch stole focus") }
	app.startThread("", "")
	app.settings.SwitchingMachine = true
	for app.threads.starting.Load() {
		select {
		case fn := <-queued:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("launch did not finish")
		}
	}
	m := sidebar.MachineCatalog{Spaces: []state.Worktree{{ID: "folder:shared", Path: "/data/profiles/default/threads/home"}}}
	rows := map[sidebar.ThreadKey]sidebar.Thread{}
	collectMachineThreads(rows, m, app.threads.history[""].rows, nil)
	if !rows[sidebar.ThreadKey{Workspace: "folder:shared", Session: "new-chat"}].ThreadHome {
		t.Fatalf("local Home chat missing from Threads: %+v", rows)
	}
}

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

func TestTerminalThreadKeepsItsTitleWhenAnotherMachineOpens(t *testing.T) {
	const wt, handle, machine = "repo::/checkout", "term_agent", "studio"
	catalog := func(active bool, name string) []sidebar.MachineCatalog {
		return []sidebar.MachineCatalog{{
			ID: machine, Active: active, Spaces: []state.Worktree{{ID: wt}},
			Agents: []*state.AgentItem{{ID: handle, TerminalHandle: handle, WorktreeID: wt, Provider: "claude", Name: name, StateSince: time.Unix(10, 0)}},
		}}
	}
	title := func(app *App, machines []sidebar.MachineCatalog) string {
		rows, _ := app.loadThreads(machines)
		if len(rows) != 1 {
			t.Fatalf("threads = %#v, want the one terminal thread", rows)
		}
		return rows[0].Agent.Name
	}

	// Open, the machine reports the terminal's own title, and the tab shows the prompt's.
	open := NewApp(state.NewStore(nil), nil, "")
	open.activeMachineID = machine
	open.localHookTitles = map[string]string{handle: "Fix the sidebar"}
	open.hostTabSnapshots = map[string]hostTabSnapshot{wt: {snap: &orcarpc.SessionTabsSnapshot{Worktree: wt, Tabs: []orcarpc.SessionTabItem{{
		ID: "tab", Type: "terminal", Terminal: handle, Title: "Terminal's own title", LaunchAgent: "claude",
		AgentStatus: &orcarpc.SessionTabAgentStatus{State: "working", StateStartedAt: 10_000},
	}}}}}
	// Left for another machine, its catalog carries the tab's title.
	left := NewApp(state.NewStore(nil), nil, "")
	left.inactiveTabTitles = map[string]map[string]string{machine: {handle: "Fix the sidebar"}}

	if shown, away := title(open, catalog(true, "Terminal's own title")), title(left, catalog(false, "Fix the sidebar")); shown != "Fix the sidebar" || away != shown {
		t.Fatalf("thread title = %q while its machine is open, %q after another opens; want the tab's title both times", shown, away)
	}
}
