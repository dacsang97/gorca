package bots

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ItemLink is one link on an item: chat:<id>, worktree:<id>, dispatch:<id>, automation:<id>,
// a pull request URL, another URL or a file path.
type ItemLink struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// AutomationRun is one row in an automation's run history (automation.runs).
type AutomationRun struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	RunNumber    int    `json:"runNumber"`
	Status       string `json:"status"`
	Trigger      string `json:"trigger"`
	ScheduledFor int64  `json:"scheduledFor"`
	StartedAt    int64  `json:"startedAt"`
	CreatedAt    int64  `json:"createdAt"`
	Error        string `json:"error"`
	ErrorCode    string `json:"errorCode"`
}

// ParseAutomationRecord reads one automation.list record into the UI's Automation.
func ParseAutomationRecord(rec map[string]any) Automation {
	str := func(k string) string { v, _ := rec[k].(string); return v }
	a := Automation{ID: str("id"), Name: str("name"), Prompt: str("prompt"), RRule: str("rrule"), IsBot: rec["bot"] != nil}
	a.Enabled, _ = rec["enabled"].(bool)
	if pc, ok := rec["precheck"].(map[string]any); ok {
		a.Precheck, _ = pc["command"].(string)
	}
	for key, out := range map[string]*int64{"dtstart": &a.DTStart, "nextRunAt": &a.NextRunAt, "lastRunAt": &a.LastRunAt, "createdAt": nil} {
		if out == nil {
			continue
		}
		if v, ok := rec[key].(float64); ok {
			*out = int64(v)
		}
	}
	if bot, ok := rec["bot"].(map[string]any); ok {
		a.BotID, _ = bot["botId"].(string)
		a.RunsIn, _ = bot["runsIn"].(string)
		a.ResultsTo, _ = bot["resultsTo"].(string)
		if a.RunsIn == "" {
			a.RunsIn = "new"
		}
		if a.ResultsTo == "" {
			a.ResultsTo = "chat"
		}
	}
	a.Triggers = parseAutomationTriggers(rec["on"])
	if once, ok := rec["once"].(map[string]any); ok {
		if by, ok := once["by"].(float64); ok {
			a.OnceBy = int64(by)
		}
	}
	return a
}

// ParseAutomationRuns reads automation.runs's answer.
func ParseAutomationRuns(v any) []AutomationRun {
	var raw struct {
		Runs []AutomationRun `json:"runs"`
	}
	DecodeInto(v, &raw)
	if raw.Runs == nil {
		raw.Runs = []AutomationRun{}
	}
	return raw.Runs
}

// MemoryRow is one change to MEMORY.md from bots.memory.history.
type MemoryRow struct {
	ID       string `json:"id"`
	At       int64  `json:"at"`
	ByKind   string `json:"-"`
	ByOf     string `json:"-"`
	Undoable bool   `json:"undoable"`
	Added    []string
	Removed  []string
}

// ParseMemoryHistory reads bots.memory.history's rows.
func ParseMemoryHistory(v any) []MemoryRow {
	var raw struct {
		Rows []struct {
			ID string `json:"id"`
			At int64  `json:"at"`
			By struct {
				Kind string `json:"kind"`
				Of   string `json:"of"`
			} `json:"by"`
			Change struct {
				Added []struct {
					Line string `json:"line"`
				} `json:"added"`
				Removed []struct {
					Line string `json:"line"`
				} `json:"removed"`
			} `json:"change"`
			Undoable bool `json:"undoable"`
		} `json:"rows"`
	}
	DecodeInto(v, &raw)
	out := make([]MemoryRow, 0, len(raw.Rows))
	for _, r := range raw.Rows {
		m := MemoryRow{ID: r.ID, At: r.At, ByKind: r.By.Kind, ByOf: r.By.Of, Undoable: r.Undoable}
		for _, add := range r.Change.Added {
			m.Added = append(m.Added, add.Line)
		}
		for _, rem := range r.Change.Removed {
			m.Removed = append(m.Removed, rem.Line)
		}
		out = append(out, m)
	}
	return out
}

// TidyUpSummary is what the last tidy-up moved, merged and skipped.
type TidyUpSummary struct {
	At      int64    `json:"at"`
	TookMs  int64    `json:"tookMs"`
	Chats   int      `json:"chats"`
	RowID   string   `json:"rowId"`
	Moved   int      `json:"moved"`
	Merged  int      `json:"merged"`
	Skipped []string `json:"skipped"`
	Undone  bool     `json:"undone"`
}

// TidyUpView is bots.tidyUp.get's answer.
type TidyUpView struct {
	On        bool
	Every     string
	At        string
	Running   bool
	TurnedOff string
	Error     string
	Last      *TidyUpSummary
}

// ParseTidyUpView reads bots.tidyUp.get.
func ParseTidyUpView(v any) *TidyUpView {
	var raw struct {
		TidyUp *struct {
			Setting struct {
				On    bool   `json:"on"`
				Every string `json:"every"`
				At    string `json:"at"`
			} `json:"setting"`
			Last      *TidyUpSummary `json:"last"`
			Running   bool           `json:"running"`
			TurnedOff *string        `json:"turnedOff"`
			Error     *string        `json:"error"`
		} `json:"tidyUp"`
	}
	DecodeInto(v, &raw)
	if raw.TidyUp == nil {
		return nil
	}
	t := raw.TidyUp
	out := &TidyUpView{On: t.Setting.On, Every: t.Setting.Every, At: t.Setting.At, Running: t.Running, Last: t.Last}
	if t.TurnedOff != nil {
		out.TurnedOff = *t.TurnedOff
	}
	if t.Error != nil {
		out.Error = *t.Error
	}
	if out.Every == "" {
		out.Every = "night"
	}
	if out.At == "" {
		out.At = "03:00"
	}
	return out
}

// SkillInfo is one skill in the scanner's answer.
type SkillInfo struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Folder      string   `json:"folder"`
	LoadedBy    []string `json:"loadedBy"`
}

// SkillProjectView is one linked project and the skills found in it.
type SkillProjectView struct {
	RepoID       string      `json:"repoId"`
	Name         string      `json:"name"`
	Status       string      `json:"status"`
	SkillsDir    string      `json:"skillsDir"`
	Skills       []SkillInfo `json:"skills"`
	ReviewStatus string      `json:"reviewStatus"`
	Bound        bool        `json:"bound"` // the project the bot is bound to
}

// OwnSkillsView is a bot's own skills and the ones left out.
type OwnSkillsView struct {
	SkillsDir string      `json:"skillsDir"`
	Skills    []SkillInfo `json:"skills"`
	AgentOnly []SkillInfo `json:"agentOnly"`
	Skipped   []string    `json:"skipped"`
}

// SkillScan is bots.skillProjects.scan's answer.
type SkillScan struct {
	Projects  []SkillProjectView `json:"projects"`
	Available []SkillProjectView `json:"availableProjects"`
	Own       *OwnSkillsView     `json:"own"`
}

// SkillProjectReview is the exact skill text the owner may approve for a bot.
type SkillProjectReview struct {
	RepoID string `json:"repoId"`
	Name   string `json:"name"`
	Digest string `json:"digest"`
	Skills []struct {
		Path string `json:"path"`
		Name string `json:"name"`
		Body string `json:"body"`
	} `json:"skills"`
	Skipped []string `json:"skipped"`
}

// ParseSkillScan reads bots.skillProjects.scan.
func ParseSkillScan(v any) *SkillScan {
	var out SkillScan
	DecodeInto(v, &out)
	if out.Projects == nil {
		out.Projects = []SkillProjectView{}
	}
	for i := range out.Projects {
		if out.Projects[i].Skills == nil {
			out.Projects[i].Skills = []SkillInfo{}
		}
	}
	if out.Own != nil {
		if out.Own.Skills == nil {
			out.Own.Skills = []SkillInfo{}
		}
		if out.Own.AgentOnly == nil {
			out.Own.AgentOnly = []SkillInfo{}
		}
		if out.Own.Skipped == nil {
			out.Own.Skipped = []string{}
		}
	}
	return &out
}

// UpNextState is the small state block of bots.activity's upNext.
type UpNextState struct {
	Running      bool   `json:"running"`
	SeenAt       int64  `json:"seenAt"`
	LastLookedAt int64  `json:"lastLookedAt"`
	NextAt       int64  `json:"nextAt"`
	TookMs       int64  `json:"tookMs"`
	Error        string `json:"error"`
}

// Suggestion is one Up next row.
type Suggestion struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Why       string `json:"why"`
	Ask       string `json:"ask"`
	Link      string `json:"link"`
	Source    string `json:"source"`
	CreatedAt int64  `json:"createdAt"`
}

// UpNext is what bots.activity returns under upNext.
type UpNext struct {
	State UpNextState  `json:"state"`
	Items []Suggestion `json:"items"`
}

// ParseUpNext reads bots.activity's upNext (nil when Look around is off or activity has none).
func ParseUpNext(activity map[string]any) *UpNext {
	if activity == nil || activity["upNext"] == nil {
		return nil
	}
	var out UpNext
	DecodeInto(activity["upNext"], &out)
	if out.Items == nil {
		out.Items = []Suggestion{}
	}
	return &out
}

// ParseUnseenCounts reads bots.upNext.unseen's unseen map.
func ParseUnseenCounts(v any) map[string]int {
	var raw struct {
		Unseen map[string]int `json:"unseen"`
	}
	DecodeInto(v, &raw)
	if raw.Unseen == nil {
		raw.Unseen = map[string]int{}
	}
	return raw.Unseen
}

// ToolDetails is bots.tools.details' full configuration for one tool (never a secret value).
type ToolDetails struct {
	Name     string   `json:"name"`
	URL      string   `json:"url"`
	Command  string   `json:"command"`
	Args     []string `json:"args"`
	Env      []string `json:"env"`
	Remote   bool     `json:"remote"`
	Pending  bool     `json:"pending"`
	SignIn   bool     `json:"signIn"`
	SignedIn bool     `json:"signedIn"`
	Version  int      `json:"version"`
}

// ToolProblem is one entry of bots.tools.list/problems.
type ToolProblem struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// SignInStatus is bots.tools.signInStatus's answer.
type SignInStatus struct {
	Status string `json:"status"`
	Error  string `json:"error"`
}

// ParseToolProblems reads a problems map.
func ParseToolProblems(v any) map[string]ToolProblem {
	raw, ok := v.(map[string]any)
	if !ok {
		return map[string]ToolProblem{}
	}
	out := map[string]ToolProblem{}
	for name, entry := range raw {
		var p ToolProblem
		DecodeInto(entry, &p)
		out[name] = p
	}
	return out
}

// MemoryTopicFiles is a successful listing of Markdown files under memory/.
type MemoryTopicFiles struct {
	Files   []string
	Archive bool
}

// HomeFile is one loaded home file (SOUL.md or MEMORY.md) with the owner's unsaved draft.
type HomeFile struct {
	File     string
	Disk     string
	Base     string // the disk text the draft started from
	Draft    string
	Err      string
	Loaded   bool
	Conflict bool
}

// SetHomeFile records a fresh read of file from disk. When the owner has unsaved edits and the
// disk text moved away from the draft's base, the draft is kept and Conflict is set so the UI can
// show the file-changed notice.
func (d *Detail) SetHomeFile(file, disk string) *HomeFile {
	h := d.HomeFile(file)
	buf := d.HomeBufs[file]
	if buf != nil {
		h.Draft = buf.String()
	}
	if !h.Loaded || h.Draft == h.Base || h.Draft == disk {
		h.Base, h.Draft = disk, disk
		if buf != nil && buf.String() != disk {
			buf.Set(disk)
		}
	}
	h.Disk, h.Err, h.Loaded, h.Conflict = disk, "", true, disk != h.Base
	return h
}

// HomeFile returns the loaded state for file, creating an empty one.
func (d *Detail) HomeFile(file string) *HomeFile {
	if d.HomeFiles == nil {
		d.HomeFiles = map[string]*HomeFile{}
	}
	h := d.HomeFiles[file]
	if h == nil {
		h = &HomeFile{File: file}
		d.HomeFiles[file] = h
	}
	return h
}

// HomeFileLines returns the memory lines ("- ..." bullets) in a home file.
func HomeFileLines(text string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "- ") {
			out = append(out, strings.TrimSpace(strings.TrimPrefix(t, "- ")))
		}
	}
	return out
}

// OpenAutomation deep-links to one automation in the bot's Automations tab (from a chat card).
func (s *State) OpenAutomation(botID, automationID string) {
	if botID != "" {
		s.SelectedID = botID
	}
	s.Tab = TabAutomations
	s.FocusAutomationID = automationID
}

// AutomationLabel is the results-to place in words.
func AutomationLabel(a Automation) string {
	where := "New chat"
	if a.RunsIn == "chat" {
		where = "Chat"
	}
	results := "In chat"
	if a.ResultsTo == "none" {
		results = "Nowhere"
	}
	return where + " · results " + strings.ToLower(results)
}

// NextRunText describes when an automation next runs.
func NextRunText(a Automation) string {
	if !a.Enabled {
		return "Paused"
	}
	if a.OnceBy > 0 {
		return "Once · " + time.UnixMilli(a.OnceBy).Format("Jan 2 15:04")
	}
	if a.NextRunAt > 0 {
		return "Next run " + time.UnixMilli(a.NextRunAt).Format("Jan 2 15:04")
	}
	if a.RRule != "" {
		return "Scheduled"
	}
	return "No schedule"
}

// StatusGroups are the item groups in the order the Items tab draws them.
type StatusGroup struct {
	Key, Label string
	Items      []Item
}

// GroupedItems organizes a bot's items by status: needs_you, in_progress, planned, waiting, done,
// canceled. Backend status "working" is shown as "in_progress" (label "In progress").
func GroupedItems(items []Item) []StatusGroup {
	order := []struct{ key, label string }{
		{"needs_you", "Needs you"},
		{"in_progress", "In progress"},
		{"planned", "Planned"},
		{"waiting", "Waiting"},
		{"done", "Done"},
		{"canceled", "Canceled"},
	}
	by := map[string][]Item{}
	for _, it := range items {
		k := it.Status
		if k == "working" || k == "in-progress" {
			k = "in_progress"
		}
		by[k] = append(by[k], it)
	}
	out := make([]StatusGroup, 0, len(order))
	for _, g := range order {
		if list := by[g.key]; len(list) > 0 {
			sort.SliceStable(list, func(i, j int) bool { return list[i].Number < list[j].Number })
			out = append(out, StatusGroup{Key: g.key, Label: g.label, Items: list})
		}
	}
	return out
}

// ReassignCandidates lists other bots on the same host an item may be handed to.
func (s *State) ReassignCandidates(b Bot) []Bot {
	var out []Bot
	for _, other := range s.Bots {
		if other.ID == b.ID {
			continue
		}
		if other.HostID != "" && b.HostID != "" && other.HostID != b.HostID {
			continue
		}
		out = append(out, other)
	}
	return out
}

// Draft helpers keep per-item drafts in maps initialized lazily.

func (s *State) answerDraft(key string) string {
	if s.ItemAnswerDraft == nil {
		s.ItemAnswerDraft = map[string]string{}
	}
	return s.ItemAnswerDraft[key]
}

func (s *State) setAnswerDraft(key, v string) {
	if s.ItemAnswerDraft == nil {
		s.ItemAnswerDraft = map[string]string{}
	}
	s.ItemAnswerDraft[key] = v
}

func (s *State) commentDraft(key string) string {
	if s.ItemCommentDraft == nil {
		s.ItemCommentDraft = map[string]string{}
	}
	return s.ItemCommentDraft[key]
}

func (s *State) setCommentDraft(key, v string) {
	if s.ItemCommentDraft == nil {
		s.ItemCommentDraft = map[string]string{}
	}
	s.ItemCommentDraft[key] = v
}

func (s *State) linkDraft(key string) string {
	if s.ItemLinkDraft == nil {
		s.ItemLinkDraft = map[string]string{}
	}
	return s.ItemLinkDraft[key]
}

func (s *State) setLinkDraft(key, v string) {
	if s.ItemLinkDraft == nil {
		s.ItemLinkDraft = map[string]string{}
	}
	s.ItemLinkDraft[key] = v
}

func itemKey(b Bot, it Item) string { return fmt.Sprintf("%s-%d", b.ID, it.Number) }

// SpawnRequest is one parsed "Add tools" paste: a config, an optional name and a source.
type ToolAddSpec struct {
	Name   string
	Source string
	Config map[string]any
}

// ParsePastedTools reads either an Orca/Claude MCP config {"mcpServers": {"name": {...}}} or a
// single server object with command/url into add-tool specs. It never logs or echoes values.
func ParsePastedTools(text string) ([]ToolAddSpec, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, fmt.Errorf("paste an MCP server config first")
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(trimmed), &root); err != nil {
		return nil, fmt.Errorf("that is not valid JSON: %v", err)
	}
	servers := map[string]any{}
	if raw, ok := root["mcpServers"].(map[string]any); ok {
		servers = raw
	} else if _, ok := root["command"]; ok {
		servers["server"] = root
	} else if _, ok := root["url"]; ok {
		servers["server"] = root
	} else if len(root) > 0 {
		for k, v := range root {
			if _, ok := v.(map[string]any); ok {
				servers[k] = v
			}
		}
	}
	if len(servers) == 0 {
		return nil, fmt.Errorf("no MCP servers found in the pasted config")
	}
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ToolAddSpec, 0, len(names))
	for _, name := range names {
		cfg, ok := servers[name].(map[string]any)
		if !ok {
			continue
		}
		// The add-tool RPC accepts a `config` object {url} or {command, args, env}.
		clean := map[string]any{}
		for _, k := range []string{"url", "command", "args", "env", "headers"} {
			if v, ok := cfg[k]; ok && v != nil {
				clean[k] = v
			}
		}
		if len(clean) == 0 {
			continue
		}
		out = append(out, ToolAddSpec{Name: name, Config: clean})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no addable server in the pasted config")
	}
	return out, nil
}

// ToolSourceToConfig turns a typed source line (a URL or a command with args) into bots.tools.add /
// bots.tools.update's config object. It mirrors the backend's parsing lightly: a quoted split for
// command args, or a url verbatim.
func ToolSourceToConfig(source string) (map[string]any, error) {
	s := strings.TrimSpace(source)
	if s == "" {
		return nil, fmt.Errorf("enter a URL or a command")
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return map[string]any{"url": s}, nil
	}
	parts, err := splitCommandLine(s)
	if err != nil || len(parts) == 0 {
		return nil, fmt.Errorf("enter one URL or one command")
	}
	cfg := map[string]any{"command": parts[0]}
	if len(parts) > 1 {
		args := make([]any, 0, len(parts)-1)
		for _, p := range parts[1:] {
			args = append(args, p)
		}
		cfg["args"] = args
	}
	return cfg, nil
}

func splitCommandLine(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	quote := rune(0)
	inToken := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inToken = true
		case r == ' ' || r == '\t':
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
		case r == ';' || r == '|' || r == '&' || r == '`' || r == '$':
			return nil, fmt.Errorf("unsupported character in command")
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unclosed quote")
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out, nil
}

// ToolSourceText builds the editable source line from a tool's full details.
func ToolSourceText(d ToolDetails) string {
	if d.URL != "" {
		return d.URL
	}
	if d.Command == "" {
		return ""
	}
	parts := append([]string{d.Command}, d.Args...)
	for i, p := range parts {
		if strings.ContainsAny(p, " \t\"'") {
			parts[i] = "\"" + strings.ReplaceAll(p, "\"", "\\\"") + "\""
		}
	}
	return strings.Join(parts, " ")
}

// GlobalSettings are Settings -> Bots choices read from bots.list's globalSettings.
type GlobalSettings struct {
	FollowUps         bool
	DefaultPermission string
	DefaultLookAround bool
	DefaultTidyUp     bool
	HostMcp           bool
}

// ParseGlobalSettings reads bots.list's globalSettings.
func ParseGlobalSettings(v any) *GlobalSettings {
	if v == nil {
		return nil
	}
	var raw struct {
		FollowUps         bool   `json:"followUps"`
		DefaultPermission string `json:"defaultPermission"`
		DefaultLookAround bool   `json:"defaultLookAround"`
		DefaultTidyUp     bool   `json:"defaultTidyUp"`
		HostMcp           bool   `json:"hostMcp"`
	}
	DecodeInto(v, &raw)
	if raw.DefaultPermission == "" {
		raw.DefaultPermission = "default"
	}
	return &GlobalSettings{FollowUps: raw.FollowUps, DefaultPermission: raw.DefaultPermission, DefaultLookAround: raw.DefaultLookAround, DefaultTidyUp: raw.DefaultTidyUp, HostMcp: raw.HostMcp}
}
