package sidebar

import (
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/state"
)

type ThreadChoices map[string]ThreadChoice

type ThreadChoice struct {
	Done         bool                  `json:",omitempty"`
	SnoozedUntil int64                 `json:",omitempty"`
	ActivityAt   int64                 `json:",omitempty"`
	Request      string                `json:",omitempty"`
	Workers      []threadWorkerRequest `json:",omitempty"`
}

// Session identity survives a tab closing or a terminal being rebound.
func threadChoiceKey(row Thread) string {
	a := &row.Agent
	if a.SessionID != "" {
		return a.MachineID + "\x00" + a.WorktreeID + "\x00session:" + a.SessionID
	}
	return a.MachineID + "\x00" + a.WorktreeID + "\x00terminal:" + a.TerminalHandle
}

func threadBaseline(row Thread) ThreadChoice {
	a := &row.Agent
	at := a.StateSince
	if at.IsZero() {
		at = a.UpdatedAt
	}
	if at.IsZero() {
		at = row.Latest
	}
	var choice ThreadChoice
	if !at.IsZero() {
		choice.ActivityAt = at.UnixMilli()
	}
	urgency := row.urgency()
	if len(row.workers) != 0 {
		urgency = state.MaxUrgency(a.Urgency, state.ParseUrgency(a.Status))
	}
	if urgency == state.UrgencyBlocked || agentFailed(a) {
		choice.Request = "blocked"
		if agentFailed(a) {
			choice.Request = "fault"
		}
	}
	return choice
}

func (s *State) SetThreadDone(row Thread, done bool) {
	s.setThreadChoice(row, done, 0)
}

func (s *State) SnoozeThread(row Thread, until time.Time) {
	s.setThreadChoice(row, false, max(0, until.UnixMilli()))
}

func (s *State) setThreadChoice(row Thread, done bool, until int64) {
	key := threadChoiceKey(row)
	if !done && until == 0 {
		delete(s.ThreadChoices, key)
		return
	}
	if s.ThreadChoices == nil {
		s.ThreadChoices = make(ThreadChoices)
	}
	choice := threadBaseline(row)
	for i := range row.workers {
		choice.Workers = append(choice.Workers, workerRequest(&row.workers[i]))
	}
	choice.Done, choice.SnoozedUntil = done, until
	s.ThreadChoices[key] = choice
}

func (s *State) ThreadChoiceFor(row Thread, now time.Time) ThreadChoice {
	if len(s.ThreadChoices) == 0 {
		return ThreadChoice{}
	}
	key := threadChoiceKey(row)
	choice, ok := s.ThreadChoices[key]
	if !ok || choice.wakes(row, now) {
		return ThreadChoice{}
	}
	return choice
}

func (choice ThreadChoice) wakes(row Thread, now time.Time) bool {
	if !choice.Done && now.UnixMilli() >= choice.SnoozedUntil {
		return true
	}
	// A fresh turn reopens Done. Only a new question or failure interrupts
	// a snooze; completing work or editing the title does not.
	for i := range row.workers {
		if !slices.Contains(choice.Workers, workerRequest(&row.workers[i])) {
			return true
		}
	}
	current := threadBaseline(row)
	newRequest := current.Request != "" && (current.Request != choice.Request || current.ActivityAt > choice.ActivityAt)
	return newRequest || choice.Done && current.ActivityAt > choice.ActivityAt
}

// PruneThreadChoices forgets elapsed timers even for offline machines, but
// absence from this snapshot alone never reopens a thread.
func (s *State) PruneThreadChoices(rows []Thread, now time.Time) bool {
	before := len(s.ThreadChoices)
	for key, choice := range s.ThreadChoices {
		if !choice.Done && now.UnixMilli() >= choice.SnoozedUntil {
			delete(s.ThreadChoices, key)
		}
	}
	for _, row := range rows {
		if len(s.ThreadChoices) == 0 {
			break
		}
		key := threadChoiceKey(row)
		if choice, ok := s.ThreadChoices[key]; ok && choice.wakes(row, now) {
			delete(s.ThreadChoices, key)
		}
	}
	return len(s.ThreadChoices) != before
}
