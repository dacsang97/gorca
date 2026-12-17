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
	"time"
)

// KeyShownFor is how long a webhook key stays on screen.
const KeyShownFor = 45 * time.Second

// NoDesktopNote is what the Approvals tab says when orcad does not know this GOrca as the owner's
// app (one run from a disk image or another folder, or Linux).
const NoDesktopNote = "Orca does not recognise this GOrca app as yours (install it in Applications from the release), so it will not run these here. Approve tools, set prechecks, see or change webhook keys and move the listener on your paired phone."

// Tabs of a bot's page. Chats, Automations and Connectors are placeholders in phase 1; later
// phases fill their loaders and views.
const (
	TabChat = iota
	TabChats
	TabItems
	TabAutomations
	TabConnectors
	TabApprovals
	TabSettings
)

var TabNames = []string{"Chat", "Chats", "Items", "Automations", "Connectors", "Approvals", "Settings"}

// AgentChoices is what orcad's bots.agentChoices says about choosing an agent and permission mode:
// the agents a bot may run on, the default agent, and each agent's offered permission modes.
type AgentChoices struct {
	Agents          []string
	DefaultAgent    string
	PermissionModes map[string][]string
}

// AgentChoicesFrom reads bots.agentChoices's answer; nil when it names no agents (or did not
// load), so the UI keeps the stored agent and mode visible instead of guessing.
func AgentChoicesFrom(v any) *AgentChoices {
	var raw struct {
		Agents          []string            `json:"agents"`
		DefaultAgent    string              `json:"defaultAgent"`
		PermissionModes map[string][]string `json:"permissionModes"`
	}
	DecodeInto(v, &raw)
	if len(raw.Agents) == 0 {
		return nil
	}
	c := &AgentChoices{
		Agents:          append([]string(nil), raw.Agents...),
		DefaultAgent:    raw.DefaultAgent,
		PermissionModes: make(map[string][]string, len(raw.Agents)),
	}
	if c.DefaultAgent == "" {
		c.DefaultAgent = c.Agents[0]
	}
	for _, agent := range c.Agents {
		modes := raw.PermissionModes[agent]
		if len(modes) == 0 {
			modes = []string{"default"}
		}
		c.PermissionModes[agent] = append([]string(nil), modes...)
	}
	return c
}

// AgentOptions is the agents a bot may run on; before choices load, the bot's stored agent is the
// only option (read-only). A new slice is returned for the caller to extend.
func (s *State) AgentOptions(b Bot) []string {
	if s.AgentChoices != nil && len(s.AgentChoices.Agents) > 0 {
		return append([]string(nil), s.AgentChoices.Agents...)
	}
	if b.Agent != "" {
		return []string{b.Agent}
	}
	return nil
}

// PermissionModesFor is the modes agent offers; nil when choices have not loaded or do not name
// the agent (the caller keeps the stored mode visible).
func (s *State) PermissionModesFor(agent string) []string {
	if s.AgentChoices == nil {
		return nil
	}
	modes := s.AgentChoices.PermissionModes[agent]
	if len(modes) == 0 {
		return nil
	}
	return append([]string(nil), modes...)
}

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

// ConnectorEntry is one connector row on a bot's Connectors tab: what it is, its status, and
// the "How to ask" line that tells people how to reach the bot through it.
type ConnectorEntry struct {
	Kind      string
	Title     string
	Instance  string
	Place     string
	State     string
	Detail    string
	LastError string
	HowToAsk  string
	On        bool
}

// Detail is what the selected bot's page shows, loaded from orcad.
type Detail struct {
	Items       []Item
	Tools       []Tool
	HostMcpNote string
	Hooks       []Hook
	Listener    Listener
	Automations []Automation
	Connectors  []ConnectorEntry
	Loaded      map[string]bool // tab name -> per-bot data for that tab was loaded
}

func tabKey(tab int) string {
	if tab >= 0 && tab < len(TabNames) {
		return TabNames[tab]
	}
	return strconv.Itoa(tab)
}

// TabLoaded reports whether tab's per-bot data was loaded.
func (d *Detail) TabLoaded(tab int) bool { return d.Loaded[tabKey(tab)] }

// MarkTabLoaded records that tab's per-bot data was loaded.
func (d *Detail) MarkTabLoaded(tab int) {
	if d.Loaded == nil {
		d.Loaded = map[string]bool{}
	}
	d.Loaded[tabKey(tab)] = true
}

type State struct {
	Bots         []Bot
	AgentChoices *AgentChoices // agents, default agent and per-agent permission modes
	SelectedID   string
	Tab          int
	Details      map[string]*Detail
	Loading      bool
	Err          string
	Unavailable  string // why this machine's bots can't be managed from here
	Busy         map[string]bool
	Revealed     map[string]string    // hook id -> key shown this once
	NewKeys      map[string]string    // hook id -> generated key shown this once
	KeysShownAt  map[string]time.Time // hook id -> when its key was shown
	IsDesktop    bool                 // orcad knows this GOrca as the owner's app (else: the phone does these)
	Applied      uint64               // the newest refresh taken in, so an older one never overwrites it

	NameDraft      string
	NameDraftFor   string
	ListenerDraft  string
	PrecheckDrafts map[string]string // automation id -> command
	Editing        string            // "SOUL.md" or "MEMORY.md" while its editor is open

	// Connectors tab (phase 3): add-dialog state and per-service draft inputs (never secrets shown).
	AddConnectorOpen bool
	ConnectorDrafts  map[string]string
}

func NewState() *State {
	return &State{IsDesktop: true, KeysShownAt: map[string]time.Time{}, Details: map[string]*Detail{}, Busy: map[string]bool{}, Revealed: map[string]string{}, NewKeys: map[string]string{}, PrecheckDrafts: map[string]string{}, ConnectorDrafts: map[string]string{}}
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

// ShowKey keeps a revealed (or, with fresh, a newly generated) webhook key on screen.
func (s *State) ShowKey(hookID, key string, fresh bool, now time.Time) {
	if fresh {
		s.NewKeys[hookID] = key
		delete(s.Revealed, hookID)
	} else {
		s.Revealed[hookID] = key
	}
	s.KeysShownAt[hookID] = now
}

// ClearKeys takes every shown key off the screen.
func (s *State) ClearKeys() {
	s.Revealed, s.NewKeys, s.KeysShownAt = map[string]string{}, map[string]string{}, map[string]time.Time{}
}

// ExpireKeys takes off each key that has been shown for KeyShownFor, by its own time (a newer key
// does not extend an older one); true when it removed any.
func (s *State) ExpireKeys(now time.Time) bool {
	gone := false
	for id, at := range s.KeysShownAt {
		if now.Sub(at) >= KeyShownFor {
			delete(s.Revealed, id)
			delete(s.NewKeys, id)
			delete(s.KeysShownAt, id)
			gone = true
		}
	}
	return gone
}

// Refresh is what one reload of orcad's answers brings. Details holds only the bots whose own
// pages (items, tools, webhooks) were reloaded; Automations and Listener are read once for all.
type Refresh struct {
	Seq          uint64
	IsDesktop    bool
	Bots         []Bot
	AgentChoices *AgentChoices // shared; nil when not read
	Details      map[string]*Detail
	Automations  map[string][]Automation // by bot; nil when not read
	Listener     *Listener
}

// Apply takes a reload in unless a newer one already was; true when it did.
func (s *State) Apply(r Refresh) bool {
	if r.Seq <= s.Applied {
		return false
	}
	s.Applied = r.Seq
	s.IsDesktop = r.IsDesktop
	if r.AgentChoices != nil {
		s.AgentChoices = r.AgentChoices
	}
	s.SetBots(r.Bots)
	next := make(map[string]*Detail, len(r.Bots))
	for _, b := range r.Bots {
		d := &Detail{Loaded: map[string]bool{}}
		if old := s.Details[b.ID]; old != nil {
			*d = *old
			d.Loaded = map[string]bool{}
			for k, v := range old.Loaded {
				d.Loaded[k] = v
			}
		}
		if nd := r.Details[b.ID]; nd != nil {
			d.Items, d.Tools, d.HostMcpNote, d.Hooks = nd.Items, nd.Tools, nd.HostMcpNote, nd.Hooks
			if len(nd.Connectors) > 0 {
				d.Connectors = nd.Connectors
			}
			for k, v := range nd.Loaded {
				d.Loaded[k] = v
			}
		}
		if r.Automations != nil {
			d.Automations = r.Automations[b.ID]
		}
		if r.Listener != nil {
			d.Listener = *r.Listener
		}
		next[b.ID] = d
	}
	s.Details = next
	return true
}
