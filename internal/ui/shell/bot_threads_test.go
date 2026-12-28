package shell

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestBotWorkerThreadsDeduplicatePhantomTerminalsAndJumpToBotsSection(t *testing.T) {
	app := sampleBotsApp(t)
	app.activeSection = apprail.SectionWorkspaces

	const projectWT = "repo-cozy::/Users/evan1/Documents/Code/cozy-sort"
	const sideChatID = "sess_alpha_side"
	const workerSID = "sess_worker_1"
	const synthHandle = "term_0c2fb50373184766"

	var idle atomic.Bool
	// Simulate off-screen loadBotChats populating both Chats and Work from bots.chatTree.
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "bots.chats":
			return map[string]any{"chats": []any{
				map[string]any{"id": "sess_alpha", "home": true, "status": "idle", "updatedAt": 10},
				map[string]any{"id": sideChatID, "title": "Release plan", "status": "idle", "updatedAt": 20},
			}}, nil
		case "bots.chatTree":
			return map[string]any{"chats": []any{
				map[string]any{
					"chatId": "sess_alpha",
					"live":   "idle",
					"running": []any{
						map[string]any{
							"dispatchId": "ctx_w1",
							"title":      "Audit cozy-sort",
							"state":      "running",
							"idle":       idle.Load(),
							"sessionId":  workerSID,
							"terminal":   synthHandle,
							"worktreeId": projectWT,
							"agent":      "claude",
						},
					},
				},
			}}, nil
		}
		return nil, &orcarpc.RPCError{Code: "unexpected_call", Message: req.Method}
	})
	t.Cleanup(func() { _ = app.client.Close() })

	queued := make(chan func(), 16)
	app.PostUI = func(fn func()) { queued <- fn }
	load := func() []bots.Work {
		t.Helper()
		app.loadBotChats("", "b1")
		select {
		case fn := <-queued:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("loadBotChats did not post UI update")
		}
		return app.Bots.Detail("b1").Work
	}
	work := load()
	if len(work) != 1 || work[0].SessionID != workerSID || work[0].Terminal != synthHandle || work[0].WorkerStatus != "running" {
		t.Fatalf("off-screen loadBotChats did not populate worker identity: %+v", work)
	}
	// Its agent ends its turn on a dispatch that stays open.
	idle.Store(true)
	if work = load(); len(work) != 1 || work[0].WorkerStatus != "idle" {
		t.Fatalf("a worker at rest still reads as working: %+v", work)
	}

	// 1. Phantom terminal row from an un-updated remote/server worktree.ps merges into the structured worker session.
	machines := []sidebar.MachineCatalog{{
		ID:     "",
		Name:   "This computer",
		Active: true,
		Spaces: []state.Worktree{{ID: projectWT, Name: "cozy-sort"}},
		Agents: []*state.AgentItem{
			{ID: workerSID, SessionID: workerSID, WorktreeID: projectWT, Provider: "claude", Urgency: state.UrgencyWorking},
			{ID: synthHandle, TerminalHandle: synthHandle, WorktreeID: projectWT, Provider: "claude", Urgency: state.UrgencyWorking},
		},
	}}
	threads, _ := app.loadThreads(machines)
	if len(threads) != 1 || threads[0].Agent.SessionID != workerSID || threads[0].Agent.TerminalHandle != "" {
		t.Fatalf("expected single deduplicated structured worker thread, got %+v", threads)
	}
	if threads[0].Agent.Name != "Audit cozy-sort" {
		t.Fatalf("expected worker title on thread row, got %q", threads[0].Agent.Name)
	}

	cb := app.sidebarCallbacks(theme.Dark)

	// 2. Clicking the structured worker thread opens SectionBots on Alpha with ChatID = workerSID.
	cb.OnOpenThread(threads[0])
	if app.currentSection() != apprail.SectionBots || app.Bots.SelectedID != "b1" || app.Bots.ChatID != workerSID {
		t.Fatalf("worker thread click routed to section=%v bot=%q chat=%q", app.currentSection(), app.Bots.SelectedID, app.Bots.ChatID)
	}

	// 3. Clicking a phantom terminal handle directly in Activity (OnJumpToAgent) ALSO routes to SectionBots!
	app.SetActiveSection(apprail.SectionWorkspaces)
	app.Bots.ChatID = ""
	cb.OnJumpToAgent(&state.AgentItem{ID: synthHandle, TerminalHandle: synthHandle, WorktreeID: projectWT, Provider: "claude"})
	if app.currentSection() != apprail.SectionBots || app.Bots.SelectedID != "b1" || app.Bots.ChatID != workerSID {
		t.Fatalf("phantom worker terminal jump routed to section=%v bot=%q chat=%q", app.currentSection(), app.Bots.SelectedID, app.Bots.ChatID)
	}

	// 4. Clicking a bot side chat thread routes to SectionBots on that side chat.
	app.SetActiveSection(apprail.SectionWorkspaces)
	cb.OnOpenThread(sidebar.Thread{Agent: state.AgentItem{ID: sideChatID, SessionID: sideChatID, WorktreeID: "folder:ws1", Provider: "claude"}})
	if app.currentSection() != apprail.SectionBots || app.Bots.SelectedID != "b1" || app.Bots.ChatID != sideChatID {
		t.Fatalf("side chat thread click routed to section=%v bot=%q chat=%q", app.currentSection(), app.Bots.SelectedID, app.Bots.ChatID)
	}
	_ = bots.TabChat
}
