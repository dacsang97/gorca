package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func renderBotsPhase7(t *testing.T, s *bots.State, cb bots.Callbacks) (*ui.Tester, func() string) {
	t.Helper()
	if cb.Palette.BgPanel == (theme.Palette{}).BgPanel {
		cb.Palette = theme.Dark
	}
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1280, 6000)
	return tester, func() string { return strings.Join(tester.Texts(), "\n") }
}

func phase7BotsState() *bots.State {
	s := bots.NewState()
	s.SetBots([]bots.Bot{
		{ID: "b1", Name: "Alpha", Agent: "claude", PermissionMode: "default", HostID: "local", ItemsStale: "7"},
		{ID: "b2", Name: "Beta", Agent: "codex", PermissionMode: "default", HostID: "local"},
		{ID: "b3", Name: "Remote", Agent: "claude", HostID: "other-host"},
	})
	s.SelectedID = "b1"
	s.Details = map[string]*bots.Detail{
		"b1": {Loaded: map[string]bool{}},
		"b2": {Loaded: map[string]bool{}},
		"b3": {Loaded: map[string]bool{}},
	}
	return s
}

func TestItemsTabGroupsStatusesAndOwnerActions(t *testing.T) {
	s := phase7BotsState()
	now := time.Now()
	s.Details["b1"].Items = []bots.Item{
		{Number: 1, Title: "Ship 1.2", Status: "needs_you", DoneMeans: "1.2 is on the store", Version: 3, QuestionEvent: 9,
			Questions: []bots.Question{{Text: "Retry or rewrite?", Options: []string{"Retry", "Rewrite"}, Recommended: 2}},
			Links:     []bots.ItemLink{{Kind: "worktree", Ref: "wt_1"}, {Kind: "automation", Ref: "a1"}}},
		{Number: 2, Title: "Working job", Status: "working"},
		{Number: 3, Title: "Planned but old", Status: "planned", Stale: true},
		{Number: 4, Title: "Wait on review", Status: "waiting", WaitingOn: "Dana's review"},
		{Number: 5, Title: "Closed done", Status: "done"},
		{Number: 6, Title: "Closed canceled", Status: "canceled"},
	}
	s.Details["b1"].UpNext = &bots.UpNext{
		State: bots.UpNextState{LastLookedAt: now.Add(-time.Hour).UnixMilli(), SeenAt: now.Add(-2 * time.Hour).UnixMilli()},
		Items: []bots.Suggestion{{ID: "s1", Title: "Review PR #12", Why: "It waits on you.", Ask: "Review PR #12", Source: "github", CreatedAt: now.UnixMilli()}},
	}
	s.Details["b1"].UpNextUnseen = 1
	s.Tab = bots.TabItems

	var got []string
	cb := bots.Callbacks{
		Palette:             theme.Dark,
		OnAnswer:            func(_ bots.Bot, it bots.Item, ask int, opt string) { got = append(got, "answer:"+opt) },
		OnItemAnswerFree:    func(_ bots.Bot, it bots.Item, ask int, text string) { got = append(got, "free:"+text) },
		OnItemComment:       func(_ bots.Bot, it bots.Item, text string) { got = append(got, "comment:"+text) },
		OnItemStatus:        func(_ bots.Bot, it bots.Item, status string) { got = append(got, "status:"+status) },
		OnItemSnooze:        func(_ bots.Bot, it bots.Item, until int64) { got = append(got, "snooze") },
		OnItemReassign:      func(_ bots.Bot, it bots.Item, to string) { got = append(got, "reassign:"+to) },
		OnItemLink:          func(_ bots.Bot, it bots.Item, ref string) { got = append(got, "link:"+ref) },
		OnItemOpenLink:      func(_ bots.Bot, it bots.Item, l bots.ItemLink) { got = append(got, "open:"+l.Kind+"="+l.Ref) },
		OnLookNow:           func(_ bots.Bot) { got = append(got, "look-now") },
		OnSuggestionStart:   func(_ bots.Bot, sug bots.Suggestion) { got = append(got, "start:"+sug.ID) },
		OnSuggestionDismiss: func(_ bots.Bot, sug bots.Suggestion) { got = append(got, "dismiss:"+sug.ID) },
		OnUpNextSeen:        func(_ bots.Bot) { got = append(got, "seen") },
	}
	tester, texts := renderBotsPhase7(t, s, cb)
	tester.Frame()
	all := texts()
	for _, want := range []string{
		"Needs you", "In progress", "Planned", "Waiting", "Done", "Canceled",
		"Ship 1.2", "Working job", "Planned but old", "Stale", "Wait on review", "Waiting on: Dana's review",
		"Done means: 1.2 is on the store", "Retry or rewrite?", "Rewrite (recommended)",
		"Up next", "1 new", "Review PR #12", "It waits on you.", "Look now", "Mark seen", "Start", "Dismiss",
		"Mark done", "Cancel item", "Snooze 1 day", "Reassign to Beta",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("items tab missing %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "Reassign to Remote") {
		t.Fatalf("reassign offered a bot on another host:\n%s", all)
	}
	if len(got) != 0 {
		t.Fatalf("render fired callbacks: %v", got)
	}
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("Click(%s): %v", label, err)
		}
		tester.Frame()
	}
	click("Rewrite (recommended)")
	click("Mark done")
	click("Cancel item")
	click("Snooze 1 day")
	click("Reassign to Beta")
	click("Look now")
	click("Mark seen")
	click("Start")
	click("Dismiss")
	_ = click
	// Pre-filled drafts drive free-text answer, comment and link.
	s.ItemAnswerDraft = map[string]string{"free-b1-1-0": "Do the rewrite"}
	s.ItemCommentDraft = map[string]string{"comment-b1-1": "On it"}
	s.ItemLinkDraft = map[string]string{"link-b1-1": "automation:a1"}
	tester.Frame()
	click("Send answer")
	click("Comment")
	click("Link")
	// Link chips open their target.
	click("worktree:wt_1")
	want := []string{
		"answer:Rewrite", "status:done", "status:canceled", "snooze", "reassign:b2",
		"look-now", "seen", "start:s1", "dismiss:s1",
		"free:Do the rewrite", "comment:On it", "link:automation:a1", "open:worktree=wt_1",
	}
	for _, w := range want {
		found := false
		for _, g := range got {
			if g == w {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing callback %q; got %v", w, got)
		}
	}
	_ = time.Now
}
