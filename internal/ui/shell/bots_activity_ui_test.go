package shell

import (
	"context"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestParseActivityAndWorkRows(t *testing.T) {
	act := bots.ParseActivity(map[string]any{
		"handedAgents":    []any{map[string]any{"paneKey": "pane:1", "title": "Handed helper", "agent": "claude", "worktreeId": "wt_h"}},
		"recordedWorkers": []any{map[string]any{"dispatchId": "d1", "title": "Recorded worker", "status": "running", "branch": "b1"}},
		"handedWorktrees": []any{map[string]any{"worktreeId": "wt_x", "name": "Handed tree", "state": "active"}},
		"workers":         []any{map[string]any{"id": "w1", "title": "Generic worker", "state": "done"}},
		"waits":           []any{map[string]any{"automationId": "a1", "automationName": "Morning brief"}},
	})
	if len(act.HandedAgents) != 1 || act.HandedAgents[0].Title != "Handed helper" || act.HandedAgents[0].WorktreeID != "wt_h" {
		t.Fatalf("handed agents: %+v", act.HandedAgents)
	}
	if len(act.RecordedWorkers) != 1 || act.RecordedWorkers[0].ID != "d1" || act.RecordedWorkers[0].Branch != "b1" {
		t.Fatalf("recorded workers: %+v", act.RecordedWorkers)
	}
	if len(act.HandedWorktrees) != 1 || act.HandedWorktrees[0].Title != "Handed tree" {
		t.Fatalf("handed worktrees: %+v", act.HandedWorktrees)
	}
	if len(act.Workers) != 1 || len(act.Waits) != 1 || act.Waits[0].Title != "Morning brief" {
		t.Fatalf("generic lists: %+v", act)
	}

	rows := bots.ParseWorkRows(map[string]any{
		"work": []any{map[string]any{
			"dispatchId": "d1", "chatId": "c1", "status": "open", "workerStatus": "running",
			"worktreeId": "wt_1", "taskId": "Task 7", "branch": "feat/x", "createdAt": 12,
			"pr": map[string]any{"url": "https://github.com/o/r/pull/3"},
		}},
	})
	if len(rows) != 1 || rows[0].DispatchID != "d1" || rows[0].TitleOr() != "Task 7" || rows[0].PR != "https://github.com/o/r/pull/3" || rows[0].WorktreeID != "wt_1" {
		t.Fatalf("work rows: %+v", rows)
	}
}

func TestWorkersAndActivityPanelsRenderAndOpenWorkspace(t *testing.T) {
	s := chatBotState(t)
	s.Tab = bots.TabChats
	p6 := s.Phase6()
	p6.Activity = bots.ParseActivity(map[string]any{
		"handedAgents":    []any{map[string]any{"paneKey": "pane:1", "title": "Handed helper", "agent": "claude", "worktreeId": "wt_hand"}},
		"recordedWorkers": []any{map[string]any{"dispatchId": "d1", "title": "Recorded worker", "status": "running", "branch": "b1", "worktreeId": "wt_rec"}},
		"handedWorktrees": []any{map[string]any{"worktreeId": "wt_handtree", "name": "Handed tree", "state": "active"}},
		"waits":           []any{map[string]any{"automationId": "a1", "automationName": "Morning brief"}},
	})
	p6.WorkRows = bots.ParseWorkRows(map[string]any{
		"work": []any{map[string]any{
			"dispatchId": "d9", "chatId": "c1", "status": "open", "workerStatus": "running",
			"worktreeId": "wt_work", "taskId": "Task 7", "branch": "feat/x",
			"pr": map[string]any{"url": "https://github.com/o/r/pull/3"},
		}},
	})
	var loaded []string
	var opened []string
	cb := bots.Callbacks{
		Palette:        theme.Dark,
		OnLoadActivity: func(b bots.Bot) { loaded = append(loaded, b.ID) },
		OnOpenWorktree: func(wt string) { opened = append(opened, wt) },
	}
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1280, 5000)
	texts := func() string { return strings.Join(tester.Texts(), "\n") }
	tester.Frame()
	got := texts()
	for _, want := range []string{
		"Activity", "Handed agents", "Recorded workers", "Handed worktrees",
		"Handed helper", "Recorded worker", "Handed tree", "Morning brief",
		"Task 7", "https://github.com/o/r/pull/3", "Refresh activity",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("activity/workers panel missing %q:\n%s", want, got)
		}
	}
	// Rendering never loads or opens anything.
	if len(loaded)+len(opened) != 0 {
		t.Fatalf("callbacks fired during render: loaded=%v opened=%v", loaded, opened)
	}
	if err := tester.Click("Refresh activity"); err != nil {
		t.Fatalf("Click(Refresh activity): %v", err)
	}
	tester.Frame()
	if len(loaded) != 1 || loaded[0] != "b1" {
		t.Fatalf("activity loads: %v", loaded)
	}
	if err := tester.Click("Handed helper"); err != nil {
		t.Fatalf("Click(Handed helper): %v", err)
	}
	tester.Frame()
	if len(opened) != 1 || opened[0] != "wt_hand" {
		t.Fatalf("opened worktrees: %v", opened)
	}
	// Clicking a tree worker row opens the worker workspace through the shell callback too.
	if err := tester.Click("Unfold Release notes"); err != nil {
		t.Fatalf("Click(Unfold Release notes): %v", err)
	}
	tester.Frame()
	var workerOpened []string
	cb.OnOpenWorker = func(_ bots.Bot, _ bots.ChatTreeChat, w bots.ChatTreeWorker) {
		workerOpened = append(workerOpened, w.WorktreeID)
	}
	tester2 := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1280, 900)
	tester2.Frame()
	if err := tester2.Click("Fix flaky test"); err != nil {
		t.Fatalf("Click(worker row): %v", err)
	}
	tester2.Frame()
	if len(workerOpened) != 1 || workerOpened[0] != "wt_w" {
		t.Fatalf("worker opens: %v", workerOpened)
	}
}

// The shell's activity loader fills Activity and WorkRows from bots.activity and bots.work.list.
func TestActivityLoaderFillsState(t *testing.T) {
	client := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "bots.activity":
			return map[string]any{
				"handedAgents": []any{map[string]any{"paneKey": "p", "title": "Handed helper", "worktreeId": "wt_h"}},
				"workers":      []any{}, "inProgress": []any{}, "completed": []any{}, "automations": []any{}, "waits": []any{},
			}, nil
		case "bots.work.list":
			return map[string]any{"work": []any{map[string]any{
				"dispatchId": "d1", "taskId": "Task 1", "workerStatus": "running", "worktreeId": "wt_1",
			}}}, nil
		}
		return nil, &orcarpc.RPCError{Code: "method_not_found", Message: req.Method}
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = client
	app.botsMeta.enabled.Store(true)
	app.Bots.SetBots([]bots.Bot{{ID: "b1", Name: "Alpha", HostID: "local"}})
	cb := app.botsCallbacks(theme.Dark, true)
	cb.OnLoadActivity(bots.Bot{ID: "b1", Name: "Alpha"})
	waitState(t, func() bool {
		return len(app.Bots.Phase6().WorkRows) == 1 && len(app.Bots.Phase6().Activity.HandedAgents) == 1
	})
	if app.Bots.Phase6().ActivityE != "" || app.Bots.Phase6().WorkErr != "" {
		t.Fatalf("activity errors: %q %q", app.Bots.Phase6().ActivityE, app.Bots.Phase6().WorkErr)
	}
}
