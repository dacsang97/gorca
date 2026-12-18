package chatpane

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

type ItemKind string

const (
	ItemUser      ItemKind = "user"
	ItemAssistant ItemKind = "assistant"
	ItemReasoning ItemKind = "reasoning"
	ItemToolCall  ItemKind = "tool"
	ItemSubAgent  ItemKind = "subagent"
	ItemApproval  ItemKind = "approval"
	ItemQuestion  ItemKind = "question"
)

type ChatItem struct {
	ID             string
	TurnID         string
	Kind           ItemKind
	Title          string
	Text           string
	textBuf        strings.Builder
	textDirty      bool
	Streaming      bool
	Expanded       bool
	DetailLoaded   bool
	ToolName       string
	ToolStatus     string
	ToolOutput     string
	DiffFilePath   string
	DiffOld        string
	DiffNew        string
	DiffState      *editor.DiffState
	SubAgentID     string
	SubAgentStatus string
	RequestID      string
	Revision       int
	Options        []string
	Answered       bool
	StartedAt      time.Time
	FinishedAt     time.Time
}

type PendingAttachment struct {
	Name     string
	MimeType string
	Data     []byte
}

type SessionState struct {
	SessionID   string
	WorktreeID  string
	AgentID     string
	Fence       int
	Model       string
	Mode        string
	Running     bool
	Items       []*ChatItem
	QueuedMsgs  []string
	Attachments []PendingAttachment
	Available   []orcarpc.RegisteredAgent

	ListState ui.ListState
	Composer  *ui.TextBuffer
	MDOpts    markdown.Options

	mu sync.Mutex
}

func NewSessionState(sessionID, worktreeID, agentID string) *SessionState {
	s := &SessionState{
		SessionID:  sessionID,
		WorktreeID: worktreeID,
		AgentID:    agentID,
		Composer:   ui.NewTextBuffer(""),
	}
	s.ListState.FollowEnd = true
	return s
}

// ApplyStreamEvent reduces an `agentSession.subscribe` JSON event (`snapshot`, `batch`, `reset`, `end`, `delta`, `item`).
func (s *SessionState) ApplyStreamEvent(raw json.RawMessage) {
	var env struct {
		Type   string            `json:"type"`
		Fence  int               `json:"fence,omitempty"`
		Events []json.RawMessage `json:"events,omitempty"`
		Items  []wireChatItem    `json:"items,omitempty"`
		Item   *wireChatItem     `json:"item,omitempty"`
		ItemID string            `json:"itemId,omitempty"`
		Delta  string            `json:"delta,omitempty"`
		Text   string            `json:"text,omitempty"`
		Status string            `json:"status,omitempty"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if env.Fence > 0 {
		s.Fence = env.Fence
	}

	switch env.Type {
	case "snapshot":
		now := time.Now()
		s.Items = make([]*ChatItem, 0, len(env.Items))
		for _, wi := range env.Items {
			it := wi.toModel()
			if it.Kind == ItemAssistant {
				it.StartedAt = now
				if !it.Streaming {
					it.FinishedAt = now
				}
			}
			s.Items = append(s.Items, it)
		}
		if env.Status == "running" || env.Status == "streaming" {
			s.Running = true
		} else if env.Status == "idle" || env.Status == "completed" {
			s.Running = false
		}
	case "reset":
		s.Items = nil
		s.Running = false
	case "end":
		s.Running = false
		now := time.Now()
		for _, it := range s.Items {
			it.flushText()
			if it.Kind == ItemAssistant {
				if it.StartedAt.IsZero() {
					it.StartedAt = now
				}
				it.FinishedAt = now
			}
			it.Streaming = false
		}
	case "batch":
		s.mu.Unlock()
		for _, sub := range env.Events {
			s.ApplyStreamEvent(sub)
		}
		s.mu.Lock()
	case "item", "item_upsert":
		if env.Item != nil {
			it := env.Item.toModel()
			if it.Kind == ItemAssistant {
				now := time.Now()
				it.StartedAt = now
				if !it.Streaming {
					it.FinishedAt = now
				}
			}
			s.upsertLocked(it)
		}
	case "delta", "text_append":
		chunk := env.Delta
		if chunk == "" {
			chunk = env.Text
		}
		if chunk == "" {
			return
		}
		s.Running = true
		for i := len(s.Items) - 1; i >= 0; i-- {
			if (env.ItemID != "" && s.Items[i].ID == env.ItemID) || (env.ItemID == "" && s.Items[i].Kind == ItemAssistant) {
				if s.Items[i].StartedAt.IsZero() {
					s.Items[i].StartedAt = time.Now()
				}
				s.Items[i].appendDelta(chunk)
				s.Items[i].Streaming = true
				return
			}
		}
		id := env.ItemID
		if id == "" {
			id = "assistant-stream"
		}
		it := &ChatItem{
			ID:        id,
			Kind:      ItemAssistant,
			Streaming: true,
			StartedAt: time.Now(),
		}
		it.appendDelta(chunk)
		s.Items = append(s.Items, it)
	}
}

func (it *ChatItem) appendDelta(chunk string) {
	if !it.textDirty && it.Text != "" {
		it.textBuf.Reset()
		it.textBuf.WriteString(it.Text)
	}
	it.textBuf.WriteString(chunk)
	it.textDirty = true
}

func (it *ChatItem) flushText() {
	if !it.textDirty {
		return
	}
	it.Text = it.textBuf.String()
	it.textDirty = false
}

// ApplyAvailabilityEvent reduces an `agentSession.subscribeAvailability` event.
func (s *SessionState) ApplyAvailabilityEvent(raw json.RawMessage) {
	var env struct {
		Agents []orcarpc.RegisteredAgent `json:"agents"`
	}
	if json.Unmarshal(raw, &env) == nil && len(env.Agents) > 0 {
		s.mu.Lock()
		s.Available = env.Agents
		s.mu.Unlock()
	}
}

func (s *SessionState) SetToolDetail(itemID, output string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.Items {
		if it.ID == itemID {
			it.ToolOutput = output
			it.DetailLoaded = true
			return
		}
	}
}

func (s *SessionState) SnapshotItems() []*ChatItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*ChatItem, len(s.Items))
	for i, it := range s.Items {
		it.flushText()
		out[i] = it
	}
	return out
}

func (s *SessionState) upsertLocked(item *ChatItem) {
	for i, existing := range s.Items {
		if existing.ID == item.ID {
			item.Expanded = existing.Expanded
			item.DiffState = existing.DiffState
			s.Items[i] = item
			return
		}
	}
	s.Items = append(s.Items, item)
}

type wireChatItem struct {
	ID             string   `json:"id"`
	TurnID         string   `json:"turnId,omitempty"`
	Kind           string   `json:"kind"`
	Role           string   `json:"role,omitempty"`
	Title          string   `json:"title,omitempty"`
	Text           string   `json:"text,omitempty"`
	Streaming      bool     `json:"streaming,omitempty"`
	ToolName       string   `json:"toolName,omitempty"`
	ToolStatus     string   `json:"toolStatus,omitempty"`
	ToolOutput     string   `json:"toolOutput,omitempty"`
	DiffFilePath   string   `json:"diffFilePath,omitempty"`
	DiffOld        string   `json:"diffOld,omitempty"`
	DiffNew        string   `json:"diffNew,omitempty"`
	SubAgentID     string   `json:"subAgentId,omitempty"`
	SubAgentStatus string   `json:"subAgentStatus,omitempty"`
	RequestID      string   `json:"requestId,omitempty"`
	Options        []string `json:"options,omitempty"`
}

func (w wireChatItem) toModel() *ChatItem {
	k := ItemKind(w.Kind)
	if k == "" {
		switch w.Role {
		case "user":
			k = ItemUser
		default:
			k = ItemAssistant
		}
	}
	return &ChatItem{
		ID:             w.ID,
		TurnID:         w.TurnID,
		Kind:           k,
		Title:          w.Title,
		Text:           w.Text,
		Streaming:      w.Streaming,
		ToolName:       w.ToolName,
		ToolStatus:     w.ToolStatus,
		ToolOutput:     w.ToolOutput,
		DiffFilePath:   w.DiffFilePath,
		DiffOld:        w.DiffOld,
		DiffNew:        w.DiffNew,
		SubAgentID:     w.SubAgentID,
		SubAgentStatus: w.SubAgentStatus,
		RequestID:      w.RequestID,
		Options:        w.Options,
	}
}
