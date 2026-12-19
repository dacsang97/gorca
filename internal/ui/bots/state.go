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

	"github.com/egoist/mygo/ui"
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

var TabNames = []string{"Home", "Chats", "Items", "Automations", "Connectors", "Approvals", "Settings"}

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
	ID                     string
	Name                   string
	Agent                  string
	ChatSessionID          string
	PermissionMode         string
	Paused                 bool
	FirstRun               bool
	Notifications          map[string]bool
	TidyUpOn               bool
	LookAroundOn           bool
	LookAroundAt           string
	HostMcp                bool
	ItemsStale             string // days a planned item may sit untouched: "3", "7" (default), "14", "30" or "never"
	Model                  string
	Effort                 string
	TidyUpEvery            string // "night" or "week"
	TidyUpAt               string // local HH:MM, default "03:00"
	LookAroundEvery        string
	LookAroundWeekdaysOnly bool
	LookAroundFocus        string
	MemoryAutoUnfold       bool
	SkillProjects          []string
	WorkspaceID            string          // the bot home's folder workspace, as orcad names workspaces ("folder:<id>")
	Avatar                 string          // mascot:<id>, upload:<version>, an emoji or ""
	AvatarColor            string          // mascot tile color (#rrggbb), "" for the mascots' sky blue
	AvatarOutfit           string          // what the mascot wears ("" for nothing)
	Status                 string          // "home_missing" when its folder workspace is gone
	Specialty              string          // its purpose, read from SOUL.md
	HomePath               string          // absolute home folder on this computer, when it exists
	ProjectID              string          // the registered project the bot is bound to, "" for none
	ProjectGrantCount      int             // how many project secrets the owner granted this bot
	Members                []BotMember     // Who can ask, from the bot record's members
	CancelledWaits         []CancelledWait // waits cancelled while still waiting (bot-cancelled-waits)
	HostID                 string          // "local" until paired hosts land (phase 8)
	UsageStop              *UsageStop      // set when its agent hit its usage limit
	TurnedOff              string          // a home line when failed looks/tidy-ups turn themselves off
}

// BotFromRecord reads one bots.list record.
func BotFromRecord(r map[string]any) Bot {
	str := func(k string) string { v, _ := r[k].(string); return v }
	b := Bot{ID: str("id"), Name: str("name"), Agent: str("agent"), ChatSessionID: str("chatSessionId"), PermissionMode: str("permissionMode"),
		Avatar: str("avatar"), AvatarColor: str("avatarColor"), AvatarOutfit: str("avatarOutfit"), Status: str("status"), Specialty: str("specialty"), HomePath: str("homePath"), ProjectID: str("projectId")}
	if n, ok := r["projectSecretGrantCount"].(float64); ok && n > 0 {
		b.ProjectGrantCount = int(n)
	}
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
	b.Members = MembersFromRecord(r["members"])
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
	b.Model, _ = r["model"].(string)
	b.Effort, _ = r["effort"].(string)
	b.TidyUpEvery, b.TidyUpAt = "night", "03:00"
	if t, ok := r["tidyUp"].(map[string]any); ok {
		if v, _ := t["every"].(string); v == "week" {
			b.TidyUpEvery = v
		}
		if v, _ := t["at"].(string); v != "" {
			b.TidyUpAt = v
		}
	}
	b.LookAroundEvery, b.LookAroundWeekdaysOnly = "every-4h", true
	if l, ok := r["lookAround"].(map[string]any); ok {
		if v, _ := l["every"].(string); v != "" {
			b.LookAroundEvery = v
		}
		if v, ok := l["weekdaysOnly"].(bool); ok {
			b.LookAroundWeekdaysOnly = v
		}
		b.LookAroundFocus, _ = l["focus"].(string)
	}
	b.MemoryAutoUnfold, _ = r["memoryAutoUnfold"].(bool)
	if list, ok := r["skillProjects"].([]any); ok {
		for _, v := range list {
			if id, ok := v.(string); ok && id != "" {
				b.SkillProjects = append(b.SkillProjects, id)
			}
		}
	}
	b.CancelledWaits = ParseCancelledWaits(r["cancelledWaits"])
	b.HostID = str("hostId")
	if b.HostID == "" {
		b.HostID = "local"
	}
	b.UsageStop = ParseUsageStop(r["usageLimit"])
	if v, ok := r["turnedOff"].(string); ok {
		b.TurnedOff = v
	}
	return b
}

type Question struct {
	Text        string   `json:"text"`
	Options     []string `json:"options"`
	Recommended int      `json:"recommended"`
}

type Item struct {
	UID           string     `json:"uid"`
	Number        int        `json:"number"`
	Title         string     `json:"title"`
	Status        string     `json:"status"`
	Description   string     `json:"description"`
	DoneMeans     string     `json:"doneMeans"`
	Questions     []Question `json:"questions"`
	QuestionEvent int64      `json:"questionEvent"`
	Stale         bool       `json:"stale"`
	WaitingOn     string     `json:"waitingOn"`
	Version       int64      `json:"version"`
	SnoozedUntil  int64      `json:"snoozedUntil"`
	Links         []ItemLink `json:"links"`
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
	Version  int      `json:"version"`
	AddedAt  int64    `json:"addedAt"`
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

// Automation is one of the bot's automations, as its precheck card and Automations tab show it.
type Automation struct {
	ID        string
	Name      string
	Precheck  string
	Prompt    string
	BotID     string
	Enabled   bool
	RRule     string
	DTStart   int64
	NextRunAt int64
	LastRunAt int64
	RunsIn    string
	ResultsTo string
	OnceBy    int64
	IsBot     bool
	Triggers  []AutomationTrigger // the events that start it (`on`)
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
	// Phase 4: local shares, the prepared share candidate, open offer cards.
	Shares         []OwnedShare
	ShareCandidate *ShareCandidate
	Offers         []BotOffer

	// Chats tab (phase 5): the chat tree, own side chats and unseen counts loaded by loadChatsTab.
	ChatTree ChatTree
	ChatRows ChatRows
	Unseen   Unseen
	Loaded   map[string]bool // tab name -> per-bot data for that tab was loaded

	// Phase 7: automation runs, memory history, tidy-up view, skills, look-around Up next,
	// tool details/problems/sign-in state and loaded SOUL.md/MEMORY.md home files.
	AutomationRuns map[string][]AutomationRun
	MemoryHistory  []MemoryRow
	memoryExpanded map[string]bool
	MemoryTopics   *MemoryTopicFiles
	TidyUp         *TidyUpView
	Skills         *SkillScan
	SkillReview    *skillReviewDialog
	UpNext         *UpNext
	UpNextUnseen   int
	ToolDetails    map[string]ToolDetails
	ToolProblems   map[string]ToolProblem
	SignInStatus   map[string]SignInStatus
	InheritedTools []string
	HomeFiles      map[string]*HomeFile
	HomeBufs       map[string]*ui.TextBuffer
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

	// Phase 2: New bot dialog, templates, avatar, import wizard, delete confirm.
	NewBotOpen               bool
	NewBot                   NewBotDraft
	NewBotErr                string
	NewBotBusy               bool
	NewBotAvatar             ui.ImageSource // decoded preview of the chosen picture
	NewBotMascotOpen         bool
	TemplateOpen             bool
	Templates                []BotTemplateGroup
	TemplatesErr             string
	TemplateQuery            string
	TemplateCategory         string // "" means All
	TemplateSelected         string // selected template id (remembered between opens)
	TemplateInPlace          bool   // narrow layout: detail replaces the list
	TemplateFromLink         bool
	TemplateLinkDraft        string
	TemplateLinkErr          string
	templateRevealSelection  bool
	newBotReturnsToTemplates bool
	Suggested                []BotTemplate // flat ranked results from bots.templates.suggest
	ImportOpen               bool
	ImportStep               int // 0 sources, 1 plan, 2 done
	ImportSources            []ImportSource
	ImportErr                string
	ImportBusy               bool
	ImportPick               ImportPick
	ImportName               string
	ImportResult             ImportResult
	DeleteConfirmOpen        bool
	DeleteTargetID           string
	DeleteFolder             bool
	DeleteBusy               bool
	PurposeDraft             string
	settingsPicture          *settingsPictureDraft
	// SettingsPanelClosed hides the persistent Settings panel (open by default); PanelSection is the
	// drilled-in section key, "" for the overview.
	SettingsPanelClosed bool
	// PanelDrawerOpen shows the Settings panel as a drawer over the page in a narrow window.
	PanelDrawerOpen bool
	// DeleteAutomationID is the automation whose Delete is waiting for its confirm click.
	DeleteAutomationID string
	// BotOrder is the owner's sidebar order (bot ids); bots it lacks follow in list order.
	BotOrder            []string
	sidebarLayoutLoaded bool
	PanelSection        string
	itemsStaleMenu      string
	PurposeDraftFor     string
	Avatars             map[string]ui.ImageSource // bot id -> decoded avatar.png

	// Connectors tab (phase 3): add-dialog state and per-service draft inputs (never secrets shown).
	AddConnectorOpen bool
	ConnectorDrafts  map[string]string

	// Phase 4: who-can-ask requests, drafts and share errors.
	AccessRequests  []AccessRequest
	AccessConfirmID string
	AccessErr       string
	AccessBusy      bool
	MemberDraftID   string
	MemberDraftName string
	MemberDraftSrc  string
	ShareErr        string
	OfferErr        string

	// Phase 6 (sidebar, chats tree, groups, workers/activity, hand-to-bot); kept in its own file.
	P6 *Phase6State

	// Phase 8: paired hosts, host status and held asks (phase 8).
	Hosts      []HostOption
	HostStatus map[string]HostStatus

	// Phase 7: focus/drafts for items, automations, memory, tools and per-bot settings.
	GlobalSettings    *GlobalSettings
	FocusAutomationID string
	AutomationsAll    bool
	MemoryTab         string // "facts" or "history"
	MemoryAddDraft    string
	ItemAnswerDraft   map[string]string
	ItemCommentDraft  map[string]string
	ItemLinkDraft     map[string]string
	ToolsAddOpen      bool
	ToolDraftSource   string
	ToolDraftName     string
	ToolPasteDraft    string
	ToolErr           string
	ToolEditName      string
	ToolEditSource    string
	ToolDetailsFor    string
	ToolFinishDraft   map[string]string
	ModelDraft        string
	ModelDraftFor     string
	FocusDraft        string
	FocusDraftFor     string
}

// NewBotDraft is what the New bot dialog has filled in when Create is clicked.
type NewBotDraft struct {
	Name           string
	HostID         string // "local" (default) or a paired host id
	Purpose        string
	Agent          string
	PermissionMode string
	TemplateID     string
	Watches        string
	Does           string
	Reports        string
	Skills         []string // template skills the owner kept (empty when not from a template)
	Avatar         string   // mascot:<id>, an emoji or ""
	AvatarColor    string   // mascot tile color (#rrggbb), "" for the mascots' sky blue
	AvatarOutfit   string   // what the mascot wears ("" for nothing)
	AvatarBase64   string   // chosen picture, uploaded once the bot exists
}

// BotTemplateSchedule is one schedule a template suggests, made turned off.
type BotTemplateSchedule struct {
	ID     string `json:"id"`
	When   string `json:"when"`
	What   string `json:"what"`
	RRule  string `json:"rrule"`
	Prompt string `json:"prompt"`
}

// BotTemplateEvent is an event automation a template offers in its first chat.
type BotTemplateEvent struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Event  string `json:"event"`
	Prompt string `json:"prompt"`
}

// BotTemplate is one entry of bots.templates.list / suggest.
type BotTemplate struct {
	ID         string                `json:"id"`
	Category   string                `json:"category"`
	Name       string                `json:"name"`
	Line       string                `json:"line"`
	FirstChat  string                `json:"firstChat"`
	Mascot     string                `json:"mascot"`
	Watches    string                `json:"watches"`
	Does       string                `json:"does"`
	Reports    string                `json:"reports"`
	Connectors []string              `json:"connectors"`
	Schedules  []BotTemplateSchedule `json:"schedules"`
	Events     []BotTemplateEvent    `json:"events"`
	Skills     []string              `json:"skills"`
	NeedsSetup string                `json:"needsSetup"`
	Example    []string              `json:"example"`
}

// BotTemplateGroup is one category of the template gallery.
type BotTemplateGroup struct {
	Category  string        `json:"category"`
	Label     string        `json:"label"`
	Templates []BotTemplate `json:"templates"`
}

// TemplateGroupsFrom reads bots.templates.list's answer.
func TemplateGroupsFrom(v any) []BotTemplateGroup {
	var raw struct {
		Groups    []BotTemplateGroup `json:"groups"`
		Templates []BotTemplate      `json:"templates"`
	}
	DecodeInto(v, &raw)
	if len(raw.Groups) > 0 {
		return raw.Groups
	}
	if len(raw.Templates) > 0 {
		return []BotTemplateGroup{{Category: "all", Label: "All templates", Templates: raw.Templates}}
	}
	return nil
}

// TemplatesFrom reads a flat template list (bots.templates.suggest's answer).
func TemplatesFrom(v any) []BotTemplate {
	var raw struct {
		Templates []BotTemplate `json:"templates"`
	}
	DecodeInto(v, &raw)
	return raw.Templates
}

// ImportSource is one app's bots found on this computer (bots.import.sources).
type ImportSource struct {
	App  string            `json:"app"`
	Home string            `json:"home"`
	Bots []ImportSourceBot `json:"bots"`
}

// ImportSourceBot is one bot in an ImportSource.
type ImportSourceBot struct {
	Agent        string         `json:"agent"`
	RuntimeAgent string         `json:"runtimeAgent"`
	Name         string         `json:"name"`
	Path         string         `json:"path"`
	AbsolutePath string         `json:"absolutePath"`
	ImportedAs   map[string]any `json:"importedAs"`
}

// ImportPick names the bot the import wizard will bring over.
type ImportPick struct {
	App        string
	Path       string
	Agent      string
	Name       string
	ImportedAs map[string]any
}

// ImportResult is what the import wizard's Done step shows.
type ImportResult struct {
	BotID      string
	BotName    string
	Copied     []string
	Skipped    []string
	SkillFiles []string
	Message    string
}

func NewState() *State {
	return &State{IsDesktop: true, KeysShownAt: map[string]time.Time{}, Details: map[string]*Detail{}, Busy: map[string]bool{}, Revealed: map[string]string{}, NewKeys: map[string]string{}, PrecheckDrafts: map[string]string{}, Avatars: map[string]ui.ImageSource{}, ConnectorDrafts: map[string]string{}, P6: NewPhase6State()}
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
	if b := s.Selected(); b != nil && s.PurposeDraftFor != b.ID {
		s.PurposeDraft, s.PurposeDraftFor = b.Specialty, b.ID
	}
}

// ---------- Phase 2: New bot, templates, avatar, import, delete ----------

// NewBotNameMax matches orcad's botNameMaxLength.
const NewBotNameMax = 64

// OpenNewBot opens the New bot dialog with a fresh draft: the default agent from
// bots.agentChoices and its first offered permission mode.
func (s *State) OpenNewBot() {
	s.openFreshNewBot()
	s.newBotReturnsToTemplates = false
	s.TemplateQuery, s.Suggested = "", nil
	s.TemplateCategory, s.TemplateInPlace = "", false
	s.CloseTemplateFromLink()
}

func (s *State) openFreshNewBot() {
	agent, perm := "", "default"
	if s.AgentChoices != nil {
		if s.AgentChoices.DefaultAgent != "" {
			agent = s.AgentChoices.DefaultAgent
		} else if len(s.AgentChoices.Agents) > 0 {
			agent = s.AgentChoices.Agents[0]
		}
		if modes := s.AgentChoices.PermissionModes[agent]; len(modes) > 0 {
			perm = modes[0]
		}
	}
	s.NewBot = NewBotDraft{HostID: "local", Agent: agent, PermissionMode: perm, Avatar: "mascot:" + PickableMascotIDs[0]}
	s.NewBotErr, s.NewBotBusy, s.NewBotAvatar = "", false, nil
	s.NewBotMascotOpen = false
	s.NewBotOpen = true
}

// ResetNewBot clears the draft once the bot was created or the dialog closed.
func (s *State) ResetNewBot() {
	s.NewBot = NewBotDraft{}
	s.NewBotErr, s.NewBotBusy, s.NewBotAvatar = "", false, nil
	s.NewBotMascotOpen = false
	s.TemplateOpen, s.TemplateInPlace = false, false
	s.newBotReturnsToTemplates, s.templateRevealSelection = false, false
	s.CloseTemplateFromLink()
}

func (s *State) dismissNewBot() {
	back, inPlace := s.newBotReturnsToTemplates, s.TemplateInPlace
	s.ResetNewBot()
	s.TemplateOpen = back
	s.TemplateInPlace = back && inPlace
	s.templateRevealSelection = back
}

// NewBotCanCreate reports whether the Create button may call bots.create: a non-empty name of at
// most NewBotNameMax characters, and no create already in flight.
func (s *State) NewBotCanCreate() bool {
	name := strings.TrimSpace(s.NewBot.Name)
	return name != "" && len([]rune(name)) <= NewBotNameMax && !s.NewBotBusy
}

// NewBotPermissionModes is the selected agent's offered modes, falling back to "default".
func (s *State) NewBotPermissionModes() []string {
	modes := s.PermissionModesFor(s.NewBot.Agent)
	if len(modes) == 0 {
		if s.NewBot.PermissionMode != "" {
			return []string{s.NewBot.PermissionMode}
		}
		return []string{"default"}
	}
	return modes
}

// ApplyTemplate fills the draft from a template: its free name when none was typed, its purpose
// line, its abilities and its mascot picture. Template skills are kept by default so the backend
// can write them into the new bot's home. Template schedules are saved disabled.
func (s *State) ApplyTemplate(tpl BotTemplate) {
	s.ensureNewBotDraft()
	s.NewBot.TemplateID = tpl.ID
	if strings.TrimSpace(s.NewBot.Name) == "" {
		taken := make([]string, 0, len(s.Bots))
		for _, b := range s.Bots {
			taken = append(taken, b.Name)
		}
		s.NewBot.Name = FreeBotName(tpl.Name, taken)
	}
	s.NewBot.Purpose = tpl.Line
	s.NewBot.Watches, s.NewBot.Does, s.NewBot.Reports = tpl.Watches, tpl.Does, tpl.Reports
	s.NewBot.Skills = append([]string{}, tpl.Skills...)
	if tpl.Mascot != "" && IsMascotID(tpl.Mascot) {
		s.NewBot.Avatar = "mascot:" + tpl.Mascot
		s.NewBot.AvatarColor, s.NewBot.AvatarOutfit, s.NewBot.AvatarBase64 = "", "", ""
		s.NewBotAvatar = nil
	}
	s.finishTemplateDraft()
}

func (s *State) finishTemplateDraft() {
	s.newBotReturnsToTemplates = s.TemplateOpen
	s.NewBotOpen = true
	s.NewBotMascotOpen = false
	s.TemplateOpen = false
	s.CloseTemplateFromLink()
}

// ensureNewBotDraft initialises the draft when a template is applied without opening New bot first.
func (s *State) ensureNewBotDraft() {
	if s.NewBot.HostID == "" && s.NewBot.Agent == "" && s.NewBot.Name == "" && s.NewBot.TemplateID == "" {
		s.openFreshNewBot()
	}
}

// BlankBotFromTemplates closes the template dialog and opens a fresh, empty New bot draft.
func (s *State) BlankBotFromTemplates() {
	s.openFreshNewBot()
	s.finishTemplateDraft()
}

// OpenTemplates opens the template gallery.
func (s *State) OpenTemplates() {
	s.TemplateOpen = true
	s.TemplateInPlace = false
	s.CloseTemplateFromLink()
	s.TemplateQuery, s.Suggested = "", nil
	s.templateRevealSelection = true
}

// SetTemplates replaces the loaded template catalog.
func (s *State) SetTemplates(groups []BotTemplateGroup, errMsg string) {
	s.Templates, s.TemplatesErr = groups, errMsg
}

// SetSuggested replaces the ranked suggest results.
func (s *State) SetSuggested(tpls []BotTemplate) { s.Suggested = tpls }

// OpenImport opens the import wizard at the sources step.
func (s *State) OpenImport() {
	s.ImportOpen, s.ImportStep = true, 0
	s.ImportErr, s.ImportPick, s.ImportName, s.ImportResult = "", ImportPick{}, "", ImportResult{}
}

// SetImportSources fills the sources step and stops its loading state.
func (s *State) SetImportSources(sources []ImportSource, errMsg string) {
	s.ImportSources, s.ImportErr, s.ImportBusy = sources, errMsg, false
}

// PickImportSource moves the wizard from sources to the plan step for one found bot.
func (s *State) PickImportSource(src ImportSource, b ImportSourceBot) {
	s.ImportPick = ImportPick{App: src.App, Path: b.AbsolutePath, Agent: b.Agent, Name: b.Name, ImportedAs: b.ImportedAs}
	s.ImportName = b.Name
	s.ImportErr = ""
	s.ImportStep = 1
}

// SetImportResult moves the wizard to the done step.
func (s *State) SetImportResult(res ImportResult) {
	s.ImportResult = res
	s.ImportBusy, s.ImportErr = false, ""
	s.ImportStep = 2
}

// SetBotAvatar decodes and remembers one bot's uploaded PNG for its row.
func (s *State) SetBotAvatar(botID string, pngBytes []byte) {
	if len(pngBytes) == 0 {
		delete(s.Avatars, botID)
		return
	}
	src, err := ui.DecodeImage(pngBytes)
	if err != nil {
		return
	}
	if s.Avatars == nil {
		s.Avatars = map[string]ui.ImageSource{}
	}
	s.Avatars[botID] = src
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
	Seq            uint64
	IsDesktop      bool
	Bots           []Bot
	AgentChoices   *AgentChoices // shared; nil when not read
	Details        map[string]*Detail
	Automations    map[string][]Automation // by bot; nil when not read
	Unseen         map[string]int          // bot id -> Up next unseen count; nil when not read
	GlobalSettings *GlobalSettings
	HomeFiles      map[string]map[string]string // bot id -> file -> disk text (read-only load)
	Listener       *Listener
	Templates      []BotTemplateGroup // shared template catalog; nil when not read
	AccessRequests []AccessRequest    // nil when not read
	Shares         []OwnedShare       // nil when not read
	Hosts          []HostOption       // configured computers; nil when not read
	HostStatus     map[string]HostStatus
	Layout         *SidebarLayout // the saved sidebar order and folds; nil when none or not read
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
	if r.Templates != nil {
		s.Templates, s.TemplatesErr = r.Templates, ""
	}
	if r.GlobalSettings != nil {
		s.GlobalSettings = r.GlobalSettings
	}
	if r.AccessRequests != nil {
		s.AccessRequests = r.AccessRequests
	}
	if r.Hosts != nil {
		s.Hosts = r.Hosts
	}
	if r.HostStatus != nil {
		s.HostStatus = r.HostStatus
	}
	s.LoadSidebarLayout(r.Layout)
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
			d.Skills = nd.Skills
			if nd.MemoryHistory != nil {
				d.MemoryHistory = nd.MemoryHistory
			}
			if nd.MemoryTopics != nil {
				d.MemoryTopics = nd.MemoryTopics
			}
			if nd.TidyUp != nil {
				d.TidyUp = nd.TidyUp
			}
			for file, snapshot := range nd.HomeFiles {
				if snapshot.Loaded {
					d.SetHomeFile(file, snapshot.Disk)
				}
				d.HomeFile(file).Err = snapshot.Err
			}
			if nd.TabLoaded(TabConnectors) || len(nd.Connectors) > 0 {
				d.Connectors = nd.Connectors
			}
			d.Offers, d.ShareCandidate = nd.Offers, nd.ShareCandidate
			if nd.Shares != nil {
				d.Shares = nd.Shares
			}
			if nd.TabLoaded(TabChats) || len(nd.ChatTree.Chats) > 0 || len(nd.ChatRows) > 0 || len(nd.Unseen) > 0 {
				d.ChatTree, d.ChatRows, d.Unseen = nd.ChatTree, nd.ChatRows, nd.Unseen
			}
			for k, v := range nd.Loaded {
				d.Loaded[k] = v
			}
		}
		if r.Shares != nil {
			d.Shares = SharesForBot(r.Shares, b.ID)
		}
		if r.Automations != nil {
			d.Automations = r.Automations[b.ID]
		}
		if r.Listener != nil {
			d.Listener = *r.Listener
		}
		if r.Unseen != nil {
			d.UpNextUnseen = r.Unseen[b.ID]
		}
		if files, ok := r.HomeFiles[b.ID]; ok {
			for file, text := range files {
				d.SetHomeFile(file, text)
			}
		}
		next[b.ID] = d
	}
	s.Details = next
	return true
}
