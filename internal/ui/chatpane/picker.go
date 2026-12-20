package chatpane

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/modelgroup"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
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

// pickerState is the model and agent picker of one chat between frames.
type pickerState struct {
	open bool
	// shown says the picker was open on the last frame: the frame it opens
	// on starts its search and its place over.
	shown  bool
	search string
	// browse is the agent whose models show.
	browse string
	// cursor is the row the arrow keys are on. seat asks to put it on the
	// choice in force once there are rows, and reveal to scroll to it.
	cursor       int
	seat, reveal bool
	// keys are the keys the search field left to the list and the rail
	// since the last frame.
	keys []ui.Key
	// drafts are the effort and Fast set in the footer for agents the
	// chat neither runs nor is about to: they go with a pick of one.
	drafts    map[string]pickerDraft
	effortPos float64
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
	group   string
	checked bool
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
	o := f.options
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

// renderPicker is the end of the composer's bar of choices, beside Send:
// the agent, model and effort the next message runs on, which open the
// picker that changes them.
func renderPicker(c *ui.Context, s *SessionState, bar optionBar, cb Callbacks) {
	f := &s.f
	pk := &s.picker
	if f.options == nil {
		// The choices went with the agent the chat left: so does the picker.
		pk.open, pk.shown = false, false
		return
	}
	p := bar.p
	ch := s.choice()
	if f.options.Current.NeedsModelChoice {
		ch.model = "Choose model"
	}

	tip := ch.model
	// An agent that names no model shows under its own name alone.
	if name := s.agentLabel(ch.agent); name != ch.model {
		tip += " · " + name
	}
	detail := ch.effort
	if ch.effort != "" {
		tip += " · " + ch.effort
	}
	if ch.fast {
		detail = strings.TrimSpace(detail + " Fast")
	}
	if f.staged != nil {
		tip += "\n" + switchNotice(s.stagedName())
	}
	glyph, colored := icons.AgentSpec(ch.agent)
	props := uikit.ButtonProps{
		Variant:      uikit.BtnGhost,
		Size:         theme.SizeSM,
		Icon:         glyph,
		IconColored:  colored,
		TrailingIcon: icons.ChevronDown,
		Detail:       detail,
		Label:        "Model: " + ch.model,
		Tooltip:      tip,
		Active:       pk.open,
		// An agent that cannot run is a reason to pick another: the picker
		// opens whenever the host can hear of the pick.
		Disabled: !f.reachable,
	}
	text := ch.model
	if bar.compact {
		// The agent's mark alone: the tooltip says what the words did.
		text, props.TrailingIcon, props.Detail = "", nil, ""
	}
	// A long name gives way before Send leaves the bar.
	trigger := uikit.StyleButton(c, ui.ButtonBase(c.Key("model")), text, p, props).
		MaxWidth(pickerTriggerW).Shrink(1).MinWidth(0)
	if trigger.Clicked() || (!pk.open && trigger.Shortcut(0, ui.KeyDown)) {
		pk.open = !pk.open
	}
	opened := pk.open && !pk.shown
	pk.shown = pk.open
	if opened {
		pk.search, pk.browse, pk.seat, pk.keys = "", s.nextAgent(), true, pk.keys[:0]
	}
	ui.PopoverBase(c, trigger, &pk.open, func(panel ui.Element) {
		width := pickerWidth
		if pane, at := s.bounds, trigger.LayoutBounds(); pane.W > 0 && at.W > 0 {
			// The panel ends at its trigger: in a narrow pane it is as wide
			// as the pane leaves it on the other side.
			width = min(width, at.X+at.W-pane.X-pickerEdge)
		}
		uikit.StyleMenuPopup(panel, width, p)
		panel.AttachTo(trigger, ui.AnchorTopEnd, ui.AnchorBottomEnd).MarginBottom(4).
			Column().Padding(0).Clip()
		s.renderPickerPanel(c, opened, cb, p)
	})
}

// renderPickerPanel fills the picker: the search field over the rail of
// agents and the list, then the footer and what the pick comes to.
func (s *SessionState) renderPickerPanel(c *ui.Context, opened bool, cb Callbacks, p theme.Palette) {
	pk := &s.picker
	agents, switches := s.railAgents(cb)
	if findAgent(agents, pk.browse) == nil {
		pk.browse, pk.seat = s.f.agentID, true
	}
	placeholder := "Search all models and agents…"
	if !switches {
		placeholder = "Search models…"
	}
	var search ui.Element
	ui.Row(c).FillWidth().Height(pickerSearchH).Shrink(0).PaddingX(1).AlignItems(ui.Center).Children(func() {
		search = uikit.Input(c.Key("search"), &pk.search, p, uikit.InputProps{
			Variant: uikit.FieldBorderless, Prefix: icons.Search, Placeholder: placeholder, Clearable: true,
		})
	})
	// The field keeps the keys that edit its text and leaves the list its own.
	search.OnTextKey(func(k ui.TextKey) bool {
		switch k.Key {
		case ui.KeyUp, ui.KeyDown, ui.KeyHome, ui.KeyEnd, ui.KeyEnter:
			if k.Mods != 0 {
				return false
			}
		case ui.KeyTab:
			if k.Mods != ui.Shift {
				return false
			}
		default:
			return false
		}
		pk.keys = append(pk.keys, k.Key)
		return true
	})
	if search.Changed() {
		pk.seat = true
	}
	theme.HDivider(c, p.BorderSubtle)

	searching := strings.TrimSpace(pk.search) != ""
	var (
		rows    []pickerRow
		matched map[string]bool
		note    string
		busy    bool
	)
	if searching {
		if rows, matched = s.searchRows(agents, cb); len(rows) == 0 {
			note = "No models match your search."
		}
	} else {
		rows, note, busy = s.browseRows(findAgent(agents, pk.browse), cb)
	}
	// A list still loading is seated once it came.
	if pk.seat && (searching || len(rows) > 0) {
		pk.seat, pk.reveal, pk.cursor = false, true, 0
		if !searching {
			pk.cursor = slices.IndexFunc(rows, func(row pickerRow) bool { return row.checked })
		}
	}
	pk.cursor = max(0, min(pk.cursor, len(rows)-1))

	chosen, entered, toRail := -1, false, false
	for _, key := range pk.keys {
		switch key {
		case ui.KeyTab:
			toRail = true
			continue
		case ui.KeyEnter:
			if len(rows) > 0 {
				chosen, entered = pk.cursor, true
			}
			continue
		case ui.KeyUp:
			pk.cursor--
		case ui.KeyDown:
			pk.cursor++
		case ui.KeyHome:
			pk.cursor = 0
		case ui.KeyEnd:
			pk.cursor = len(rows) - 1
		}
		pk.cursor, pk.reveal = max(0, min(pk.cursor, len(rows)-1)), true
	}
	pk.keys = pk.keys[:0]

	toSearch := opened
	bodyH := pickerBodyH
	if s.f.targetErr != "" || s.f.staged != nil {
		bodyH -= uikit.ModelRowFlushH
	}
	ui.Row(c).FillWidth().Height(bodyH).Shrink(0).Children(func() {
		if s.pickerRail(c, agents, matched, searching, toRail, p) {
			toSearch = true
		}
		theme.VDivider(c, p.BorderSubtle)
		if at := s.pickerList(c, rows, note, busy, searching, p); at >= 0 {
			chosen = at
		}
	})
	theme.HDivider(c, p.BorderSubtle)
	s.pickerFooter(c, rows, cb, p)
	s.pickerNotice(c, cb, p)

	// The field has the focus as the picker opens, takes it back from the
	// rail, and keeps it when its own button cleared it.
	if toSearch || (search.Changed() && pk.search == "") {
		search.Focus()
	}
	if chosen >= 0 {
		pk.cursor = chosen
		s.choose(rows[chosen], entered, cb)
	}
}

// railAgents are the agents the picker offers, and whether the chat can
// switch between them: the host's, with the chat's own and the staged one
// where the host does not list them.
func (s *SessionState) railAgents(cb Callbacks) (agents []orcarpc.RegisteredAgent, switches bool) {
	f := &s.f
	// A host that does not tell which agent a chat runs cannot change it.
	if switches = cb.Agents != nil && f.options.Agent != ""; switches {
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
		if len(s.f.options.Models) == 0 && cb.AgentModels != nil && cb.BotName != "" {
			return cb.AgentModels(agent)
		}
		return AgentModels{Models: s.f.options.Models}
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
		return f.options.Current.Model, true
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

func modelRow(agent string, models []orcarpc.ChatModel, i int, picked string, has bool) pickerRow {
	m := &models[i]
	row := pickerRow{agent: agent, id: m.ID, model: m, label: modelName(m), checked: has && picked == m.ID}
	if sharesLabel(models, i) {
		row.detail = m.ID
	}
	return row
}

// browseRows lists the models of agent under a Default row, by provider
// where it lists several. note says why the list is missing or may be
// incomplete, and busy that the host is still listing.
func (s *SessionState) browseRows(agent *orcarpc.RegisteredAgent, cb Callbacks) (rows []pickerRow, note string, busy bool) {
	if !agent.Runnable() {
		return nil, unavailableReason(agent), false
	}
	id := agent.Key()
	list := s.listing(id, cb)
	models := list.Models
	note = uikit.ModelsNote(list.Status, agent.Label(), len(models) > 0)
	if len(models) == 0 && cb.BotName != "" && id == "omp" {
		return []pickerRow{{agent: id, label: "Default", detail: "Use OMP configuration"}}, note, list.Status == uikit.ModelsLoading
	}
	if len(models) == 0 {
		return nil, note, list.Status == uikit.ModelsLoading
	}
	picked, has := s.pickedModel(id)
	rows = make([]pickerRow, 0, len(models)+2)
	fallback := pickerRow{agent: id, label: "Default", model: defaultModel(models), checked: has && picked == "" && !s.f.options.Current.NeedsModelChoice}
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
		row := modelRow(id, models, i, picked, has)
		row.group = providers[at]
		rows = append(rows, row)
	}
	// A pick the host no longer lists stays in sight, to be changed.
	if has && picked != "" && findModel(models, picked) == nil {
		rows = append(rows, pickerRow{agent: id, id: picked, label: picked, checked: true})
	}
	return rows, note, false
}

// searchRows lists what the search finds across agents: the agents it
// names, then their models. matched marks every agent with a find, also
// those whose rows the cap left out.
func (s *SessionState) searchRows(agents []orcarpc.RegisteredAgent, cb Callbacks) (rows []pickerRow, matched map[string]bool) {
	search := uikit.NewModelSearch(s.picker.search)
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
		picked, has := s.pickedModel(id)
		for at := range models {
			if !search.Matches(models[at].Label, models[at].ID) {
				continue
			}
			matched[id] = true
			if len(rows) < pickerSearchCap {
				rows = append(rows, modelRow(id, models, at, picked, has))
			}
		}
	}
	return rows, matched
}

// pickerRail draws a tile per agent, the browsed one filled, and reports
// whether its keys send the focus back to the search field. focus gives
// the browsed tile the keyboard focus.
func (s *SessionState) pickerRail(c *ui.Context, agents []orcarpc.RegisteredAgent, matched map[string]bool, searching, focus bool, p theme.Palette) (toSearch bool) {
	pk := &s.picker
	tiles := make([]ui.Element, len(agents))
	to := -1
	ui.Scroll(c.Key("rail")).Width(pickerRailW).FillHeight().Shrink(0).Scrollbars(false).Children(func() {
		for i := range agents {
			a := &agents[i]
			id := a.Key()
			browsed := id == pk.browse
			// A tile sits in a slot as tall as a row, so both columns keep one pitch.
			ui.Row(c.Key(id)).FillWidth().Height(uikit.ModelRowFlushH).Shrink(0).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				tip := a.Label()
				if !a.Runnable() {
					tip = unavailableReason(a)
				}
				// A click leaves the focus in the search field, which goes on filtering.
				tile := ui.ButtonBase(c).Size(pickerTile, pickerTile).Radius(theme.RadiusMD).
					Label(a.Label()).Tooltip(tip).Checked(browsed).TabStop(false).KeepFocus().
					AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
				tiles[i] = tile
				lit := tile.Hovered() || tile.Focused()
				switch {
				case browsed:
					tile.Background(p.FillSecondary)
				case lit:
					tile.Background(p.FillTertiary)
				}
				switch {
				case searching && !matched[id] && lit:
					tile.Opacity(0.78)
				case searching && !matched[id]:
					tile.Opacity(0.25)
				case !a.Runnable():
					tile.Opacity(0.4)
				}
				tile.Children(func() {
					icons.RenderAgent(c, id, 18, p.TextPrimary)
					if searching && matched[id] {
						ui.Box(c).Absolute().Top(2).Right(2).Size(4, 4).Radius(theme.RadiusPill).Background(p.TextSecondary)
					}
				})
				last := len(agents) - 1
				switch {
				case tile.Clicked():
					s.browseTo(id)
				case tile.Shortcut(0, ui.KeyUp):
					to = (i + last) % len(agents)
				case tile.Shortcut(0, ui.KeyDown):
					to = (i + 1) % len(agents)
				case tile.Shortcut(0, ui.KeyHome):
					to = 0
				case tile.Shortcut(0, ui.KeyEnd):
					to = last
				case tile.Shortcut(0, ui.KeyRight), tile.Shortcut(0, ui.KeyTab):
					toSearch = true
				}
				if browsed && focus {
					tile.Focus()
				}
			})
		}
	})
	if to >= 0 {
		s.browseTo(agents[to].Key())
		tiles[to].Focus().ScrollIntoView()
	}
	return toSearch
}

// browseTo shows the models of agent. Nothing is picked until a model is.
func (s *SessionState) browseTo(agent string) {
	pk := &s.picker
	pk.browse, pk.search, pk.seat = agent, "", true
}

// pickerList draws the rows, or why there are none, and returns the row
// that was clicked, or -1.
func (s *SessionState) pickerList(c *ui.Context, rows []pickerRow, note string, busy, searching bool, p theme.Palette) (clicked int) {
	pk := &s.picker
	clicked = -1
	status := func() {
		if busy {
			uikit.Spinner(c, 12, p.TextMuted)
		}
		ui.Text(c, note).FontSize(theme.FontBase).LineHeight(1.5).TextColor(p.TextMuted).TextAlign(ui.Center).
			Shrink(1).MinWidth(0)
	}
	if len(rows) == 0 {
		ui.Row(c).Grow(1).Basis(0).MinWidth(0).FillHeight().PaddingX(theme.Space3).Gap(theme.Space2).
			Justify(ui.Center).AlignItems(ui.Center).Children(status)
		return clicked
	}
	// Each agent's list, and the search's, scrolls on its own.
	key := "list:" + pk.browse
	if searching {
		key = "search"
	}
	ui.Scroll(c.Key(key)).Grow(1).Basis(0).MinWidth(0).FillHeight().Children(func() {
		for i, row := range rows {
			if row.group != "" && (i == 0 || rows[i-1].group != row.group) {
				uikit.ProviderHeading(c.Key("provider:"+row.group), row.group, p)
			}
			props := uikit.ModelRowProps{
				Label: row.label, Detail: row.detail, Checked: row.checked,
				Highlighted: i == pk.cursor, Reveal: pk.reveal, Flush: true,
			}
			key := "model:" + row.agent + "/" + row.id
			if row.isAgent {
				key = "agent:" + row.agent
			}
			if searching {
				props.Lead = func() { icons.RenderAgent(c, row.agent, 14, p.TextSecondary) }
			}
			// The focus stays in the search field, as the keys that move through the rows do.
			if uikit.ModelRow(c.Key(key), p, props).TabStop(false).KeepFocus().Clicked() {
				clicked = i
			}
		}
		if note != "" {
			ui.Row(c).FillWidth().Padding(theme.Space2, 10).Gap(theme.Space2).Children(status)
		}
	})
	pk.reveal = false
	return clicked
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
	if pk.search != "" {
		s.browseTo(row.agent)
	}
	if entered {
		pk.open = false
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

func (s *SessionState) footing(rows []pickerRow, cb Callbacks) footing {
	f, pk := &s.f, &s.picker
	ft := footing{agent: pk.browse}
	// A search lists every agent's models: the footer is the highlighted one's.
	highlighted := pk.cursor < len(rows)
	if highlighted {
		ft.agent = rows[pk.cursor].agent
	}
	if ft.agent == f.agentID {
		o := f.options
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
	case highlighted && !rows[pk.cursor].isAgent:
		// Nothing is in force for an agent only browsed: the footer follows the highlight.
		ft.model = rows[pk.cursor].model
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
	}
}

// pickerFooter draws the effort level and its slider, and Fast where the
// model offers it.
func (s *SessionState) pickerFooter(c *ui.Context, rows []pickerRow, cb Callbacks, p theme.Palette) {
	ft := s.footing(rows, cb)
	var levels []orcarpc.ChatEffort
	if ft.model != nil {
		levels = ft.model.Efforts
	}
	at := effortIndex(levels, ft.effort)
	name, ink := "—", p.TextMuted
	switch {
	case at >= 0:
		name, ink = effortName(levels[at]), p.TextPrimary
	case len(levels) > 0:
		// The agent decides until a level is picked.
		name = "Default"
	}
	ui.Row(c).FillWidth().Height(pickerFooterH).Shrink(0).PaddingLeft(10).PaddingRight(6).Gap(10).
		AlignItems(ui.Center).Children(func() {
		ui.Text(c, name).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(ink).
			SingleLine().Width(pickerLevelW).Shrink(0).Ellipsis("…")
		_, moved := uikit.StopSlider(c.Key("effort"), &s.picker.effortPos, p, uikit.StopSliderProps{
			Label: "Effort", Stops: len(levels), At: at,
			Name: func(stop int) string { return effortName(levels[stop]) },
		})
		if moved >= 0 {
			s.setFooting(ft, "effort", levels[moved].Value, cb)
		}
		if !ft.offersFast {
			// The slider keeps clear of the panel's edge as it does of Fast.
			ui.Box(c).Width(theme.Space1).Shrink(0)
			return
		}
		fast := uikit.Button(c.Key("fast"), "Fast", p, uikit.ButtonProps{
			Variant: uikit.BtnGhost,
			Size:    theme.SizeSM,
			Icon:    icons.ChatFast,
			Active:  ft.fast,
			Tooltip: "Fast mode: quicker replies",
		}).Checked(ft.fast).Shrink(0)
		if fast.Clicked() {
			s.setFooting(ft, "fastMode", strconv.FormatBool(!ft.fast), cb)
		}
	})
}

// pickerNotice is the line under the footer: the switch the next message
// makes, with the way out of it, or why the host refused the last pick.
func (s *SessionState) pickerNotice(c *ui.Context, cb Callbacks, p theme.Palette) {
	f := &s.f
	if f.targetErr == "" && f.staged == nil {
		return
	}
	theme.HDivider(c, p.BorderSubtle)
	ui.Row(c).FillWidth().MinHeight(pickerNoticeH).Shrink(0).Padding(5, 6, 5, 10).Gap(theme.Space2).
		AlignItems(ui.Center).Children(func() {
		if f.targetErr != "" {
			ui.Text(c, f.targetErr).FontSize(theme.FontSM).LineHeight(1.4).TextColor(p.Danger).
				Grow(1).MinWidth(0).Selectable()
			if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{BoxSize: 18, GlyphSize: 11, Title: "Dismiss message"}).Clicked() {
				s.clearTargetErr()
			}
			return
		}
		ui.Text(c, switchNotice(s.stagedName())).FontSize(theme.FontSM).LineHeight(1.4).TextColor(p.TextMuted).
			Grow(1).MinWidth(0)
		if uikit.Button(c, "Cancel", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
			s.pickTarget(nil, cb)
		}
	})
}
