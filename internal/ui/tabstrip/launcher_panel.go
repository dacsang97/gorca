package tabstrip

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	setupPadX     float32 = 10
	modelListMaxH float32 = 224
)

// setupView is one showing of the panel beside an agent row: what to launch
// the agent on, and the two ways to launch it.
type setupView struct {
	*launcherView
	row    agentRow
	anchor ui.Element
	d      *agentDraft
	agent  *ui.Memo[LauncherAgent]
	models *ui.Memo[LauncherModels]
	rows   *ui.Memo[[]modelRow]
	body   ui.Element
	// The controls Tab walks, in order; those that do not show are zero.
	search               *ui.TextInputElement
	effort, fast, prompt ui.Element
}

func (v *launcherView) renderSetupPanel(panel, row ui.Element, r agentRow, agent *ui.Memo[LauncherAgent], f *flyout) {
	c, p := ui.Current(), v.p
	sv := &setupView{launcherView: v, row: r, anchor: row, d: v.st.draft(r.id), agent: agent}
	v.st.panel = r.id
	f.panel, f.focus = panel, sv.focusFirst
	ui.OnCleanup(func() {
		if v.st.panel == r.id {
			v.st.panel = ""
		}
	})
	sv.models = rx.DeriveDeep(func() LauncherModels {
		if models := v.offer.Get().Models; models != nil && (setup{agent: agent.Get()}).offersModels() {
			return models(r.id)
		}
		return LauncherModels{}
	})
	sv.rows = ui.NewMemoFunc(func() []modelRow { return sv.read().rows() }, slices.Equal)

	sv.d.search = ""
	ui.Untrack(sv.read).seatCursor()
	// What the host lists and what the agent takes may drop a pick.
	ui.WatchFunc(func() setup { return setup{agent: agent.Get(), models: sv.models.Get()} },
		func(_, _ setup) { sv.edit(func(setup) {}) }, nil)

	width := func() float32 { return setupPanelWidth(row.LayoutBounds(), c.Size().Get().Width) }
	narrow := ui.NewMemo(func() bool { return width() < setupStackBelow })
	uikit.StyleMenuPopup(panel, setupWidth, p)
	panel.Role(ui.RoleMenu).Label(r.name).Style(s.Padding(0), s.Width(width))

	// The keys belong to the whole panel, so they work from the search field,
	// the list and the controls alike. The prompt keeps plain Enter for itself.
	sv.body = ui.Column().Style(s.Width(s.Fill)).TabStop(false).FocusRing(false)
	sv.body.OnKey(func(ev ui.KeyEvent) bool {
		if ev.Key == ui.KeyLeft && ev.Mods == 0 {
			f.open.Set(false)
			return true
		}
		return sv.key(ev)
	}).Children(func() { sv.content(narrow) })

	// A click on the panel's bare parts gives the focus to the body, which
	// passes it on to the search field. The pointer brings it over when it
	// comes in.
	ui.Watch(sv.body.Focused, func(on, _ bool) {
		if on {
			sv.focusFirst()
		}
	})
	keep := func() {
		if !ui.Untrack(panel.FocusWithin) {
			sv.focusFirst()
		}
	}
	panel.OnHover(func(in bool) {
		if in {
			v.flyouts.stopAim()
			keep()
		}
	})
	// A press on a disabled button takes the focus away.
	panel.OnPressInside(keep)
	if f.keys {
		f.keys = false
		sv.focusFirst()
	}
}

// read is the agent's draft against what its host lists, followed.
func (sv *setupView) read() setup {
	sv.d.rev.Track()
	return setup{agent: sv.agent.Get(), models: sv.models.Get(), draft: sv.d}
}

// edit changes the draft, and keeps it to what the host takes.
func (sv *setupView) edit(change func(st setup)) {
	st := ui.Untrack(sv.read)
	change(st)
	st.settle()
	sv.d.cursor = max(0, min(sv.d.cursor, len(st.rows())-1))
	sv.d.rev.Touch()
}

func (sv *setupView) launch(action setupAction) {
	var start func(LauncherAgent, LaunchPicks, func())
	var picks LaunchPicks
	st, l := ui.Untrack(sv.read), sv.last
	switch action {
	case setupLaunchTerminal:
		start, picks = l.LaunchTerminal, st.terminalPicks()
	case setupLaunchChat:
		start, picks = l.LaunchChat, st.chatPicks()
	}
	if start == nil {
		return
	}
	// The prompt goes only once the host started the agent with it; a
	// refused launch leaves it here for another try. One edited in the
	// meantime is a new prompt and stays.
	c, d := ui.Current(), sv.d
	sent := d.prompt.Version()
	start(st.agent, picks, func() {
		c.Post(func() {
			if d.prompt.Version() == sent {
				d.prompt.Set("")
			}
		})
	})
	// From the popover, the focus goes back to where it was before.
	sv.anchor.Focus()
	sv.st.open.Set(false)
}

// key runs the panel's keys.
func (sv *setupView) key(ev ui.KeyEvent) bool {
	switch {
	case ev.Key == ui.KeyEnter && (ev.Mods == 0 || ev.Mods == ui.Cmd):
		action := setupNone
		sv.edit(func(st setup) { action = st.onEnter(ev.Mods != 0) })
		sv.launch(action)
	case ev.Key == ui.KeyTab && (ev.Mods == 0 || ev.Mods == ui.Shift):
		sv.walk(ev.Mods != 0)
	case ev.Key == ui.KeyDown && ev.Mods == 0 && sv.search != nil:
		sv.edit(func(st setup) { st.moveCursor(1) })
	case ev.Key == ui.KeyUp && ev.Mods == 0 && sv.search != nil:
		sv.edit(func(st setup) { st.moveCursor(-1) })
	default:
		return false
	}
	return true
}

func (sv *setupView) first() ui.Element {
	if sv.search != nil {
		return sv.search.Element
	}
	return sv.body
}

func (sv *setupView) focusFirst() { sv.first().Focus() }

// walk moves the focus to the next control, round the panel.
func (sv *setupView) walk(back bool) {
	stops := []ui.Element{sv.first()}
	for _, el := range []ui.Element{sv.effort, sv.fast, sv.prompt} {
		if el != (ui.Element{}) {
			stops = append(stops, el)
		}
	}
	at := slices.IndexFunc(stops, func(el ui.Element) bool { return ui.Untrack(el.Focused) })
	step := 1
	if back {
		step = len(stops) - 1
	}
	stops[(max(at, 0)+step)%len(stops)].Focus()
}

// stop keeps el in *at while it shows.
func stop(at *ui.Element, el ui.Element) {
	*at = el
	ui.OnCleanup(func() { *at = ui.Element{} })
}

func (sv *setupView) content(narrow *ui.Memo[bool]) {
	p := sv.p
	ui.Show(func() bool { return len(sv.models.Get().Models) > 0 }, func() {
		sv.searchField()
		theme.HDivider(p.BorderSubtle)
		sv.modelList()
	})
	note := func() string { return setupModelsNote(sv.read()) }
	ui.Show(func() bool { return note() != "" }, func() {
		setupStatus(note, func() bool { return sv.models.Get().Status == uikit.ModelsLoading }, p)
	})

	efforts := ui.NewMemoFunc(func() []LauncherEffort { return sv.read().efforts() }, slices.Equal)
	hasEfforts := func() bool { return len(efforts.Get()) > 0 }
	fast := ui.NewMemo(func() bool { return sv.read().offersFast() })
	ui.Show(func() bool { return hasEfforts() || fast.Get() }, func() {
		theme.HDivider(p.BorderSubtle)
		ui.Column().Style(s.Width(s.Fill), s.Padding(6, setupPadX-4), s.Gap(2)).Children(func() {
			ui.Show(hasEfforts, func() { sv.effortRow(efforts) })
			ui.Show(fast, sv.fastRow)
		})
	})

	theme.HDivider(p.BorderSubtle)
	ui.Column().Style(s.Width(s.Fill), s.Padding(setupPadX), s.Gap(8)).Children(func() {
		ui.Show(func() bool { return sv.read().offersPrompt() }, func() {
			stop(&sv.prompt, uikit.TextAreaBuffer(&sv.d.prompt, p, uikit.TextAreaProps{
				Placeholder: "Add a prompt (optional)",
				Label:       "Prompt",
				Height:      64,
			}).OnKey(func(ev ui.KeyEvent) bool {
				return (ev.Key == ui.KeyTab || ev.Key == ui.KeyEnter && ev.Mods == ui.Cmd) && sv.key(ev)
			}))
		})
		blocked := ui.NewMemo(func() string {
			sv.d.prompt.Edits()
			return sv.read().terminalBlocked()
		})
		note := ui.NewMemo(func() string {
			if reason := blocked.Get(); reason != "" {
				return reason
			}
			return sv.read().terminalSkips()
		})
		ui.Show(func() bool { return note.Get() != "" }, func() {
			ui.Text(note).Style(s.FontSize(theme.FontXS+0.5), s.Width(s.Fill), s.TextColor(p.TextMuted),
				s.When(func() bool { return blocked.Get() != "" }, s.TextColor(p.Warning)))
		})
		sv.launchButtons(blocked, narrow)
	})
}

func (sv *setupView) launchButtons(blocked *ui.Memo[string], narrow *ui.Memo[bool]) {
	p := sv.p
	terminalBlocked := func() bool { return blocked.Get() != "" }
	chatBlocked := func() bool { return sv.read().launchBlocked() != "" }
	type surfaces struct{ chat, chatFirst bool }
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.When(narrow, s.Direction(s.Vertical))).Children(func() {
		ui.DynamicOn(func() surfaces {
			a := sv.agent.Get()
			return surfaces{chat: a.Chat, chatFirst: a.DefaultChat}
		}, func(on surfaces) {
			// The default surface is the solid button and takes plain Enter.
			surface := func(label string, isDefault bool, disabled func() bool, action setupAction) {
				props := uikit.ButtonProps{Hotkey: "mod+enter", AlignStart: true, Disabled: disabled}
				if isDefault {
					props.Variant, props.Hotkey = uikit.BtnPrimary, "enter"
				}
				uikit.Button(label, p, props).
					Style(s.When(narrow, s.Width(s.Fill)), s.When(rx.Not(narrow.Get), s.Grow(1), s.Basis(0), s.MinWidth(0))).
					OnClick(func() { sv.launch(action) })
			}
			// The other surface comes first, the default last, as in Orca.
			if on.chatFirst {
				surface("Launch terminal", false, terminalBlocked, setupLaunchTerminal)
				surface("Launch chat", true, chatBlocked, setupLaunchChat)
				return
			}
			if on.chat {
				surface("Launch chat", false, chatBlocked, setupLaunchChat)
			}
			surface("Launch terminal", true, terminalBlocked, setupLaunchTerminal)
		})
	})
}

func (sv *setupView) searchField() {
	query := rx.Mirror(func() string { sv.d.rev.Track(); return sv.d.search })
	ui.Row().Style(s.Width(s.Fill), s.Padding(4, 2)).Children(func() {
		sv.search = uikit.Input(query, sv.p, uikit.InputProps{
			Variant:     uikit.FieldBorderless,
			Prefix:      icons.Search,
			Placeholder: "Search " + sv.row.name + " models…",
		})
	})
	search := sv.search
	ui.OnCleanup(func() { sv.search = nil })
	search.OnChange(func() {
		sv.edit(func(st setup) {
			st.draft.search = query.Peek()
			st.seatCursor()
		})
	})
	search.OnKey(func(ev ui.KeyEvent) bool { return !search.Composing() && sv.key(ev) })
	// The models came while the panel had the focus.
	if ui.Untrack(sv.body.Focused) {
		search.AutoFocus()
	}
}

// listEntry is a model's row, or the heading of a provider's models.
type listEntry struct {
	key, heading string
	row          modelRow
}

func (sv *setupView) modelList() {
	p, d := sv.p, sv.d
	entries := ui.NewMemoFunc(func() []listEntry {
		rows := sv.rows.Get()
		entries := make([]listEntry, 0, len(rows))
		for i, row := range rows {
			if row.group != "" && (i == 0 || rows[i-1].group != row.group) {
				entries = append(entries, listEntry{key: "provider:" + row.group, heading: row.group})
			}
			entries = append(entries, listEntry{key: "model:" + row.id, row: row})
		}
		return entries
	}, slices.Equal)
	picked := ui.NewSelector(rx.Derive(func() string { return d.model }, &d.rev))
	cursor := ui.NewSelector(rx.Derive(func() string {
		rows := sv.rows.Get()
		if len(rows) == 0 {
			return ""
		}
		return "model:" + rows[max(0, min(d.cursor, len(rows)-1))].id
	}, &d.rev))
	reveal := rx.Derive(func() bool { return d.reveal }, &d.rev)

	ui.Show(func() bool { return len(entries.Get()) > 0 }, func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(modelListMaxH), s.Padding(4)).Children(func() {
			ui.For(entries, func(e listEntry) string { return e.key }, func(e listEntry) {
				if e.heading != "" {
					uikit.ProviderHeading(e.heading, p)
					return
				}
				uikit.ModelRow(p, uikit.ModelRowProps{
					Label: e.row.label, Detail: rx.Const(e.row.detail),
					Checked:     func() bool { return picked.Is(e.row.id) },
					Highlighted: func() bool { return cursor.Is(e.key) },
					Reveal:      reveal.Get,
				}).OnClick(func() {
					sv.edit(func(st setup) {
						at := slices.IndexFunc(st.rows(), func(r modelRow) bool { return r.id == e.row.id })
						d.cursor, d.reveal = max(0, at), false
						st.pickModel(e.row.id)
					})
					sv.focusFirst()
				})
			})
		})
	}, func() { setupStatus(rx.Const("No models match."), nil, p) })
}

// setupModelsNote says why the model list is missing or may be incomplete.
func setupModelsNote(st setup) string {
	if !st.offersModels() {
		return ""
	}
	return uikit.ModelsNote(st.models.Status, st.agent.Name, len(st.models.Models) > 0)
}

func setupStatus(text func() string, busy func() bool, p theme.Palette) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(10, setupPadX+2), s.Gap(8), s.Align(s.Center)).Children(func() {
		if busy != nil {
			ui.Show(busy, func() { uikit.Spinner(12, p.TextMuted) })
		}
		ui.Text(text).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.Grow(1), s.MinWidth(0))
	})
}

// effortRow draws the effort slider: one stop per level, Default first.
func (sv *setupView) effortRow(stops *ui.Memo[[]LauncherEffort]) {
	p, d := sv.p, sv.d
	at := rx.Derive(func() int { return max(0, effortIndex(stops.Get(), d.effort)) }, &d.rev)
	name := func(stop int) string {
		if stops := stops.Get(); stop < len(stops) {
			return stops[stop].Label
		}
		return ""
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(theme.ControlSM), s.Padding(0, 4, 0, 4), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text("Effort").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Width(40), s.NoShrink(true))
		stop(&sv.effort, uikit.StopSlider(p, uikit.StopSliderProps{
			Label: "Effort", Stops: func() int { return len(stops.Get()) }, At: at.Get, Name: name,
			OnMove: func(to int) {
				if stops := stops.Peek(); to >= 0 && to < len(stops) {
					sv.edit(func(setup) { d.effort = stops[to].Value })
				}
			},
		}))
		ui.Text(func() string { return name(at.Get()) }).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Width(52), s.NoShrink(true), s.TextAlign(s.End))
	})
}

// fastRow draws the Fast toggle. The whole row toggles, by a click or by
// Space while it has the focus, not only the small switch.
func (sv *setupView) fastRow() {
	p, d := sv.p, sv.d
	on := rx.Mirror(func() bool { d.rev.Track(); return d.fast })
	set := func(fast bool) { sv.edit(func(setup) { d.fast = fast }) }
	stop(&sv.fast, ui.Row().Style(s.Width(s.Fill), s.Height(theme.ControlSM), s.Padding(0, 4, 0, 4), s.Radius(theme.RadiusXS), s.Gap(8), s.Align(s.Center),
		s.Cursor(s.CursorPointer), s.Focused(s.Background(p.FillTertiary))).
		Focusable().FocusRing(false).OnClick(func() { set(!d.fast) }).
		Children(func() {
			ui.Icon(icons.Zap).Style(s.Width(13), s.Height(13), s.TextColor(p.TextSecondary), s.NoShrink(true))
			ui.Text("Fast").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Grow(1))
			uikit.Switch(on, p, uikit.SwitchProps{Size: theme.SizeSM, Label: "Fast mode", OnChange: set})
		}))
}
