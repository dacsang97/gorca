package shell

import (
	"context"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestSidebarSelectionFollowsVisibleContentAndReturnsToSameThread(t *testing.T) {
	for _, kind := range []splittree.TabKind{splittree.TabTerminal, splittree.TabChat} {
		t.Run(string(kind), func(t *testing.T) {
			const wt, title = "project::/primary", "Current task"
			app := sampleBotsApp(t)
			app.activeSection = apprail.SectionWorkspaces
			app.settings.ShowAppRail = false
			ag := state.AgentItem{ID: "agent", WorktreeID: wt, Name: title, Provider: "claude", Status: "working", StateSince: time.Unix(10, 0)}
			tab := splittree.Tab{Kind: kind, WorktreeID: wt, Title: title, Agent: ag.Provider}
			hostTab := orcarpc.SessionTabItem{ID: "target", Title: title}
			spaces := []state.Worktree{{ID: wt, RepoID: "project", Name: "Primary", Branch: "main", IsMain: true}}
			projectRow := "Orbit"
			if kind == splittree.TabTerminal {
				ag.TerminalHandle, tab.TerminalHandle = "term-current", "term-current"
				hostTab.Type, hostTab.Terminal, hostTab.LaunchAgent = "terminal", ag.TerminalHandle, ag.Provider
			} else {
				ag.SessionID, tab.SessionID = "chat-current", "chat-current"
				hostTab.Type, hostTab.SessionID, hostTab.Agent = "agent-session", ag.SessionID, ag.Provider
				app.Chats[ag.SessionID] = chatpane.NewSessionState(ag.SessionID, wt, ag.Provider)
				// Exercise both a single-space project header and a multi-space workspace card.
				spaces = append(spaces, state.Worktree{ID: "project::/secondary", RepoID: "project", Name: "Secondary", Branch: "feature"})
				projectRow = "Primary"
			}
			snap := orcarpc.SessionTabsSnapshot{Worktree: wt, ActiveTabID: hostTab.ID, Tabs: []orcarpc.SessionTabItem{hostTab}}
			cl := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
				switch req.Method {
				case "session.tabs.list":
					return snap, nil
				case "session.tabs.activate", "worktree.activate", "terminal.focus":
					return map[string]any{}, nil
				default:
					return nil, &orcarpc.RPCError{Code: "method_not_found", Message: "not part of sidebar navigation"}
				}
			})
			t.Cleanup(func() { _ = cl.Close() })
			app.client = cl
			app.threads.history = map[string]threadHistory{"": {next: time.Now().Add(time.Hour)}}
			app.Store.Enqueue(state.Event{Kind: state.EventProjectsReplaced, Projects: []state.Project{{ID: "project", Name: "Orbit", HostKind: "local"}}})
			app.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: spaces})
			app.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: wt})
			app.Store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: []state.AgentItem{ag}})
			app.Store.Drain()
			app.Layout.SwitchWorkspace(wt)
			app.Layout.OpenOrFocusTab(tab, nil)
			app.SetTerminalAdapter(TerminalAdapter{Render: func(handle string, _ TerminalViewProps) {
				ui.Text("Terminal content: " + handle)
			}})
			posted := make(chan func(), 64)
			app.PostUI = func(fn func()) { posted <- fn }
			tester := newAppTester(app, func() { app.renderMain(theme.Dark) }, 1200, 900)
			defer tester.Close()
			tester.Frame()
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatalf("click %q: %v; visible: %v", label, err, tester.Texts())
				}
				tester.Frame()
			}
			selected := func(label string, want bool) {
				t.Helper()
				row, ok := tester.AccessByRole(ui.RoleButton, label)
				chosen := row.Checked || row.Selected
				if !ok || row.Offscreen || chosen != want {
					t.Fatalf("%q selected=%v, want %v; accessible=%+v found=%v", label, chosen, want, row, ok)
				}
			}
			threadRow := "Open thread: " + title
			openBot := func() {
				t.Helper()
				click("Alpha")
				if app.currentSection() != apprail.SectionBots || !tester.HasText("Bot Home") {
					t.Fatalf("bot page did not open: %v", tester.Texts())
				}
				selected(projectRow, false)
				selected(threadRow, false)
			}
			workspaceShown := func() {
				t.Helper()
				if app.currentSection() != apprail.SectionWorkspaces || tester.HasText("Bot Home") {
					t.Fatalf("workspace remained behind Bots: %v", tester.Texts())
				}
				if handle, session := app.activeTabIdentity(); handle != ag.TerminalHandle || session != ag.SessionID {
					t.Fatalf("return changed the selected content: terminal=%q session=%q", handle, session)
				}
				if pane := app.Layout.FindPane(app.Layout.FocusedPaneID); pane == nil || len(pane.Tabs) != 1 {
					t.Fatalf("return duplicated the existing tab: %+v", pane)
				}
				if kind == splittree.TabTerminal && !tester.HasText("Terminal content: "+ag.TerminalHandle) {
					t.Fatal("the selected terminal was not rendered")
				}
			}
			selected(projectRow, true)
			selected(threadRow, true)
			openBot()
			click(threadRow)
			deadline := time.NewTimer(5 * time.Second)
			defer deadline.Stop()
			for app.currentSection() != apprail.SectionWorkspaces {
				select {
				case fn := <-posted:
					fn()
					tester.Frame()
				case <-deadline.C:
					t.Fatal("one click did not return to the already selected thread")
				}
			}
			tester.Frame()
			workspaceShown()
			selected(projectRow, true)
			selected(threadRow, true)

			openBot()
			click(projectRow)
			workspaceShown()
			selected(projectRow, true)
			selected(threadRow, true)

			// Activity shares the workspace identity, not the bot's visible surface.
			openBot()
			click("View activity")
			selected(title, false)
			click(title)
			workspaceShown()
			selected(title, true)

			app.Sidebar.Activity = false
			app.setSidebarCollapsed(true)
			tester.Frame()
			selected("Orbit", true)
			app.SetActiveSection(apprail.SectionBots)
			tester.Frame()
			selected("Orbit", false)
			click("Orbit")
			workspaceShown()
			selected("Orbit", true)
			tester.checkRetained(t)
		})
	}
}

func TestThreadNavigationFromBotsPreservesMachineTarget(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		name := "chat"
		if terminal {
			name = "terminal"
		}
		t.Run(name, func(t *testing.T) {
			const wt = "project::/remote"
			app := sampleBotsApp(t)
			app.Layout.SwitchWorkspace("local")
			app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: "local-terminal"}, nil)
			ag := state.AgentItem{MachineID: "studio", WorktreeID: wt, Provider: "claude", SessionID: "remote-chat"}
			if terminal {
				ag.TerminalHandle, ag.SessionID = "remote-terminal", ""
			} else {
				cl := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
					if req.Method == "session.tabs.list" {
						return orcarpc.SessionTabsSnapshot{Worktree: wt, Tabs: []orcarpc.SessionTabItem{{ID: "remote-tab", Type: "agent-session", SessionID: ag.SessionID}}}, nil
					}
					return nil, &orcarpc.RPCError{Code: "unexpected_call", Message: req.Method}
				})
				t.Cleanup(func() { _ = cl.Close() })
				app.ConnectMachine = func(_ context.Context, machine string) (*orcarpc.Client, error) {
					if machine != ag.MachineID {
						t.Errorf("connected to %q, want %q", machine, ag.MachineID)
					}
					return cl, nil
				}
			}
			posted := make(chan func(), 4)
			app.PostUI = func(fn func()) { posted <- fn }
			var request MachineActivation
			app.OnActivateMachine = func(r MachineActivation) {
				if app.currentSection() != apprail.SectionWorkspaces {
					t.Error("machine navigation left Bots visible")
				}
				request = r
			}
			app.sidebarCallbacks(theme.Dark).OnOpenThread(sidebar.Thread{Agent: ag})
			if !terminal {
				select {
				case fn := <-posted:
					fn()
				case <-time.After(5 * time.Second):
					t.Fatal("remote chat resolution did not complete")
				}
			}
			if request.MachineID != ag.MachineID || request.SpaceID != wt || request.Agent == nil || request.Agent.TerminalHandle != ag.TerminalHandle || request.Agent.SessionID != ag.SessionID {
				t.Fatalf("thread selected the wrong machine or content: %+v", request)
			}
			if !terminal && request.Agent.ChatTabID != "remote-tab" {
				t.Fatalf("resolved host chat identity was lost: %+v", request.Agent)
			}
			if handle, _ := app.activeTabIdentity(); handle != "local-terminal" {
				t.Fatalf("remote content was selected before the machine connected: %q", handle)
			}
		})
	}
}
