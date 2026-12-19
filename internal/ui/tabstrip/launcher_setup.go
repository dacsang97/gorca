package tabstrip

import (
	"strings"

	"github.com/dacsang97/gorca/internal/modelgroup"
	"github.com/egoist/mygo/ui"
)

// LaunchSupport says which picks the host can start an agent's terminal on.
type LaunchSupport struct {
	Model, Effort, Fast, Prompt bool
}

// LauncherAgent is an agent row of the New Tab popover.
type LauncherAgent struct {
	ID, Name string
	Terminal LaunchSupport
	// Chat says the host can run a chat with the agent.
	Chat bool
	// DefaultChat says Settings has the agent open as a chat: a click on its
	// row and Enter start a chat, and the terminal takes the other button.
	// Only set with Chat.
	DefaultChat bool
}

// HasSetup reports whether the agent has anything to set up before a launch.
func (a LauncherAgent) HasSetup() bool {
	return a.Chat || a.Terminal != LaunchSupport{}
}

// LauncherEffort is a reasoning level of a model.
type LauncherEffort struct {
	Value, Label string
}

// LauncherModel is a model an agent offers.
type LauncherModel struct {
	ID, Label, Description string
	// IsDefault marks the model the agent runs when none is picked.
	IsDefault    bool
	Efforts      []LauncherEffort
	SupportsFast bool
}

// ModelsStatus says how far the host is with listing an agent's models.
type ModelsStatus int

const (
	ModelsReady ModelsStatus = iota
	ModelsLoading
	ModelsSignedOut
	ModelsCLIMissing
	ModelsFailed
)

// LauncherModels is what the host lists for one agent.
type LauncherModels struct {
	Status ModelsStatus
	Models []LauncherModel
}

// LaunchPicks is what a launch carries. A zero field leaves that choice to the agent.
type LaunchPicks struct {
	Model, Effort string
	Fast          bool
	Prompt        string
}

// agentDraft is what the user last chose for one agent. The picks last for
// the app session; search and cursor start over each time the panel opens.
type agentDraft struct {
	model, effort string
	fast          bool
	prompt        ui.TextBuffer
	search        string
	// cursor is the row of the filtered model list the arrow keys are on;
	// reveal asks the list to scroll to it once.
	cursor int
	reveal bool
	// effortPos is the slider's place among the effort stops.
	effortPos float64
}

// setup reads one agent's draft against the models its host lists.
type setup struct {
	agent  LauncherAgent
	models LauncherModels
	draft  *agentDraft
}

// modelRow is a row of the model list; the first has no id and picks nothing.
type modelRow struct {
	id, label, detail string
	// group is the model's provider when the list is grouped by provider;
	// the first row of a group is drawn under its name.
	group string
}

// offersModels reports whether a launch of the agent can take a model pick.
func (s setup) offersModels() bool {
	return s.agent.Chat || s.agent.Terminal.Model
}

func (s setup) model(id string) *LauncherModel {
	for i := range s.models.Models {
		if s.models.Models[i].ID == id {
			return &s.models.Models[i]
		}
	}
	return nil
}

// effective is the model a launch runs: the pick, else the agent's default.
func (s setup) effective() *LauncherModel {
	if s.draft.model != "" {
		return s.model(s.draft.model)
	}
	for i := range s.models.Models {
		if s.models.Models[i].IsDefault {
			return &s.models.Models[i]
		}
	}
	return nil
}

// rows lists the models matching the search: every word of it must be in
// the model's label or id. An agent that lists the same model under several
// providers gets its rows grouped by provider.
func (s setup) rows() []modelRow {
	if !s.offersModels() || len(s.models.Models) == 0 {
		return nil
	}
	words := strings.Fields(strings.ToLower(s.draft.search))
	matches := func(label, id string) bool {
		text := strings.ToLower(label + " " + id)
		for _, word := range words {
			if !strings.Contains(text, word) {
				return false
			}
		}
		return true
	}
	var rows []modelRow
	if matches("Default", "") {
		row := modelRow{label: "Default", detail: "The agent picks"}
		for _, m := range s.models.Models {
			if m.IsDefault {
				row.detail = "Uses " + modelLabel(m)
				break
			}
		}
		rows = append(rows, row)
	}
	ids := make([]string, len(s.models.Models))
	for i, m := range s.models.Models {
		ids[i] = m.ID
	}
	order, providers := modelgroup.Arrange(ids)
	for at, i := range order {
		m := s.models.Models[i]
		if !matches(m.Label, m.ID) {
			continue
		}
		row := modelRow{id: m.ID, label: modelLabel(m), detail: m.Description, group: providers[at]}
		if row.group != "" {
			// The heading names the provider; the id tells look-alikes apart.
			row.detail = strings.TrimPrefix(m.ID, row.group+"/")
		}
		rows = append(rows, row)
	}
	// A pick the host no longer lists stays visible so it can be changed.
	if picked := s.draft.model; picked != "" && s.model(picked) == nil && matches(picked, picked) {
		rows = append(rows, modelRow{id: picked, label: picked, detail: "Not in the list"})
	}
	return rows
}

func modelLabel(m LauncherModel) string {
	if m.Label != "" {
		return m.Label
	}
	return m.ID
}

// efforts are the slider's stops: Default, then the effective model's levels.
func (s setup) efforts() []LauncherEffort {
	if !s.agent.Chat && !s.agent.Terminal.Effort {
		return nil
	}
	m := s.effective()
	if m == nil || len(m.Efforts) == 0 {
		return nil
	}
	stops := make([]LauncherEffort, 0, len(m.Efforts)+1)
	stops = append(stops, LauncherEffort{Label: "Default"})
	for _, e := range m.Efforts {
		stops = append(stops, LauncherEffort{Value: e.Value, Label: effortShortLabel(e)})
	}
	return stops
}

func effortShortLabel(e LauncherEffort) string {
	switch e.Value {
	case "minimal":
		return "Min"
	case "medium":
		return "Med"
	case "xhigh":
		return "XHigh"
	}
	if e.Label != "" {
		return e.Label
	}
	return e.Value
}

func (s setup) offersFast() bool {
	if !s.agent.Chat && !s.agent.Terminal.Fast {
		return false
	}
	m := s.effective()
	return m != nil && m.SupportsFast
}

func (s setup) offersPrompt() bool {
	return s.agent.Chat || s.agent.Terminal.Prompt
}

// settle drops the effort and Fast picks the effective model does not take.
// Before the host has listed models nothing is known, so nothing is dropped.
func (s setup) settle() {
	if len(s.models.Models) == 0 {
		return
	}
	d := s.draft
	if d.effort != "" && effortIndex(s.efforts(), d.effort) < 0 {
		d.effort = ""
	}
	if d.fast && !s.offersFast() {
		d.fast = false
	}
}

func effortIndex(stops []LauncherEffort, value string) int {
	for i, stop := range stops {
		if stop.Value == value {
			return i
		}
	}
	return -1
}

func (s setup) pickModel(id string) {
	s.draft.model = id
	s.settle()
}

// selectedRow is the place of the picked model among rows, or -1.
func (s setup) selectedRow(rows []modelRow) int {
	for i, row := range rows {
		if row.id == s.draft.model {
			return i
		}
	}
	return -1
}

// seatCursor puts the arrow-key cursor on the picked model, else on the first row.
func (s setup) seatCursor() {
	s.draft.cursor, s.draft.reveal = max(0, s.selectedRow(s.rows())), true
}

func (s setup) moveCursor(delta int) {
	if n := len(s.rows()); n > 0 {
		s.draft.cursor, s.draft.reveal = ((s.draft.cursor+delta)%n+n)%n, true
	}
}

func (s setup) prompt() string {
	if !s.offersPrompt() {
		return ""
	}
	return strings.TrimSpace(s.draft.prompt.String())
}

// staleModel is the remembered model when the host's list no longer has it,
// else "".
func (s setup) staleModel() string {
	if id := s.draft.model; id != "" && len(s.models.Models) > 0 && s.offersModels() && s.model(id) == nil {
		return id
	}
	return ""
}

// launchBlocked says why neither launch can start, or "" when one can: a
// model the host stopped listing is not sent to it.
func (s setup) launchBlocked() string {
	if id := s.staleModel(); id != "" {
		return id + " is not in the list any more. Pick another model or Default."
	}
	return ""
}

// picks is what the panel shows as chosen. While the host lists no models
// the remembered picks are not on screen, so a launch does not carry them;
// nor does it ever carry a model the host does not list.
func (s setup) picks() LaunchPicks {
	if !s.offersModels() || len(s.models.Models) == 0 {
		return LaunchPicks{}
	}
	picks := LaunchPicks{Model: s.draft.model, Effort: s.draft.effort, Fast: s.draft.fast}
	if s.staleModel() != "" {
		picks.Model = ""
	}
	return picks
}

// chatPicks is what a chat starts on: every pick made.
func (s setup) chatPicks() LaunchPicks {
	picks := s.picks()
	picks.Prompt = s.prompt()
	return picks
}

// terminalPicks is what the terminal starts on: the picks its host can pass
// to the agent's command.
func (s setup) terminalPicks() LaunchPicks {
	picks, t := s.chatPicks(), s.agent.Terminal
	if !t.Model {
		picks.Model = ""
	}
	if !t.Effort {
		picks.Effort = ""
	}
	if !t.Fast {
		picks.Fast = false
	}
	if !t.Prompt {
		picks.Prompt = ""
	}
	return picks
}

// terminalBlocked says why the terminal cannot launch, or "" when it can.
func (s setup) terminalBlocked() string {
	if reason := s.launchBlocked(); reason != "" {
		return reason
	}
	if s.prompt() != "" && !s.agent.Terminal.Prompt {
		return "A terminal cannot start " + s.agent.Name + " with a prompt here. Clear the prompt or launch a chat."
	}
	return ""
}

// terminalSkips names the picks made that only a chat will use, or "".
func (s setup) terminalSkips() string {
	picks, t := s.picks(), s.agent.Terminal
	var skipped []string
	if picks.Model != "" && !t.Model {
		skipped = append(skipped, "model")
	}
	if picks.Effort != "" && !t.Effort {
		skipped = append(skipped, "effort")
	}
	if picks.Fast && !t.Fast {
		skipped = append(skipped, "Fast")
	}
	switch len(skipped) {
	case 0:
		return ""
	case 1:
		return "A terminal starts without the " + skipped[0] + " picked here."
	}
	last := len(skipped) - 1
	return "A terminal starts without the " + strings.Join(skipped[:last], ", ") + " and " + skipped[last] + " picked here."
}

// setupAction is what a key or button of the panel asks for.
type setupAction int

const (
	setupNone setupAction = iota
	setupPickModel
	setupLaunchTerminal
	setupLaunchChat
)

// onEnter routes Enter pressed outside the prompt. Alone it picks the model
// the cursor moved to, and once the cursor is on the picked model it launches
// the agent's default surface; with the modifier it launches the other one.
func (s setup) onEnter(mod bool) setupAction {
	if !mod {
		if rows := s.rows(); s.draft.cursor < len(rows) && rows[s.draft.cursor].id != s.draft.model {
			s.pickModel(rows[s.draft.cursor].id)
			return setupPickModel
		}
	}
	if mod != s.agent.DefaultChat {
		if s.agent.Chat && s.launchBlocked() == "" {
			return setupLaunchChat
		}
		return setupNone
	}
	if s.terminalBlocked() != "" {
		return setupNone
	}
	return setupLaunchTerminal
}
