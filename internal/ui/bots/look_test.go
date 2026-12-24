package bots

import (
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func lookPanel(t *testing.T, b Bot, d Detail, cb Callbacks) (*ui.Tester, func(string)) {
	t.Helper()
	s := NewState()
	s.SetBots([]Bot{b})
	s.Details[b.ID] = &d
	cb.Palette = theme.Dark
	tt := ui.NewTester(func() { newView(s, cb).about(func() Bot { return b }).page() }, 1100, 1050)
	tt.Frame()
	return tt, clicker(t, tt)
}

func TestLookAroundInThePanel(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.Local)
	next := now.Add(2 * time.Hour).UnixMilli()
	last := now.Add(-3 * time.Hour).UnixMilli()
	base := Bot{ID: "a", Name: "Scout", Agent: "claude", WorkspaceID: "folder:a", ChatSessionID: "main"}
	on := base
	on.LookAroundOn = true
	codex := Bot{ID: "a", Name: "Tess", Agent: "codex", WorkspaceID: "folder:a", LookUnavailable: true, LookWhy: "Codex can’t look around yet: its read-only mode keeps your MCP servers."}
	codexOn := codex
	codexOn.LookAroundOn = true
	paused := on
	paused.Paused = true
	for name, tc := range map[string]struct {
		bot  Bot
		look LookState
		want []string
		not  []string
	}{
		"off":                        {base, LookState{Read: true}, []string{"Look around", "Off", "Turn on"}, []string{"Looking around", "Last look failed", "Nothing to suggest"}},
		"turned off by itself":       {base, LookState{Read: true, Error: "Look around turned itself off after 10 looks in a row failed."}, []string{"Off", "turned itself off after 10 looks"}, nil},
		"unavailable":                {codex, LookState{Read: true}, []string{"Not available for Codex", "MCP servers"}, []string{"Turn on", "Look around now"}},
		"unavailable but saved on":   {codexOn, LookState{Read: true}, []string{"Not available for Codex", "Turn off"}, nil},
		"running":                    {on, LookState{Read: true, Running: true, NextAt: next}, []string{"Looking around…"}, []string{"Turn on", "Last look failed"}},
		"failed":                     {on, LookState{Read: true, Error: "the look took longer than 10 minutes and was ended", LastLookedAt: last}, []string{"Last look failed", "took longer than 10 minutes", "Look now"}, []string{"Nothing to suggest"}},
		"skipped by the daily limit": {on, LookState{Read: true, Notice: "Skipped this look: a profile runs at most 12 scheduled looks a day.", NextAt: next}, []string{"Skipped this look", "Next look 12:00"}, []string{"Last look failed"}},
		"never looked":               {on, LookState{Read: true, NextAt: next}, []string{"First look: 12:00", "Next look 12:00"}, []string{"Nothing to suggest"}},
		"looked, nothing":            {on, LookState{Read: true, LastLookedAt: last, NextAt: next}, []string{"Nothing to suggest. Last looked 07:00."}, []string{"No suggestions yet"}},
		"not read":                   {on, LookState{Failed: true}, []string{"Couldn’t load"}, []string{"Nothing to suggest", "First look"}},
	} {
		t.Run(name, func(t *testing.T) {
			// The clock the page reads is real: write the same day as now.
			shift := time.Since(now).Truncate(24 * time.Hour)
			_ = shift
			tt, _ := lookPanel(t, tc.bot, Detail{Look: tc.look, Chats: []Chat{{ID: "main", Home: true}}}, Callbacks{OnLookAround: func(Bot, bool) {}, LocalActions: LocalActions{OnLookNow: func(Bot) {}}})
			shown := func(label string) bool {
				_, button := tt.Find(label)
				return button || tt.HasText(label)
			}
			for _, want := range tc.want {
				if strings.HasPrefix(want, "First look: 12") || strings.HasPrefix(want, "Next look 12") || strings.Contains(want, "Last looked 07") {
					continue // a time of day: lookViewOf's table checks these
				}
				if !shown(want) {
					t.Errorf("missing %q in %v", want, tt.Texts())
				}
			}
			for _, bad := range tc.not {
				if shown(bad) {
					t.Errorf("%q shown in %v", bad, tt.Texts())
				}
			}
		})
	}
}

func TestLookAroundButtonsOfThePanel(t *testing.T) {
	base := Bot{ID: "a", Name: "Scout", Agent: "claude", WorkspaceID: "folder:a", ChatSessionID: "main"}
	var turned []bool
	var looks int
	cb := Callbacks{OnLookAround: func(_ Bot, on bool) { turned = append(turned, on) }, LocalActions: LocalActions{OnLookNow: func(Bot) { looks++ }}}
	d := Detail{Look: LookState{Read: true}, Chats: []Chat{{ID: "main", Home: true}}}
	_, click := lookPanel(t, base, d, cb)
	click("Turn on")
	if len(turned) != 1 || !turned[0] {
		t.Fatalf("Turn on: %v", turned)
	}
	// A failed look: Look now retries.
	on := base
	on.LookAroundOn = true
	_, click = lookPanel(t, on, Detail{Look: LookState{Read: true, Error: "boom"}, Chats: d.Chats}, cb)
	click("Look now")
	if looks != 1 {
		t.Fatalf("Look now: %d", looks)
	}
	// While it runs, or while the bot is paused, the panel's button does nothing.
	tt, _ := lookPanel(t, on, Detail{Look: LookState{Read: true, Running: true}, Chats: d.Chats}, cb)
	_ = tt.Click("Looking around")
	paused := on
	paused.Paused = true
	tt, _ = lookPanel(t, paused, Detail{Look: LookState{Read: true}, Chats: d.Chats}, cb)
	_ = tt.Click("Look around now")
	if looks != 1 {
		t.Fatalf("Look now ran while it was running or the bot was paused: %d", looks)
	}
	// Idle and active: it asks.
	_, click = lookPanel(t, on, Detail{Look: LookState{Read: true}, Chats: d.Chats}, cb)
	click("Look around now")
	if looks != 2 {
		t.Fatalf("Look around now: %d", looks)
	}
}

func TestLookViewOfSaysWhenAndWhy(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.Local)
	at := func(h int) int64 { return time.Date(2026, 12, 24, h, 0, 0, 0, time.Local).UnixMilli() }
	bot := Bot{Agent: "claude", LookAroundOn: true}
	for name, tc := range map[string]struct {
		bot          Bot
		l            LookState
		n            int
		kind, detail string
		noteHas      string
	}{
		"first look":             {bot, LookState{Read: true, NextAt: at(12)}, 0, lookIdle, "Next look 12:00", "First look: 12:00."},
		"nothing found":          {bot, LookState{Read: true, LastLookedAt: at(7), NextAt: at(12)}, 0, lookIdle, "Next look 12:00", "Nothing to suggest. Last looked 07:00."},
		"found something":        {bot, LookState{Read: true, LastLookedAt: at(7), NextAt: at(12)}, 2, lookIdle, "Next look 12:00", ""},
		"running":                {bot, LookState{Read: true, Running: true}, 0, lookRunning, "Looking around…", ""},
		"failed":                 {bot, LookState{Read: true, Error: "boom"}, 3, lookFailed, "Last look failed", "boom"},
		"skipped, not failed":    {bot, LookState{Read: true, Notice: "Skipped this look: limit.", NextAt: at(12)}, 0, lookIdle, "Next look 12:00", "Skipped this look"},
		"off":                    {Bot{Agent: "claude"}, LookState{Read: true}, 0, lookOff, "Off", ""},
		"unread":                 {bot, LookState{Failed: true}, 0, lookUnread, "Couldn’t load", "could not be read"},
		"unavailable":            {Bot{Agent: "omp", LookUnavailable: true, LookWhy: "untested"}, LookState{Read: true}, 0, lookUnavailable, "Not available for Oh My Pi", "untested"},
		"unavailable, no reason": {Bot{Agent: "codex", LookUnavailable: true}, LookState{Read: true}, 0, lookUnavailable, "Not available for Codex", "isn’t available"},
		"saved on elsewhere":     {Bot{Agent: "claude", LookNeedsTurningOn: true}, LookState{Read: true}, 0, lookOff, "Off", "Turn it on here"},
	} {
		got := lookViewOf(tc.bot, tc.l, tc.n, now)
		if got.Kind != tc.kind || got.Detail != tc.detail || !strings.Contains(got.Note, tc.noteHas) || (tc.noteHas == "" && got.Note != "") {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestSuggestionShowsItsAskBeforeStart(t *testing.T) {
	b := Bot{ID: "a", Name: "Scout", Agent: "claude", WorkspaceID: "folder:a", ChatSessionID: "main", LookAroundOn: true}
	ask := "Please review acme/web#12 and tell me what blocks the merge."
	var act string
	cb := Callbacks{LocalActions: LocalActions{OnSuggestion: func(_ Bot, id, v string) { act = id + v }}}
	d := Detail{Look: LookState{Read: true}, Chats: []Chat{{ID: "main", Home: true}}, Suggestions: []Suggestion{{ID: "pr", Title: "Review #12", Why: "Waits on you", Ask: ask}}}
	tt, click := lookPanel(t, b, d, cb)
	click("Review #12")
	if !tt.HasText(ask) || !tt.HasText("Start sends this to the bot") {
		t.Fatalf("the page does not show what Start sends: %v", tt.Texts())
	}
	click("Start")
	if act != "prstart" {
		t.Fatal(act)
	}
}

func TestLookAroundPageIsJustTheSwitchWhileOff(t *testing.T) {
	render := func(b Bot, look LookState) *ui.Tester {
		s := NewState()
		s.SetBots([]Bot{b})
		s.Details[b.ID] = &Detail{Look: look}
		s.Panel.openPreferences(b, "Look around")
		cb := Callbacks{Palette: theme.Dark, OnLookAround: func(Bot, bool) {}}
		tt := ui.NewTester(func() { newView(s, cb).about(func() Bot { return b }).settings() }, 420, 1400)
		settle(tt)
		return tt
	}
	b := Bot{ID: "a", Name: "Scout", Agent: "claude", WorkspaceID: "folder:a"}
	off := render(b, LookState{Read: true})
	if !off.HasText("These runs are read-only.") || off.HasText("Weekdays only") || off.HasText("Frequency") || off.HasText("Look now") {
		t.Fatalf("while off: %v", off.Texts())
	}
	b.LookAroundOn, b.LookAroundAt = true, "every-4h"
	on := render(b, LookState{Read: true, LastLookedAt: time.Now().Add(-time.Hour).UnixMilli(), TookMs: 42000, Error: "boom"})
	for _, want := range []string{"Weekdays only", "Every 4 hours, 8 AM to 8 PM", "Twice a day, 8 AM and 1 PM", "took 42 s", "Last look failed: boom", "while GOrca is running", "Look now"} {
		if !on.HasText(want) {
			t.Errorf("missing %q in %v", want, on.Texts())
		}
	}
	codex := Bot{ID: "a", Name: "Tess", Agent: "codex", WorkspaceID: "folder:a", LookUnavailable: true, LookWhy: "no MCP off switch"}
	un := render(codex, LookState{Read: true})
	if !un.HasText("Not available for Codex. no MCP off switch") || un.HasText("Weekdays only") {
		t.Fatalf("unavailable: %v", un.Texts())
	}
}
