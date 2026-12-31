package orcarpc

import "encoding/json"

// ChatAutomationRun is the host's snapshot, shared by a failed admission and the
// message that takes its place. A wait may already be gone when the owner reads it.
type ChatAutomationRun struct {
	RunID              string               `json:"runId"`
	Automation         ChatAutomationFacts  `json:"automation"`
	Trigger            string               `json:"trigger"`
	ScheduledFor       int64                `json:"scheduledFor,omitempty"`
	Wait               *ChatWaitEnding      `json:"wait,omitempty"`
	Event              *ChatAutomationEvent `json:"event,omitempty"`
	InstructionsLength int                  `json:"instructionsLength"`
	Home               string               `json:"home,omitempty"`
}

// Only display facts go to the journal, never a precheck, filter or webhook settings.
type ChatAutomationFacts struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Bot         *AutomationBotWire `json:"bot,omitempty"`
	Enabled     bool               `json:"enabled"`
	NextRunAt   int64              `json:"nextRunAt"`
	UpdatedAt   int64              `json:"updatedAt"`
	DTStart     int64              `json:"dtstart"`
	RRule       string             `json:"rrule"`
	WorkspaceID *string            `json:"workspaceId"`
	Once        json.RawMessage    `json:"once,omitempty"`
	On          []ChatTriggerFacts `json:"on,omitempty"`
}

type ChatWaitEnding struct {
	Kind  string `json:"kind"`
	At    int64  `json:"at"`
	Actor string `json:"actor,omitempty"`
}

type ChatTriggerFacts struct {
	ID     string `json:"id,omitempty"`
	Source string `json:"source"`
	Event  string `json:"event,omitempty"`
}

type ChatAutomationEvent struct {
	Source        string                 `json:"source"`
	Event         string                 `json:"event"`
	OccurredAt    int64                  `json:"occurredAt"`
	Place         string                 `json:"place,omitempty"`
	URL           string                 `json:"url,omitempty"`
	Actor         string                 `json:"actor,omitempty"`
	Replayed      bool                   `json:"replayed,omitempty"`
	Text          string                 `json:"text,omitempty"`
	TextShortened bool                   `json:"textShortened,omitempty"`
	Asker         string                 `json:"asker,omitempty"`
	Webhook       *ChatAutomationWebhook `json:"webhook,omitempty"`
}

type ChatAutomationWebhook struct {
	HookID    string `json:"hookId"`
	CallID    string `json:"callId"`
	Sample    bool   `json:"sample,omitempty"`
	FirstCall bool   `json:"firstCall,omitempty"`
}

// ChatRunNotStarted is the extra payload of an automation-run-not-started row.
// Text on the row itself holds exactly what the host tried to send.
type ChatRunNotStarted struct {
	Run        *ChatAutomationRun `json:"run"`
	ActsFor    []ChatRunActor     `json:"actsFor"`
	Error      string             `json:"error"`
	At         int64              `json:"at"`
	SentAgain  bool               `json:"sentAgain,omitempty"`
	RetrySpent bool               `json:"retrySpent,omitempty"`
}

type ChatRunActor struct {
	Kind string `json:"kind"`
}

func (card *ChatRunNotStarted) ForOwner() bool {
	return card != nil && card.Run != nil && card.Run.Home == "" && len(card.ActsFor) == 1 && card.ActsFor[0].Kind == "owner"
}
