package sidebar

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
)

func TestThreadWakeLocalClock(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	spring := time.Date(2026, time.March, 8, 0, 0, 0, 0, loc)
	for _, clock := range []string{"02:30", "00:00", "24:01", "9:30", "23:60"} {
		if !threadWakeTime(spring, clock, spring).IsZero() {
			t.Fatalf("accepted invalid or past time %s", clock)
		}
	}
	fall := time.Date(2026, time.November, 1, 0, 0, 0, 0, loc)
	if got := threadWakeTime(fall, "01:30", fall.Add(105*time.Minute)); !got.Equal(fall.Add(150 * time.Minute)) {
		t.Fatalf("missed repeated hour: %v", got)
	}
	monday := threadMorning(spring, true)
	if monday.Weekday() != time.Monday || monday.Hour() != 9 || monday != threadMorning(spring, false) || threadMorning(monday, true) != monday.AddDate(0, 0, 7) {
		t.Fatalf("wrong local Monday: %v", monday)
	}
}

func TestThreadChoiceIdentityAndRestore(t *testing.T) {
	var s State
	now := time.Unix(123456, 0)
	row := Thread{Agent: state.AgentItem{MachineID: "mini", WorktreeID: "wt", SessionID: "session", TerminalHandle: "terminal", StateSince: now}}
	s.SetThreadDone(row, true)
	row.Agent.TerminalHandle = ""
	row.Closed = true
	if !s.ThreadChoiceFor(row, now).Done {
		t.Fatal("closing the terminal lost the session's Done mark")
	}
	for _, a := range []state.AgentItem{
		{MachineID: "other", WorktreeID: "wt", SessionID: "session"},
		{MachineID: "mini", WorktreeID: "other", SessionID: "session"},
		{MachineID: "mini", WorktreeID: "wt", TerminalHandle: "session"},
	} {
		if s.ThreadChoiceFor(Thread{Agent: a}, now).Done {
			t.Fatalf("Done leaked to %+v", a)
		}
	}
	row.Closed = false
	row.Agent.StateSince = now.Add(time.Second)
	row.Agent.Status = "working"
	if s.ThreadChoiceFor(row, now).Done {
		t.Fatal("new turn did not reopen Done")
	}
	s.SetThreadDone(row, true)
	s.SetThreadDone(row, false)
	if s.ThreadChoiceFor(row, now).Done {
		t.Fatal("restore left Done set")
	}
}

func TestThreadChoiceSnoozeWake(t *testing.T) {
	var s State
	now := time.Unix(123456, 0)
	until := now.Add(time.Hour)
	row := Thread{Agent: state.AgentItem{WorktreeID: "wt", TerminalHandle: "term", Status: "blocked", StateSince: now}}
	s.SetThreadDone(row, true)
	s.SnoozeThread(row, until)
	row.Agent.UpdatedAt = now.Add(time.Minute)
	if c := s.ThreadChoiceFor(row, now); c.Done || c.SnoozedUntil != until.UnixMilli() {
		t.Fatalf("existing request woke snooze or kept Done: %+v", c)
	}
	row.Agent.StateSince = now.Add(time.Minute)
	if s.ThreadChoiceFor(row, now).SnoozedUntil != 0 {
		t.Fatal("new request did not wake snooze")
	}
	s.SnoozeThread(row, until)
	row.Agent.Status = "done"
	row.Agent.StateSince = now.Add(2 * time.Minute)
	if s.ThreadChoiceFor(row, now).SnoozedUntil == 0 || s.ThreadChoiceFor(row, until).SnoozedUntil != 0 {
		t.Fatal("finished work must remain snoozed until the deadline")
	}
	s.SnoozeThread(row, until)
	row.Agent.Status = "failed"
	if s.ThreadChoiceFor(row, now).SnoozedUntil != 0 {
		t.Fatal("failure did not wake snooze")
	}
	if !s.PruneThreadChoices([]Thread{row}, now) || s.PruneThreadChoices([]Thread{row}, now) {
		t.Fatal("wake must be persisted exactly once outside the reactive read")
	}
	s.SnoozeThread(row, until)
	if s.PruneThreadChoices(nil, now) || !s.PruneThreadChoices(nil, until) {
		t.Fatal("offline snooze must expire only at its deadline")
	}
}
