// Package bots is the desktop's Bots area (P9): the owner's bots, each one's Home Chat, its items
// (answering needs-you questions), the approvals only the owner gives (a pending command tool, a
// precheck, a webhook's key and the listener, Look around) and its settings. Everything here is
// done through orcad as the owner's app; orcad checks who asks, and asks the owner itself before
// the sensitive actions.
package bots

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// Tabs of a bot's page.
const (
	TabChat = iota
	TabItems
	TabApprovals
	TabSettings
)

var TabNames = []string{"Chat", "Items", "Approvals", "Settings"}

type Bot struct {
	ID             string
	Name           string
	Agent          string
	ChatSessionID  string
	PermissionMode string
	Paused         bool
	FirstRun       bool
	Notifications  map[string]bool
	TidyUpOn       bool
	LookAroundOn   bool
	LookAroundAt   string
	HostMcp        bool
	ItemsStale     string // days a planned item may sit untouched: "3", "7" (default), "14", "30" or "never"
	WorkspaceID    string // the bot home's folder workspace, as orcad names workspaces ("folder:<id>")
}

// BotFromRecord reads one bots.list record.
func BotFromRecord(r map[string]any) Bot {
	str := func(k string) string { v, _ := r[k].(string); return v }
	b := Bot{ID: str("id"), Name: str("name"), Agent: str("agent"), ChatSessionID: str("chatSessionId"), PermissionMode: str("permissionMode")}
	if fw := str("folderWorkspaceId"); fw != "" {
		b.WorkspaceID = fw
		if !strings.HasPrefix(fw, "folder:") {
			b.WorkspaceID = "folder:" + fw
		}
	}
	b.Paused, _ = r["paused"].(bool)
	b.FirstRun, _ = r["firstRun"].(bool)
	b.HostMcp, _ = r["hostMcpServers"].(bool)
	b.ItemsStale = "7"
	switch v := r["itemsStale"].(type) {
	case float64:
		b.ItemsStale = strconv.Itoa(int(v))
	case string:
		b.ItemsStale = v
	}
	if b.PermissionMode == "" {
		b.PermissionMode = "default"
	}
	b.Notifications = map[string]bool{}
	if n, ok := r["notifications"].(map[string]any); ok {
		for k, v := range n {
			on, _ := v.(bool)
			b.Notifications[k] = on
		}
	}
	if t, ok := r["tidyUp"].(map[string]any); ok {
		b.TidyUpOn, _ = t["on"].(bool)
	}
	if l, ok := r["lookAround"].(map[string]any); ok {
		b.LookAroundOn, _ = l["on"].(bool)
		b.LookAroundAt, _ = l["every"].(string)
	}
	return b
}

type Question struct {
	Text        string   `json:"text"`
	Options     []string `json:"options"`
	Recommended int      `json:"recommended"`
}

type Item struct {
	Number        int        `json:"number"`
	Title         string     `json:"title"`
	Status        string     `json:"status"`
	Description   string     `json:"description"`
	DoneMeans     string     `json:"doneMeans"`
	Questions     []Question `json:"questions"`
	QuestionEvent int64      `json:"questionEvent"`
	Stale         bool       `json:"stale"`
}

type Tool struct {
	Name     string   `json:"name"`
	Detail   string   `json:"detail"`
	Kind     string   `json:"kind"`
	Pending  bool     `json:"pending"`
	Remote   bool     `json:"remote"`
	SignIn   bool     `json:"signIn"`
	SignedIn bool     `json:"signedIn"`
	Env      []string `json:"env"`
}

type Hook struct {
	HookID         string `json:"hookId"`
	State          string `json:"state"`
	AutomationName string `json:"automationName"`
	KeyGeneration  int    `json:"keyGeneration"`
}

type Listener struct {
	Bind      string `json:"bind"`
	PlainKeys bool   `json:"plainKeys"`
	URL       string `json:"url"`
	Error     string `json:"error"`
}

// Automation is one of the bot's automations, as its precheck card shows it.
type Automation struct {
	ID       string
	Name     string
	Precheck string
}

// Detail is what the selected bot's page shows, loaded from orcad.
type Detail struct {
	Items       []Item
	Tools       []Tool
	HostMcpNote string
	Hooks       []Hook
	Listener    Listener
	Automations []Automation
}

type State struct {
	Bots        []Bot
	SelectedID  string
	Tab         int
	Details     map[string]*Detail
	Loading     bool
	Err         string
	Unavailable string // why this machine's bots can't be managed from here
	Busy        map[string]bool
	Revealed    map[string]string // hook id -> key shown this once
	NewKeys     map[string]string // hook id -> generated key shown this once

	NameDraft      string
	NameDraftFor   string
	ListenerDraft  string
	PrecheckDrafts map[string]string // automation id -> command
	Editing        string            // "SOUL.md" or "MEMORY.md" while its editor is open
}

func NewState() *State {
	return &State{Details: map[string]*Detail{}, Busy: map[string]bool{}, Revealed: map[string]string{}, NewKeys: map[string]string{}, PrecheckDrafts: map[string]string{}}
}

func (s *State) Selected() *Bot {
	for i := range s.Bots {
		if s.Bots[i].ID == s.SelectedID {
			return &s.Bots[i]
		}
	}
	return nil
}

func (s *State) Detail(id string) *Detail {
	if d := s.Details[id]; d != nil {
		return d
	}
	return &Detail{}
}

// SetBots replaces the list, keeping the selection when it still exists.
func (s *State) SetBots(list []Bot) {
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	s.Bots = list
	if s.Selected() == nil {
		s.SelectedID = ""
		if len(list) > 0 {
			s.SelectedID = list[0].ID
		}
	}
	if b := s.Selected(); b != nil && s.NameDraftFor != b.ID {
		s.NameDraft, s.NameDraftFor = b.Name, b.ID
	}
}

// NeedsYou counts a bot's items waiting on the owner.
func (s *State) NeedsYou(id string) int {
	n := 0
	for _, it := range s.Detail(id).Items {
		if it.Status == "needs_you" {
			n++
		}
	}
	return n
}

// PendingTools counts a bot's command tools waiting for approval.
func (s *State) PendingTools(id string) int {
	n := 0
	for _, t := range s.Detail(id).Tools {
		if t.Pending {
			n++
		}
	}
	return n
}

// DecodeInto is a small helper for orcad answers decoded as maps.
func DecodeInto(v any, out any) {
	b, _ := json.Marshal(v)
	_ = json.Unmarshal(b, out)
}
