package chatpane

import (
	"maps"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/modelgroup"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// AgentModels is what the host lists for one agent.
type AgentModels struct {
	Status uikit.ModelsStatus
	Models []orcarpc.ChatModel
}

const (
	pickerWidth   float32 = 416
	pickerSearchH float32 = 38
	// The body shows six rows before it scrolls.
	pickerBodyH   float32 = 6 * uikit.ModelRowFlushH
	pickerFooterH float32 = 38
	// pickerNoticeH is the line under the footer, as tall as a row with
	// its hairline: the body gives it a row, so the rows above stay under
	// the pointer that staged the switch it tells of.
	pickerNoticeH         = uikit.ModelRowFlushH - 1
	pickerRailW   float32 = 40
	pickerTile    float32 = 30
	// pickerLevelW fits the longest level name, so that the slider starts
	// at one place whatever the model.
	pickerLevelW float32 = 68
	// pickerEdge is the room the picker keeps to the edges of its pane.
	pickerEdge float32 = 8
	// pickerTriggerW is the widest the composer's trigger grows.
	pickerTriggerW float32 = 288
	// pickerSearchCap is how many rows a search across the agents lists.
	pickerSearchCap = 60
)

// pickerState is the model and agent picker of one chat.
type pickerState struct {
	open   *ui.Signal[bool]
	search *ui.Signal[string]
	// browse is the agent whose models show.
	browse *ui.Signal[string]
	// cursor is the row the arrow keys are on. seat asks to put it on the
	// choice in force once there are rows.
	cursor *ui.Signal[int]
	seat   *ui.Signal[bool]
	// moves counts the times the cursor was put on a row to scroll to;
	// reveal is off once a click moved it to a row in view.
	moves  *ui.Signal[int]
	reveal bool
	// drafts are the effort and Fast set in the footer for agents the
	// chat neither runs nor is about to: they go with a pick of one.
	drafts map[string]pickerDraft
}

func newPickerState() pickerState {
	return pickerState{
		open: ui.NewSignal(false), search: ui.NewSignal(""), browse: ui.NewSignal(""),
		cursor: ui.NewSignal(0), seat: ui.NewSignal(false), moves: ui.NewSignal(0),
	}
}

// moveTo puts the cursor on row at and scrolls to it.
func (pk *pickerState) moveTo(at int) {
	pk.reveal = true
	pk.cursor.Set(at)
	pk.moves.Set(pk.moves.Peek() + 1)
}

// openPicker shows the picker on the agent of the next message, its search
// and its place started over.
func (s *SessionState) openPicker() {
	s.browseTo(s.nextAgent())
	s.picker.open.Set(true)
}

// optionsHeld are the choices the chat runs with, none at all until the
// host told them.
func (s *SessionState) optionsHeld() *orcarpc.ChatSessionOptions {
	if s.f.options == nil {
		return &orcarpc.ChatSessionOptions{}
	}
	return s.f.options
}

type pickerDraft struct {
	effort string
	fast   bool
}

// pickerRow is a row of the picker's list.
type pickerRow struct {
	agent string
	// isAgent marks a search result naming an agent: choosing it browses
	// the agent's models.
	isAgent bool
	// id is the model's, "" on the Default row, which leaves the model to
	// the agent.
	id string
	// model is what the host lists under id, the agent's default on the
	// Default row, and nil for a pick the host no longer lists.
	model         *orcarpc.ChatModel
	label, detail string
	// group is the model's provider where the agent lists several.
	group string
}

// key tells the row from the others of its list.
func (row pickerRow) key() string {
	if row.isAgent {
		return "agent:" + row.agent
	}
	return "model:" + row.agent + "/" + row.id
}

// modelChoice is what the next message runs on, as the composer's trigger
// shows it.
type modelChoice struct {
	agent, model, effort string
	fast                 bool
}

func (s *SessionState) choice() modelChoice {
	f := &s.f
	if t := f.staged; t != nil {
		ch := modelChoice{agent: t.Agent, model: "Default", fast: t.Options["fastMode"] == "true"}
		switch {
		case t.ModelLabel != "":
			ch.model = t.ModelLabel
		case t.Options["model"] != "":
			ch.model = t.Options["model"]
		}
		// The host tells the level by its value: its name is the value capitalised.
		if level := t.Options["effort"]; level != "" {
			ch.effort = strings.ToUpper(level[:1]) + level[1:]
		}
		return ch
	}
	o := s.optionsHeld()
	ch := modelChoice{agent: f.agentID}
	model := modelInForce(o)
	switch {
	case model != nil:
		ch.model = modelName(model)
		if at := effortIndex(model.Efforts, effortInForce(o, model)); at >= 0 {
			ch.effort = effortName(model.Efforts[at])
		}
	case o.Current.Model != "":
		ch.model = o.Current.Model
	case o.Current.ReportedModel != "":
		ch.model = o.Current.ReportedModel
	default:
		ch.model = s.agentLabel(f.agentID)
	}
	ch.fast = o.Current.FastMode && offersFast(o, model)
	return ch
}

// switchNotice says a switch to agent is staged.
func switchNotice(agent string) string {
	return "Switches to " + agent + " for your next message"
}

// stagedName names the agent the chat is about to switch to.
func (s *SessionState) stagedName() string {
	t := s.f.staged
	if findAgent(s.f.agents, t.Agent) == nil && t.Label != "" {
		return t.Label
	}
	return s.agentLabel(t.Agent)
}

// railAgents are the agents the picker offers, and whether the chat can
// switch between them: the host's, with the chat's own and the staged one
// where the host does not list them.
func (s *SessionState) railAgents(cb Callbacks) (agents []orcarpc.RegisteredAgent, switches bool) {
	f := &s.f
	// A host that does not tell which agent a chat runs cannot change it.
	if switches = cb.Agents != nil && s.optionsHeld().Agent != ""; switches {
		agents = cb.Agents()
	}
	add := func(id string) {
		if findAgent(agents, id) != nil {
			return
		}
		agent := orcarpc.RegisteredAgent{Agent: id}
		if known := findAgent(f.agents, id); known != nil {
			agent = *known
		}
		// The host's list is not this pane's to grow.
		agents = append(slices.Clip(agents), agent)
	}
	add(f.agentID)
	if f.staged != nil {
		add(f.staged.Agent)
	}
	return agents, switches
}

// listing is the models of agent: the chat's own, which its live
// conversation may add to, for the agent it runs.
func (s *SessionState) listing(agent string, cb Callbacks) AgentModels {
	switch {
	case agent == s.f.agentID:
		return AgentModels{Models: s.optionsHeld().Models}
	case cb.AgentModels != nil:
		return cb.AgentModels(agent)
	}
	return AgentModels{}
}

// pickedModel is the model picked for agent, and whether agent has a pick
// at all: only the agent the chat runs and the one it is about to do.
func (s *SessionState) pickedModel(agent string) (id string, has bool) {
	f := &s.f
	switch {
	case f.staged != nil && agent == f.staged.Agent:
		return f.staged.Options["model"], true
	case agent == f.agentID:
		return s.optionsHeld().Current.Model, true
	}
	return "", false
}

// sharesLabel reports whether another of models reads as models[i] does:
// the two are then told apart by their ids.
func sharesLabel(models []orcarpc.ChatModel, i int) bool {
	label := modelName(&models[i])
	for j := range models {
		if j != i && modelName(&models[j]) == label {
			return true
		}
	}
	return false
}

func modelRow(agent string, models []orcarpc.ChatModel, i int) pickerRow {
	m := &models[i]
	row := pickerRow{agent: agent, id: m.ID, model: m, label: modelName(m)}
	if sharesLabel(models, i) {
		row.detail = m.ID
	}
	return row
}

// browseRows lists the models of agent under a Default row, by provider
// where it lists several. note says why the list is missing or may be
// incomplete, and busy that the host is still listing.
func (s *SessionState) browseRows(agent *orcarpc.RegisteredAgent, cb Callbacks) (rows []pickerRow, note string, busy bool) {
	if agent == nil {
		return nil, "", false
	}
	if !agent.Runnable() {
		return nil, unavailableReason(agent), false
	}
	id := agent.Key()
	list := s.listing(id, cb)
	models := list.Models
	note = uikit.ModelsNote(list.Status, agent.Label(), len(models) > 0)
	if len(models) == 0 {
		return nil, note, list.Status == uikit.ModelsLoading
	}
	picked, has := s.pickedModel(id)
	rows = make([]pickerRow, 0, len(models)+2)
	fallback := pickerRow{agent: id, label: "Default", model: defaultModel(models)}
	if fallback.model != nil {
		fallback.detail = modelName(fallback.model)
	}
	rows = append(rows, fallback)
	ids := make([]string, len(models))
	for i := range models {
		ids[i] = models[i].ID
	}
	order, providers := modelgroup.Arrange(ids)
	for at, i := range order {
		row := modelRow(id, models, i)
		row.group = providers[at]
		rows = append(rows, row)
	}
	// A pick the host no longer lists stays in sight, to be changed.
	if has && picked != "" && findModel(models, picked) == nil {
		rows = append(rows, pickerRow{agent: id, id: picked, label: picked})
	}
	return rows, note, false
}

// searchRows lists what the search finds across agents: the agents it
// names, then their models. matched marks every agent with a find, also
// those whose rows the cap left out.
func (s *SessionState) searchRows(agents []orcarpc.RegisteredAgent, cb Callbacks) (rows []pickerRow, matched map[string]bool) {
	search := uikit.NewModelSearch(s.picker.search.Get())
	matched = make(map[string]bool, len(agents))
	for i := range agents {
		if a := &agents[i]; search.Matches(a.Label(), a.Key()) {
			matched[a.Key()] = true
			rows = append(rows, pickerRow{agent: a.Key(), isAgent: true, label: a.Label()})
		}
	}
	for i := range agents {
		if !agents[i].Runnable() {
			continue
		}
		id := agents[i].Key()
		models := s.listing(id, cb).Models
		for at := range models {
			if !search.Matches(models[at].Label, models[at].ID) {
				continue
			}
			matched[id] = true
			if len(rows) < pickerSearchCap {
				rows = append(rows, modelRow(id, models, at))
			}
		}
	}
	return rows, matched
}

// browseTo shows the models of agent. Nothing is picked until a model is.
func (s *SessionState) browseTo(agent string) {
	pk := &s.picker
	pk.browse.Set(agent)
	pk.search.Set("")
	pk.seat.Set(true)
}

// choose takes the row the user picked. entered says the keyboard picked
// it, which closes the picker on a model.
func (s *SessionState) choose(row pickerRow, entered bool, cb Callbacks) {
	pk := &s.picker
	if row.isAgent {
		s.browseTo(row.agent)
		return
	}
	f := &s.f
	if row.agent == f.agentID {
		// The chat stays on its agent after all.
		if f.staged != nil {
			s.pickTarget(nil, cb)
		}
		s.pick("model", row.id, cb)
	} else {
		s.pickTarget(s.targetFor(row), cb)
	}
	if pk.search.Peek() != "" {
		s.browseTo(row.agent)
	}
	if entered {
		pk.open.Set(false)
	}
}

// draftFor is the effort and Fast a pick of agent's models carries: those
// staged with it, else those last set in the footer.
func (s *SessionState) draftFor(agent string) pickerDraft {
	if t := s.f.staged; t != nil && t.Agent == agent {
		return pickerDraft{effort: t.Options["effort"], fast: t.Options["fastMode"] == "true"}
	}
	return s.picker.drafts[agent]
}

// targetFor is the switch a row of another agent stands for: the agent,
// the row's model, and what the footer set that the model takes.
func (s *SessionState) targetFor(row pickerRow) *orcarpc.ChatTarget {
	options := map[string]string{}
	if row.id != "" {
		options["model"] = row.id
	}
	if m, d := row.model, s.draftFor(row.agent); m != nil {
		if effortIndex(m.Efforts, d.effort) >= 0 {
			options["effort"] = d.effort
		}
		if d.fast && m.SupportsFastMode {
			options["fastMode"] = "true"
		}
	}
	return &orcarpc.ChatTarget{Agent: row.agent, Options: options}
}

// footing is what the picker's footer sets: the effort and Fast of the
// model the browsed agent runs, or would.
type footing struct {
	agent            string
	model            *orcarpc.ChatModel
	effort           string
	fast, offersFast bool
}

func (s *SessionState) footing(browsed string, rows []pickerRow, cursor int, cb Callbacks) footing {
	f := &s.f
	ft := footing{agent: browsed}
	// A search lists every agent's models: the footer is the highlighted one's.
	highlighted := cursor < len(rows)
	if highlighted {
		ft.agent = rows[cursor].agent
	}
	if ft.agent == f.agentID {
		o := s.optionsHeld()
		if ft.model = modelInForce(o); ft.model != nil {
			ft.effort = effortInForce(o, ft.model)
		}
		ft.offersFast = offersFast(o, ft.model)
		ft.fast = ft.offersFast && o.Current.FastMode
		return ft
	}
	models := s.listing(ft.agent, cb).Models
	switch {
	case f.staged != nil && f.staged.Agent == ft.agent:
		ft.model = findModel(models, f.staged.Options["model"])
	case highlighted && !rows[cursor].isAgent:
		// Nothing is in force for an agent only browsed: the footer follows the highlight.
		ft.model = rows[cursor].model
	}
	if ft.model == nil {
		ft.model = defaultModel(models)
	}
	if m, d := ft.model, s.draftFor(ft.agent); m != nil {
		ft.effort = firstEffort(m.Efforts, d.effort, m.DefaultEffort)
		ft.offersFast = m.SupportsFastMode
		ft.fast = ft.offersFast && d.fast
	}
	return ft
}

// setFooting takes a change of the footer: at once for the agent the chat
// runs, into the staged switch for the agent it is about to, and for any
// other agent into what a pick of its models will carry.
func (s *SessionState) setFooting(ft footing, key, value string, cb Callbacks) {
	f, pk := &s.f, &s.picker
	switch {
	case ft.agent == f.agentID:
		s.pick(key, value, cb)
	case f.staged != nil && f.staged.Agent == ft.agent:
		next := *f.staged
		next.Options = maps.Clone(next.Options)
		if next.Options == nil {
			next.Options = map[string]string{}
		}
		next.Options[key] = value
		// Shown ahead of the host's answer, so the slider stays where it was put.
		s.mu.Lock()
		s.staged = &next
		s.mu.Unlock()
		f.staged = &next
		s.pickTarget(&orcarpc.ChatTarget{Agent: next.Agent, Options: next.Options, PermissionMode: next.PermissionMode}, cb)
	default:
		d := pk.drafts[ft.agent]
		if key == "effort" {
			d.effort = value
		} else {
			d.fast = value == "true"
		}
		if pk.drafts == nil {
			pk.drafts = make(map[string]pickerDraft)
		}
		pk.drafts[ft.agent] = d
		s.Rev.Touch()
	}
}
