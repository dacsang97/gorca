package tabstrip

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

const (
	setupPadX     float32 = 10
	modelListMaxH float32 = 224
)

// renderSetupPanel fills the panel beside an agent row: what to launch the
// agent on, and the two ways to launch it.
func renderSetupPanel(c *ui.Context, panel ui.Element, s *launcherState, l Launcher, agent LauncherAgent, opened, narrow bool, p theme.Palette) {
	st := setup{agent: agent, draft: s.draft(agent.ID)}
	if st.offersModels() && l.Models != nil {
		st.models = l.Models(agent.ID)
	}
	d := st.draft
	if opened {
		d.search = ""
		st.seatCursor()
	}
	st.settle()
	rows := st.rows()
	d.cursor = max(0, min(d.cursor, len(rows)-1))

	launch := func(action setupAction) {
		var start func(LauncherAgent, LaunchPicks, func())
		var picks LaunchPicks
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
		sent := d.prompt.Version()
		start(agent, picks, func() {
			if d.prompt.Version() == sent {
				d.prompt.Set("")
			}
		})
		s.open = false
	}

	// The keys belong to the whole panel, so they work from the search field,
	// the list and the controls alike. The prompt keeps plain Enter for itself.
	// Keyed by the agent, so one agent's caret and scroll are not another's.
	body := ui.Column(c.Key("setup:" + agent.ID)).FillWidth().TabStop(false).FocusRing(false)
	enter := body.Shortcut(0, ui.KeyEnter)
	modEnter := body.Shortcut(ui.Cmd, ui.KeyEnter)
	// The popover closes on Tab; in the panel Tab walks its controls instead,
	// which is the keyboard's way to the prompt.
	tab, backTab := body.Shortcut(0, ui.KeyTab), body.Shortcut(ui.Shift, ui.KeyTab)
	stops := []ui.Element{body}
	body.Children(func() {
		showsList := len(st.models.Models) > 0 && st.offersModels()
		if showsList {
			search := setupSearch(c, st, p)
			stops[0] = search
			if search.Changed() {
				st.seatCursor()
			}
			enter = enter || search.Submitted()
			if body.Shortcut(0, ui.KeyDown) {
				st.moveCursor(1)
			}
			if body.Shortcut(0, ui.KeyUp) {
				st.moveCursor(-1)
			}
			theme.HDivider(c, p.BorderSubtle)
			if setupModelList(c, st, rows, p) {
				search.Focus()
			}
		}
		if note := setupModelsNote(st); note != "" {
			setupStatus(c, note, st.models.Status == uikit.ModelsLoading, p)
		}
		efforts, fast := st.efforts(), st.offersFast()
		if len(efforts) > 0 || fast {
			theme.HDivider(c, p.BorderSubtle)
			ui.Column(c).FillWidth().Padding(6, setupPadX-4).Gap(2).Children(func() {
				if len(efforts) > 0 {
					stops = append(stops, setupEffort(c, d, efforts, p))
				}
				if fast {
					stops = append(stops, setupFast(c, d, p))
				}
			})
		}
		theme.HDivider(c, p.BorderSubtle)
		ui.Column(c).FillWidth().Padding(setupPadX).Gap(8).Children(func() {
			if st.offersPrompt() {
				stops = append(stops, uikit.TextAreaBuffer(c, &d.prompt, p, uikit.TextAreaProps{
					Placeholder: "Add a prompt (optional)",
					Label:       "Prompt",
					Height:      64,
				}))
			}
			blocked, chatBlocked := st.terminalBlocked(), st.launchBlocked() != ""
			if blocked != "" {
				setupNote(c, blocked, p.Warning, p)
			} else if note := st.terminalSkips(); note != "" {
				setupNote(c, note, p.TextMuted, p)
			}
			var buttons ui.Element
			if narrow {
				buttons = ui.Column(c)
			} else {
				buttons = ui.Row(c)
			}
			buttons.FillWidth().Gap(8).Children(func() {
				// The stock keycap is drawn for the popover's surface; on the
				// solid button it takes the button's ink to stay readable.
				solid := p
				solid.FillTertiary, solid.BorderSubtle, solid.TextSecondary = p.SolidText.Alpha(0.12), p.SolidText.Alpha(0.22), p.SolidText
				// The default surface is the solid button and takes plain Enter.
				surface := func(label string, isDefault, disabled bool, action setupAction) {
					pal, props := p, uikit.ButtonProps{Hotkey: "mod+enter", AlignStart: true, Disabled: disabled, Block: narrow}
					if isDefault {
						pal, props.Variant, props.Hotkey = solid, uikit.BtnPrimary, "enter"
					}
					button := uikit.Button(c, label, pal, props)
					if !narrow {
						button.Grow(1).Basis(0).MinWidth(0)
					}
					if button.Clicked() {
						launch(action)
					}
				}
				// The other surface comes first, the default last, as in Orca.
				if agent.DefaultChat {
					surface("Launch terminal", false, blocked != "", setupLaunchTerminal)
					surface("Launch chat", true, chatBlocked, setupLaunchChat)
					return
				}
				if agent.Chat {
					surface("Launch chat", false, chatBlocked, setupLaunchChat)
				}
				surface("Launch terminal", true, blocked != "", setupLaunchTerminal)
			})
		})
	})

	// The panel takes the focus when the keys open it, and a click on its
	// bare parts gives it to the body: both pass it on to the search field.
	// The pointer brings the focus over when it comes in. A panel reopened
	// while its last showing still fades out starts on the search field too.
	within := panel.FocusWithin()
	if panel.Focused() || body.Focused() || (opened && within) || (panel.Hovered() && !within) {
		stops[0].Focus()
	}
	if tab || backTab {
		at := slices.IndexFunc(stops, func(stop ui.Element) bool { return stop.Focused() })
		step := 1
		if backTab {
			step = len(stops) - 1
		}
		stops[(max(at, 0)+step)%len(stops)].Focus()
	}
	switch {
	case modEnter:
		launch(st.onEnter(true))
	case enter:
		launch(st.onEnter(false))
	}
}

func setupSearch(c *ui.Context, st setup, p theme.Palette) ui.Element {
	var input ui.Element
	ui.Row(c).FillWidth().Padding(4, 2).Children(func() {
		input = uikit.Input(c, &st.draft.search, p, uikit.InputProps{
			Variant:     uikit.FieldBorderless,
			Prefix:      icons.Search,
			Placeholder: "Search " + st.agent.Name + " models…",
		})
	})
	return input
}

// setupModelList draws the model rows and reports whether one was picked.
func setupModelList(c *ui.Context, st setup, rows []modelRow, p theme.Palette) (picked bool) {
	if len(rows) == 0 {
		setupStatus(c, "No models match.", false, p)
		return false
	}
	d := st.draft
	ui.Scroll(c).FillWidth().MaxHeight(modelListMaxH).Padding(4).Children(func() {
		for i, row := range rows {
			if row.group != "" && (i == 0 || rows[i-1].group != row.group) {
				uikit.ProviderHeading(c.Key("provider:"+row.group), row.group, p)
			}
			item := uikit.ModelRow(c.Key("model:"+row.id), p, uikit.ModelRowProps{
				Label: row.label, Detail: row.detail,
				Checked: row.id == d.model, Highlighted: i == d.cursor, Reveal: d.reveal,
			})
			if item.Clicked() {
				d.cursor = i
				st.pickModel(row.id)
				picked = true
			}
		}
	})
	d.reveal = false
	return picked
}

// setupModelsNote says why the model list is missing or may be incomplete.
func setupModelsNote(st setup) string {
	if !st.offersModels() {
		return ""
	}
	return uikit.ModelsNote(st.models.Status, st.agent.Name, len(st.models.Models) > 0)
}

func setupStatus(c *ui.Context, text string, busy bool, p theme.Palette) {
	ui.Row(c).FillWidth().Padding(10, setupPadX+2).Gap(8).AlignItems(ui.Center).Children(func() {
		if busy {
			uikit.Spinner(c, 12, p.TextMuted)
		}
		ui.Text(c, text).FontSize(theme.FontSM).TextColor(p.TextMuted).Grow(1).MinWidth(0).Wrap()
	})
}

func setupNote(c *ui.Context, text string, ink ui.Color, p theme.Palette) {
	ui.Text(c, text).FontSize(theme.FontXS + 0.5).TextColor(ink).FillWidth().Wrap()
}

// setupEffort draws the effort slider: one stop per level, Default first.
func setupEffort(c *ui.Context, d *agentDraft, stops []LauncherEffort, p theme.Palette) (slider ui.Element) {
	at := max(0, effortIndex(stops, d.effort))
	ui.Row(c).FillWidth().Height(theme.ControlSM).PaddingX(4).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Effort").FontSize(theme.FontSM).TextColor(p.TextSecondary).SingleLine().Width(40).Shrink(0)
		var moved int
		slider, moved = uikit.StopSlider(c, &d.effortPos, p, uikit.StopSliderProps{
			Label: "Effort", Stops: len(stops), At: at,
			Name: func(stop int) string { return stops[stop].Label },
		})
		if moved >= 0 {
			at = moved
			d.effort = stops[at].Value
		}
		ui.Text(c, stops[at].Label).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).
			TextColor(p.TextPrimary).SingleLine().Width(52).Shrink(0).TextAlign(ui.End)
	})
	return slider
}

// setupFast draws the Fast toggle. The whole row toggles, by a click or by
// Space while it has the focus, not only the small switch.
func setupFast(c *ui.Context, d *agentDraft, p theme.Palette) ui.Element {
	row := ui.Row(c).FillWidth().Height(theme.ControlSM).PaddingX(4).Radius(theme.RadiusXS).Gap(8).
		AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().FocusRing(false)
	if row.Focused() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Icon(c, icons.Zap).Size(13, 13).TextColor(p.TextSecondary).Shrink(0)
		ui.Text(c, "Fast").FontSize(theme.FontSM).TextColor(p.TextSecondary).SingleLine().Grow(1)
		uikit.Switch(c, &d.fast, p, uikit.SwitchProps{Size: theme.SizeSM, Label: "Fast mode"})
	})
	if row.Clicked() || row.Shortcut(0, ui.KeySpace) {
		d.fast = !d.fast
	}
	return row
}
