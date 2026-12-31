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

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/uikit"
)

// KeyShownFor is how long a webhook key stays on screen.
const KeyShownFor = 45 * time.Second

// NoDesktopNote is shown when orcad does not know this GOrca as the owner's
// app (one run from a disk image or another folder, or Linux).
const NoDesktopNote = "Orca does not recognise this GOrca app as yours (install it in Applications from the release), so it will not run these here. Approve tools, set prechecks, see or change webhook keys and move the listener on your paired phone."

// Tabs of a bot's page.
const (
	TabChat = iota
	TabItems
	TabSchedules
)

var TabNames = []string{"Chat", "Items", "Automations"}

// BotLaunch is a bot's pinned model and execution options (Orca's BotLaunch).
// A zero BotLaunch means the bot uses chat defaults / Settings -> Agents.
type BotLaunch struct {
	Model       string
	Effort      string
	Fast        bool
	ServiceTier string
}

func (l BotLaunch) Empty() bool {
	return strings.TrimSpace(l.Model) == "" && strings.TrimSpace(l.Effort) == "" && !l.Fast && strings.TrimSpace(l.ServiceTier) == ""
}

func (l BotLaunch) ToParams() any {
	if l.Empty() {
		return nil
	}
	out := map[string]any{}
	if m := strings.TrimSpace(l.Model); m != "" {
		out["model"] = m
	}
	opts := map[string]string{}
	if e := strings.TrimSpace(l.Effort); e != "" {
		opts["effort"] = e
	}
	if l.Fast {
		opts["fastMode"] = "true"
	}
	if st := strings.TrimSpace(l.ServiceTier); st != "" {
		opts["serviceTier"] = st
	}
	if len(opts) > 0 {
		out["options"] = opts
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type Bot struct {
	AvatarRevision                        int
	Avatar, AvatarColor, AvatarOutfit     string
	Status, Specialty                     string
	ID                                    string
	Name                                  string
	Agent                                 string
	Launch                                BotLaunch
	ChatSessionID                         string
	PermissionMode                        string // "" when inheriting Settings -> Agents (Default)
	PermissionRevision                    int64  // orcad's count of agent and mode changes
	CodeWork, Questions                   string // empty when following this bot's host
	EffectiveCodeWork, EffectiveQuestions string // empty on hosts without work controls
	Paused                                bool
	FirstRun                              bool
	Notifications                         map[string]bool
	TidyUpOn                              bool
	TidyEvery, TidyAt, Folder, LookFocus  string
	WeekdaysOnly                          bool
	LookAroundOn                          bool
	LookAroundAt                          string
	LookUnavailable                       bool          // the bot's agent cannot look around
	LookWhy                               string        // why it cannot
	LookNeedsTurningOn                    bool          // saved as on elsewhere: its owner turns it on here
	ItemsStale                            string        // days a planned item may sit untouched: "3", "7" (default), "14", "30" or "never"
	Activity                              *ItemActivity // nil when the host does not supply an Activity snapshot
	WorkspaceID                           string        // the bot home's folder workspace, as orcad names workspaces ("folder:<id>")
	ProjectID                             string        // the registered project the bot is bound to, "" for none
	ProjectGrantCount                     int           // how many of that project's secrets the owner granted the bot
	Members                               []Member
	MachineID                             string // "" for this computer; remote machine ID for paired hosts
	MachineName                           string
	IsDesktop                             *bool
	IsOwnerApp                            *bool // whether this caller can perform owner-app actions (permissions, tools, webhooks)
}

// Member is a person (or, from Discord, a role) allowed to ask the bot.
type Member struct{ ID, Name, Source string }

// BotFromRecord reads one bots.list record.
func BotFromRecord(r map[string]any) Bot {
	str := func(k string) string { v, _ := r[k].(string); return v }
	b := Bot{Avatar: str("avatar"), AvatarColor: str("avatarColor"), AvatarOutfit: str("avatarOutfit"), Status: str("status"), Specialty: str("specialty"), ID: str("id"), Name: str("name"), Agent: str("agent"), ChatSessionID: str("chatSessionId"), PermissionMode: str("permissionMode")}
	b.CodeWork, b.Questions = str("codeWork"), str("questions")
	b.EffectiveCodeWork, b.EffectiveQuestions = str("effectiveCodeWork"), str("effectiveQuestions")
	if defaults, ok := r["workChoiceDefaults"].(map[string]any); ok {
		b.EffectiveCodeWork, b.EffectiveQuestions = b.CodeWork, b.Questions
		if b.CodeWork == "" {
			b.EffectiveCodeWork, _ = defaults["codeWork"].(string)
		}
		if b.Questions == "" {
			b.EffectiveQuestions, _ = defaults["questions"].(string)
		}
	}
	if rev, ok := r["permissionRevision"].(float64); ok {
		b.PermissionRevision = int64(rev)
	}
	if rev, ok := r["avatarRevision"].(float64); ok {
		b.AvatarRevision = int(rev)
	}
	if fw := str("folderWorkspaceId"); fw != "" {
		b.WorkspaceID = fw
		if !strings.HasPrefix(fw, "folder:") {
			b.WorkspaceID = "folder:" + fw
		}
	}
	b.ProjectID = str("projectId")
	if n, ok := r["projectSecretGrantCount"].(float64); ok {
		b.ProjectGrantCount = int(n)
	}
	if list, ok := r["members"].([]any); ok {
		for _, raw := range list {
			if m, ok := raw.(map[string]any); ok {
				member := Member{ID: strOf(m, "id"), Name: strOf(m, "name"), Source: strOf(m, "source")}
				if member.ID != "" {
					b.Members = append(b.Members, member)
				}
			}
		}
	}
	b.Paused, _ = r["paused"].(bool)
	b.FirstRun, _ = r["firstRun"].(bool)
	b.Folder = str("folder")
	b.TidyUpOn, b.TidyEvery, b.TidyAt = true, "night", "03:00"
	b.LookAroundAt, b.WeekdaysOnly = "every-4h", true
	// An orcad that does not say whether the agent can look is taken as able to.
	if v, ok := r["lookAroundSupported"].(bool); ok {
		b.LookUnavailable = !v
	}
	b.LookWhy = str("lookAroundWhy")
	b.LookNeedsTurningOn, _ = r["lookAroundNeedsTurningOn"].(bool)
	b.ItemsStale = "7"
	switch v := r["itemsStale"].(type) {
	case float64:
		b.ItemsStale = strconv.Itoa(int(v))
	case string:
		b.ItemsStale = v
	}
	if l, ok := r["launch"].(map[string]any); ok {
		b.Launch.Model = strOf(l, "model")
		if opts, ok := l["options"].(map[string]any); ok {
			b.Launch.Effort = strOf(opts, "effort")
			b.Launch.Fast = strOf(opts, "fastMode") == "true"
			b.Launch.ServiceTier = strOf(opts, "serviceTier")
		}
	}
	if rows, ok := r["itemActivity"].([]any); ok {
		b.Activity = readItemActivity(r, rows)
	}
	b.Notifications = map[string]bool{}
	if n, ok := r["notifications"].(map[string]any); ok {
		for k, v := range n {
			on, _ := v.(bool)
			b.Notifications[k] = on
		}
	}
	if t, ok := r["tidyUp"].(map[string]any); ok {
		if on, ok := t["on"].(bool); ok {
			b.TidyUpOn = on
		}
		if t["every"] == "week" {
			b.TidyEvery = "week"
		}
		if at, _ := t["at"].(string); at != "" {
			b.TidyAt = at
		}
	}
	if l, ok := r["lookAround"].(map[string]any); ok {
		b.LookAroundOn, _ = l["on"].(bool)
		if at, _ := l["every"].(string); at != "" {
			b.LookAroundAt = at
		}
		if w, ok := l["weekdaysOnly"].(bool); ok {
			b.WeekdaysOnly = w
		}
		b.LookFocus, _ = l["focus"].(string)
	}
	return b
}

type Question struct {
	Slot        int      `json:"slot"`
	Text        string   `json:"text"`
	Options     []string `json:"options"`
	Recommended int      `json:"recommended"`
	Multi       bool     `json:"multi"`
}

type ItemLink struct {
	Kind      string `json:"kind"`
	Ref       string `json:"ref"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Agent     string `json:"agent"`
	SessionID string `json:"sessionId"`
	Latest    string `json:"latest"`
	Name      string `json:"name"`
	Active    bool   `json:"active"`
}

type Item struct {
	UID               string     `json:"uid"`
	BotID             string     `json:"botId"`
	ChatID            string     `json:"chatId"`
	WaitingOn         string     `json:"waitingOn"`
	CloseNote         string     `json:"closeNote"`
	Version           int64      `json:"version"`
	Number            int        `json:"number"`
	Title             string     `json:"title"`
	Status            string     `json:"status"`
	Description       string     `json:"description"`
	DoneMeans         string     `json:"doneMeans"`
	Questions         []Question `json:"questions"`
	QuestionEvent     int64      `json:"questionEvent"`
	Links             []ItemLink `json:"links"`
	Stale             bool       `json:"stale"`
	LastActivityAt    int64      `json:"lastActivityAt"`
	OthersLastEventID string     `json:"othersLastEventId"`
	CreatedAt         int64      `json:"createdAt"`
	UpdatedAt         int64      `json:"updatedAt"`
	ClosedAt          *int64     `json:"closedAt"`
	SnoozedUntil      *int64     `json:"snoozedUntil"`
	OpenedAt          *int64     `json:"openedAt"`
}

type InheritedTool struct {
	Name   string
	Plugin bool
}

type Tool struct {
	Version  int
	Problem  string
	Name     string   `json:"name"`
	Detail   string   `json:"detail"`
	Kind     string   `json:"kind"`
	Pending  bool     `json:"pending"`
	Remote   bool     `json:"remote"`
	SignIn   bool     `json:"signIn"`
	SignedIn bool     `json:"signedIn"`
	Env      []string `json:"env"`
}

type HookLastCall struct {
	At             int64  `json:"at"`
	State          string `json:"state"`
	SignatureValid bool   `json:"signatureValid"`
}

type HookCall struct {
	Kind       string `json:"kind"`
	CallID     string `json:"callId"`
	ReceivedAt int64  `json:"receivedAt"`
	State      string `json:"state"`
	Sample     bool   `json:"sample"`
	RunID      string `json:"runId"`
	Reason     string `json:"reason"`
	Minute     int64  `json:"minute"`
	Count      int    `json:"count"`
}

type Hook struct {
	HookID         string         `json:"hookId"`
	AutomationID   string         `json:"automationId"`
	State          string         `json:"state"`
	URL            string         `json:"url"`
	Adapter        *string        `json:"adapter"`
	AutomationName string         `json:"automationName"`
	ResultsTo      string         `json:"resultsTo"`
	Filters        map[string]any `json:"filters"`
	LastCall       *HookLastCall  `json:"lastCall"`
	KeyGeneration  int            `json:"keyGeneration"`
	ListenerError  string         `json:"listenerError"`
	ListenerNote   string         `json:"listenerNote"`
}

type Listener struct {
	Bind      string `json:"bind"`
	PlainKeys bool   `json:"plainKeys"`
	URL       string `json:"url"`
	Error     string `json:"error"`
}

// Automation keeps the list facts for a recurring task, event rule or pending wait.
type Automation struct {
	Prompt                         string
	Enabled                        bool
	NextRunAt                      int64
	ID                             string
	Name                           string
	Precheck                       string
	CreatedAt, Deadline, LastRunAt int64
	Wait, Scheduled                bool
	When, Events                   string
	LastRunID, Outcome             string
	OutcomeTone                    uikit.Tone
	Running                        bool
}

// Detail is what the selected bot's page shows, loaded from orcad.
type Detail struct {
	Look         LookState
	Memory       []MemoryRow
	Chats        []Chat
	Suggestions  []Suggestion
	Work         []Work
	Items        []Item
	ClosedTotal  int
	ClosedCursor string
	closedPages  *closedPages
	Tools        []Tool
	Inherited    []InheritedTool
	HostServers  *bool
	ToolsError   string
	Hooks        []Hook
	Listener     Listener
	Automations  []Automation
}

// State is touched through Rev after a change made outside the package.
type State struct {
	Rev   rx.Rev
	Panel DetailPanel
	LocalState
	Bots        []Bot
	SelectedID  string
	Tab         int
	Details     map[string]*Detail
	Loading     bool
	Err         string
	Unavailable string // why this machine's bots can't be managed from here
	Busy        map[string]bool
	Revealed    map[string]string    // hook id -> key shown this once
	NewKeys     map[string]string    // hook id -> generated key shown this once
	KeysShownAt map[string]time.Time // hook id -> when its key was shown
	IsDesktop   bool                 // orcad knows this GOrca as the owner's app (else: the phone does these)
	Applied     uint64               // the newest refresh taken in, so an older one never overwrites it

	ListenerDraft  string
	PrecheckDrafts map[string]string // automation id -> command
	Editing        string            // "SOUL.md" or "MEMORY.md" while its editor is open
	// PermPending is bot id -> the permission mode asked for and not yet saved.
	PermPending map[string]string
}

func NewState() *State {
	return &State{Panel: newDetailPanel(), LocalState: LocalState{Drafts: map[string]string{}, Asks: map[string]string{}}, IsDesktop: true, KeysShownAt: map[string]time.Time{}, Details: map[string]*Detail{}, Busy: map[string]bool{}, Revealed: map[string]string{}, NewKeys: map[string]string{}, PrecheckDrafts: map[string]string{}}
}

func (s *State) Selected() *Bot { return s.byID(s.SelectedID) }

func (s *State) byID(id string) *Bot {
	for i := range s.Bots {
		if s.Bots[i].ID == id {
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

// BotIsDesktop reports whether local-desktop-only owner actions on b can run from here.
func (s *State) BotIsDesktop(b Bot) bool {
	if !s.IsDesktop {
		return false
	}
	if b.IsDesktop != nil {
		return *b.IsDesktop
	}
	return true
}

// CanChangeBotPermissions reports whether this connection has owner-app authority on b's host.
// For older remote runtimes that do not emit isOwnerApp on bots.list yet, this stays true until
// a refusal teaches the client that the pairing predates owner-app confirmation.
func (s *State) CanChangeBotPermissions(b Bot) bool {
	if b.IsOwnerApp != nil {
		return *b.IsOwnerApp
	}
	if b.MachineID == "" {
		return s.BotIsDesktop(b)
	}
	return true
}

// SetBots replaces the list, keeping the selection when it still exists.
func (s *State) SetBots(list []Bot) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name)
		if a != b {
			return a < b
		}
		ma, mb := strings.ToLower(list[i].MachineName), strings.ToLower(list[j].MachineName)
		if ma != mb {
			return ma < mb
		}
		return list[i].ID < list[j].ID
	})
	s.Bots = list
	if s.Selected() == nil {
		s.ChatID, s.Editing, s.Confirm = "", "", ""
		s.SelectedID = ""
		if len(list) > 0 {
			s.SelectedID = list[0].ID
		}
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
	Seq         uint64
	IsDesktop   bool
	Bots        []Bot
	Details     map[string]*Detail
	Automations map[string][]Automation // by bot; nil when not read
	Listener    *Listener
	Layout      *SidebarLayout // the saved sidebar layout; nil when none was read or saved
	LayoutRead  bool           // Layout is an answer (even an empty one), not a failed read
}

// Apply takes a reload in unless a newer one already was; true when it did.
func (s *State) Apply(r Refresh) bool {
	if r.Seq <= s.Applied {
		return false
	}
	s.Applied = r.Seq
	if r.LayoutRead {
		s.ApplySidebarLayout(r.Layout)
	}
	s.IsDesktop = r.IsDesktop
	s.SetBots(r.Bots)
	prunePictures(r.Bots)
	next := make(map[string]*Detail, len(r.Bots))
	for _, b := range r.Bots {
		d := &Detail{}
		if old := s.Details[b.ID]; old != nil {
			*d = *old
		}
		if nd := r.Details[b.ID]; nd != nil {
			d.Memory = nd.Memory
			d.Look = nd.Look
			d.Chats, d.Suggestions, d.Work = nd.Chats, nd.Suggestions, nd.Work
			d.Tools, d.Hooks = nd.Tools, nd.Hooks
			d.refreshItems(nd)
			d.Inherited, d.HostServers, d.ToolsError = nd.Inherited, nd.HostServers, nd.ToolsError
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
	if it := s.Panel.linked; it != nil {
		if listed := findItem(s.Detail(it.BotID), it.Number); listed != nil && listed.Version >= it.Version {
			s.Panel.linked = nil
		}
	}
	return true
}

func strOf(m map[string]any, k string) string { v, _ := m[k].(string); return v }

// LookState is what a bot's Look around is doing, as orcad's activity answer says.
type LookState struct {
	Read    bool // the answer was read
	Failed  bool // reading it failed: nothing is known, which is not the same as nothing to show
	Running bool
	// Times are Unix milliseconds; zero means never or none.
	LastLookedAt, TookMs, NextAt int64
	// Error is what went wrong on the last look, or why Look around turned itself off.
	Error string
	// Notice is why a look was skipped (a daily limit): not a failure.
	Notice string
}
