package orcadserver

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	automationResultNotePresentation = "automation-result"
	automationResultNoteMaxChars     = 8000
	automationResultPerResultChars   = 400
	automationResultMaxCount         = 10
	automationResultTotalChars       = 4000
)

// automationResultNote is a passive record of a bot automation run in its bot's Home Chat.
// The agent never wakes for it; unread notes ride along once ahead of the person's next message.
type automationResultNote struct {
	AutomationID   string `json:"automationId"`
	AutomationName string `json:"automationName"`
	BotName        string `json:"botName"`
	RunID          string `json:"runId"`
	SessionID      string `json:"sessionId,omitempty"`
	Trigger        string `json:"trigger"`
	Outcome        string `json:"outcome"`
	Result         string `json:"result"`
	At             int64  `json:"at"`
	ReadWith       string `json:"readWith,omitempty"`
}

func automationResultNoteID(runID string) string {
	return "automation-result:" + runID
}

func clipRunes(text string, max int) string {
	if max <= 0 || utf8.RuneCountInString(text) <= max {
		return text
	}
	runes := []rune(text)
	return strings.TrimRight(string(runes[:max-1]), " \t\r\n") + "…"
}

func makeAutomationResultNote(n automationResultNote) *automationResultNote {
	n.Result = clipRunes(strings.TrimSpace(n.Result), automationResultNoteMaxChars)
	if n.Trigger != "event" && n.Trigger != "manual" {
		n.Trigger = "schedule"
	}
	if n.Outcome != "couldNotFinish" {
		n.Outcome = "finished"
	}
	if n.At == 0 {
		n.At = time.Now().UnixMilli()
	}
	return &n
}

func automationResultVerb(outcome string) string {
	if outcome == "couldNotFinish" {
		return "couldn't finish"
	}
	return "finished"
}

func automationResultFirstLine(result string) string {
	for line := range strings.SplitSeq(result, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// automationResultNoteText formats the fallback status line shown by clients without a custom row.
func automationResultNoteText(n *automationResultNote) string {
	if n == nil {
		return ""
	}
	line := automationResultFirstLine(n.Result)
	if line != "" {
		return fmt.Sprintf("%s %s: %s", n.AutomationName, automationResultVerb(n.Outcome), line)
	}
	return fmt.Sprintf("%s %s", n.AutomationName, automationResultVerb(n.Outcome))
}

func formatAutomationNoteTime(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 UTC")
}

// automationResultsPreamble builds the text prepended to the person's next message for unread notes.
// Notes are ordered oldest first, each clipped at perResult; past results, older ones are counted;
// the whole preamble stays within total runes.
func automationResultsPreamble(notes []*automationResultNote) string {
	if len(notes) == 0 {
		return ""
	}
	ordered := make([]*automationResultNote, len(notes))
	copy(ordered, notes)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].At < ordered[j].At })

	noun := "results"
	if len(ordered) == 1 {
		noun = "result"
	}
	head := fmt.Sprintf("[Since your last message: %d automation %s arrived in this chat. You haven't seen them; the user saw them as notes.", len(ordered), noun)

	start := 0
	if len(ordered) > automationResultMaxCount {
		start = len(ordered) - automationResultMaxCount
	}
	lines := make([]string, 0, len(ordered)-start)
	for _, n := range ordered[start:] {
		collapsed := strings.Join(strings.Fields(n.Result), " ")
		lines = append(lines, fmt.Sprintf("- %s, %s, %s: %s",
			formatAutomationNoteTime(n.At),
			n.AutomationName,
			automationResultVerb(n.Outcome),
			clipRunes(collapsed, automationResultPerResultChars),
		))
	}
	compose := func() string {
		parts := []string{head}
		if earlier := len(ordered) - len(lines); earlier > 0 {
			word := "results"
			if earlier == 1 {
				word = "result"
			}
			parts = append(parts, fmt.Sprintf("+%d earlier %s", earlier, word))
		}
		parts = append(parts, lines...)
		return strings.Join(parts, "\n")
	}
	for utf8.RuneCountInString(compose())+1 > automationResultTotalChars && len(lines) > 1 {
		lines = lines[1:]
	}
	return clipRunes(compose(), automationResultTotalChars-1) + "]"
}

// claimAutomationResultNotesLocked collects unread passive automation notes in rec, marks them read
// with msgID, and returns the preamble to prepend to the agent's prompt.
func (m *agentSessionManager) claimAutomationResultNotesLocked(sessionID string, rec *persistedAgentSession, msgID string) string {
	var unread []*automationResultNote
	for _, it := range rec.Items {
		if it.Kind != rowAutomationResult || it.AutomationResult == nil || it.AutomationResult.ReadWith != "" {
			continue
		}
		it.AutomationResult.ReadWith = msgID
		unread = append(unread, it.AutomationResult)
		m.markDirtyLocked(sessionID, it.ID)
	}
	if len(unread) == 0 {
		return ""
	}
	return automationResultsPreamble(unread)
}

// appendAutomationResultNote writes a passive automation result note into a bot's Home Chat journal,
// deduplicated by run ID. Returns false if the session is missing or could not be saved.
func (m *agentSessionManager) appendAutomationResultNote(sessionID string, note *automationResultNote) error {
	if m == nil || note == nil || sessionID == "" {
		return fmt.Errorf("missing session or note")
	}
	id := automationResultNoteID(note.RunID)
	now := time.Now().UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sessionID]
	if rec == nil {
		return fmt.Errorf("session %s not found", sessionID)
	}
	for _, it := range rec.Items {
		if it.ID == id {
			return nil
		}
	}
	rec.Items = append(rec.Items, &agentRenderItem{
		ID:               id,
		Kind:             rowAutomationResult,
		Text:             automationResultNoteText(note),
		AutomationResult: note,
		ObservedAt:       now,
	})
	rec.Sequence++
	rec.UpdatedAt = now
	m.markDirtyLocked(sessionID, id)
	m.publishLocked(sessionID)
	return m.saveSessionLocked(rec)
}
