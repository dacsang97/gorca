package sidebar

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestInboxListsOnlyAsksAndFinishedTurnsUnreadFirst(t *testing.T) {
	at := func(min int) time.Time { return time.Unix(int64(min)*60, 0) }
	agents := []*state.AgentItem{
		{ID: "running", RolledUrgency: state.UrgencyWorking, StateSince: at(9)},
		{ID: "idle", RolledUrgency: state.UrgencyIdle, StateSince: at(8)},
		{ID: "read-new", RolledUrgency: state.UrgencyDone, StateSince: at(7)},
		{ID: "unread-old", RolledUrgency: state.UrgencyDone, Unread: true, StateSince: at(1)},
		{ID: "ask", RolledUrgency: state.UrgencyBlocked, StateSince: at(2)},
		{ID: "cleared", RolledUrgency: state.UrgencyDone, StateSince: at(3)},
		{ID: "failed", Status: "failed", RolledUrgency: state.UrgencyIdle, StateSince: at(4)},
	}
	cleared := map[string]int64{"cleared": at(3).UnixMilli(), "ask": at(5).UnixMilli()}
	entries := inboxEntries(agents, cleared, nil)
	ranks := orderInbox(nil, entries)
	var got []string
	for _, e := range entries {
		got = append(got, e.key)
	}
	want := []string{"ask", "unread-old", "read-new", "failed"}
	if len(got) != len(want) {
		t.Fatalf("inbox rows %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("inbox rows %v, want %v", got, want)
		}
	}
	// Reading a row leaves it where it was listed; new activity ranks it again.
	agents[3].Unread = false
	entries = inboxEntries(agents, cleared, nil)
	orderInbox(ranks, entries)
	if entries[1].key != "unread-old" {
		t.Fatalf("a row moved when it was read: %+v", entries)
	}
	// A cleared row comes back once its agent finishes another turn.
	agents[5].StateSince = at(10)
	if entries = inboxEntries(agents, cleared, nil); len(entries) != 5 {
		t.Fatalf("a cleared agent's next turn stayed hidden: %+v", entries)
	}
}

func TestInboxClearsARowWithoutClosingItsAgent(t *testing.T) {
	s := NewState()
	s.SetActivity(true)
	agents := []*state.AgentItem{
		{ID: "bot-done", SessionID: "s1", WorktreeID: "folder:bot", Name: "Bot finished turn", RolledUrgency: state.UrgencyDone, StateSince: time.Now()},
		{ID: "bot-ask", SessionID: "s2", WorktreeID: "folder:bot", Name: "Pick a region", RolledUrgency: state.UrgencyBlocked, StateSince: time.Now()},
		{ID: "remote-bot-idle", MachineID: "mini", SessionID: "s3", WorktreeID: "folder:bot", Name: "Remote bot chat"},
		{ID: "done", SessionID: "s4", WorktreeID: "root", WorktreeName: "main", Name: "Ship the fix", RolledUrgency: state.UrgencyDone, Unread: true, StateSince: time.Now()},
	}
	var closed, read []string
	saved := 0
	cb := Callbacks{
		Palette: theme.Dark, RailVisible: rx.Const(true),
		BotHomes: rx.Const(map[string]bool{"folder:bot": true, BotHomeKey("mini", "folder:bot"): true}),
		BotOf: func(machineID, worktreeID string) *BotMark {
			if worktreeID == "folder:bot" {
				return &BotMark{Name: "Samwise"}
			}
			return nil
		},
		OnCloseAgent:         func(a *state.AgentItem) { closed = append(closed, a.ID) },
		OnSetAgentUnread:     func(a *state.AgentItem, unread bool) { read = append(read, a.ID) },
		OnPreferencesChanged: func() { saved++ },
	}
	cb.Machines = rx.Const([]MachineCatalog{
		{Name: "This computer", Active: true, Agents: []*state.AgentItem{agents[0], agents[1], agents[3]}, Spaces: []state.Worktree{{ID: "root"}, {ID: "folder:bot"}}},
		{ID: "mini", Name: "Mac Mini", Agents: agents[2:3], Spaces: []state.Worktree{{ID: "folder:bot"}}},
	})
	tester := newTester(t, func() { Render(s, nil, cb) }, 280, 600)
	tester.Frame()
	// A bot's finished turn and its idle chats, on any machine, are the bot's own work.
	for _, hidden := range []string{"Bot finished turn", "Remote bot chat", "Idle", "Close agent"} {
		if tester.HasText(hidden) {
			t.Fatalf("the inbox shows %q: %v", hidden, tester.Texts())
		}
	}
	// What a bot asks is listed under the bot's name, where its task is the context.
	for _, shown := range []string{"Samwise", "Needs you · Pick a region", "To do", "Ship the fix", "Done · main"} {
		if !tester.HasText(shown) {
			t.Fatalf("the inbox misses %q: %v", shown, tester.Texts())
		}
	}
	if err := tester.Hover("Ship the fix"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Clear"); err != nil {
		t.Fatal(err, tester.Texts())
	}
	tester.Frame()
	if tester.HasText("Ship the fix") || len(closed) != 0 || len(read) != 1 || read[0] != "done" || saved == 0 || len(s.ActivityCleared) != 1 {
		t.Fatalf("clear: closed=%v read=%v saved=%d cleared=%v texts=%v", closed, read, saved, s.ActivityCleared, tester.Texts())
	}
	// A mark outlives a machine that is away or whose agents are not read yet; it goes once its
	// own machine lists agents without it.
	s.ActivityCleared[state.AgentAttentionKey("mini", "", "s9", "")] = 1
	other := []*state.AgentItem{{ID: "other", SessionID: "other"}}
	for _, kept := range [][]MachineCatalog{
		{{Active: true}, {ID: "mini", Status: "Offline", Agents: other}},
		{{Active: true}, {ID: "mini"}},
	} {
		if s.PruneActivityCleared(kept) || len(s.ActivityCleared) != 2 {
			t.Fatalf("a cleared mark was dropped without its machine's agents: %v", s.ActivityCleared)
		}
	}
	if !s.PruneActivityCleared([]MachineCatalog{{Active: true, Agents: other}, {ID: "mini", Status: "Unavailable"}}) || len(s.ActivityCleared) != 1 {
		t.Fatalf("this computer's stale mark: %v", s.ActivityCleared)
	}
	if !s.PruneActivityCleared([]MachineCatalog{{Active: true}, {ID: "mini", Agents: other}}) || len(s.ActivityCleared) != 0 {
		t.Fatalf("the remote machine's stale mark: %v", s.ActivityCleared)
	}
}
