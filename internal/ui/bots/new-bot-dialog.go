package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// tintLook is what the dialog wears in one of the bot's colors, over its own background.
type tintLook struct {
	head, tile, frame style.Attr
	agent             style.Attr // the chosen agent
}

var tintLooks = func() []tintLook {
	looks := make([]tintLook, len(botTints))
	for i, hex := range botTints {
		tint := style.Hex(hex)
		looks[i] = tintLook{
			head:  ui.GradientFill(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{{At: 0, Color: tint.Alpha(.24)}, {At: 1, Color: tint.Alpha(0)}}}),
			tile:  style.Of(style.Background(tint.Alpha(.25)), style.Hover(style.BorderWidth(2), style.BorderColor(tint))),
			frame: style.Background(tint.Alpha(.3)),
			agent: style.Of(style.Background(tint.Alpha(.15)), style.BorderWidth(1), style.BorderColor(tint)),
		}
	}
	return looks
}()

// newBotDialog is the dialog of one draft.
type newBotDialog struct {
	*view
	d         *NewBotDraft
	open      *ui.Signal[bool]
	available func() map[string]bool
	busy      func() bool
}

// RenderNewBot shows the dialog of State.NewBot while there is one. available tells the agents
// this computer can chat with, nil while not known.
func RenderNewBot(s *State, cb Callbacks, available func() map[string]bool) {
	v := newView(s, cb)
	if available == nil {
		available = func() map[string]bool { return nil }
	}
	ui.DynamicOn(v.read(func() *NewBotDraft { return s.NewBot }), func(d *NewBotDraft) {
		if d != nil {
			dialog := &newBotDialog{view: v, d: d, open: ui.NewSignal(true), available: available, busy: v.busy("create")}
			dialog.render()
		}
	})
}

func (n *newBotDialog) render() {
	s, d, p := n.s, n.d, n.p
	// Until the owner picks one, the agent is the first this computer has.
	ui.Watch(n.read(func() int {
		available := n.available()
		if d.PickedAgent || available[agents[d.Agent]] {
			return d.Agent
		}
		for i, id := range agents {
			if available[id] {
				return i
			}
		}
		return d.Agent
	}), func(agent, _ int) {
		if d.Agent != agent {
			n.change(func() { d.Agent = agent })
		}
	})
	ui.Watch(n.open.Get, func(open, _ bool) {
		switch {
		case open || s.NewBot != d:
		case s.Busy["create"]:
			n.open.Set(true)
		default:
			n.change(func() {
				d.generator.stop()
				s.NewBot, s.ActionError = nil, ""
			})
		}
	})
	page := n.read(func() string { return d.Panel })
	ui.DialogBase(n.open, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Padding(16), style.Background(p.BgMask))
		panel.Style(style.Direction(style.Vertical), style.Width(472), style.MaxWidth(style.Percent(100)), style.MaxHeight(style.Percent(94)), style.Radius(16),
			style.Overflow(style.Clip), style.Background(p.BgElevated), style.TextColor(p.TextPrimary), p.Elevate(theme.ElevationDialog),
			style.When(func() bool { return page() == "template" }, style.Width(1040), style.Height(740), style.MaxHeight(style.Percent(100)))).
			OnShortcut(ui.Cmd, ui.KeyEnter, n.submit)
		panel.Children(func() {
			ui.DynamicOn(page, func(page string) {
				if page == "template" {
					n.gallery()
				} else {
					n.page(page)
				}
			})
		})
	})
}

func (n *newBotDialog) look() tintLook { n.s.Rev.Track(); return tintLooks[n.d.Tint] }

func (n *newBotDialog) close() { n.open.Set(false) }

// show opens a page of the dialog, "" for its form.
func (n *newBotDialog) show(page string) {
	n.d.generator.stop()
	n.d.Panel = page
}

func (n *newBotDialog) submit() {
	if n.busy() || n.d.Panel != "" {
		return
	}
	n.change(func() {
		n.d.Submitted = true
		if r, problem := n.d.request(n.s.Bots); problem == "" && n.cb.OnCreate != nil {
			n.cb.OnCreate(r)
		}
	})
}

func (n *newBotDialog) page(page string) {
	s, d, p := n.s, n.d, n.p
	title := choose(d.ImportApp != "", "Import bot", "New bot")
	switch page {
	case "import":
		title = "Import a bot"
	case "picture":
		title = "Bot picture"
	}
	ui.Row().Style(fill, style.Padding(14, 16, 10, 20), style.Gap(8), style.Align(style.Center), style.NoShrink(true), style.Dynamic(func() style.Attr { return n.look().head })).Children(func() {
		if page != "" {
			uikit.ActionIcon(icons.ArrowLeft, p, uikit.ActionIconProps{Title: "Back"}).Key("new-back").OnClick(func() {
				n.change(func() {
					n.show("")
					s.ActionError = ""
				})
			})
		}
		ui.Text(title).Style(style.FontSize(theme.FontLG), semibold, style.TextColor(p.TextPrimary), style.Grow(1))
		uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Close", BoxSize: 26, GlyphSize: 15}).Key("new-close").OnClick(n.close)
	})
	ui.ScrollView().Key("new-bot-"+page).Style(fill, style.Shrink(1), style.MinHeight(0)).Children(func() {
		ui.Column().Style(fill, style.Padding(8, 20, 18, 20), style.Gap(14)).Children(func() {
			switch page {
			case "picture":
				n.picturePage()
			case "import":
				n.importPage()
			default:
				n.form()
			}
		})
	})
	if page == "" {
		theme.HDivider(p.BorderSubtle)
		n.footer()
	}
}

func (n *newBotDialog) footer() {
	d, p := n.d, n.p
	ui.Row().Style(fill, style.Padding(12, 18), style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		// What is written already would be lost to a template or an import.
		ui.Show(n.read(func() bool { return d.ImportApp == "" && d.Template == nil && d.Name == "" && n.identityLen() == 0 }), func() {
			uikit.Button("Template", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Icon: icons.Layers, Size: theme.SizeSM}).
				Key("templates").OnClick(func() { n.change(func() { n.show("template") }) })
			n.action("new-import", "Import", n.busy, func() {
				if n.cb.OnImport != nil {
					n.show("import")
					n.cb.OnImport()
				}
			})
		})
		ui.Box().Style(style.Grow(1))
		n.action("new-cancel", "Cancel", n.busy, n.close)
		uikit.Button(choose(d.ImportApp != "", "Import bot", "Create"), p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: n.busy, Disabled: n.busy}).
			Key("new-submit").OnClick(n.submit)
	})
}

// identityLen follows how many characters the identity has.
func (n *newBotDialog) identityLen() int { n.d.Purpose.Edits(); return n.d.Purpose.Len() }

// botImage shows the picture the draft has.
func (n *newBotDialog) botImage(size float32) {
	ui.DynamicOn(n.read(n.d.botPicture), func(pic *ui.Bitmap) {
		if pic != nil {
			ui.Image(pic).Style(style.Width(size), style.Height(size))
		}
	})
}

func (n *newBotDialog) form() {
	s, d, p := n.s, n.d, n.p
	picture := func() {
		if !n.busy() {
			n.show("picture")
		}
	}
	ui.Row().Style(fill, style.Gap(14), style.Align(style.Center)).Children(func() {
		ui.ButtonBase().Key("new-picture").Label("Bot avatar").
			Style(square(66), centered, style.Radius(18), style.Cursor(style.CursorPointer), style.Dynamic(func() style.Attr { return n.look().tile })).
			OnClick(func() { n.change(picture) }).
			Children(func() { n.botImage(56) })
		ui.Column().Style(grow, style.Gap(4)).Children(func() {
			name, changed := control(n.view, func() string { return d.Name }, func(name string) { d.Name = name })
			field := ui.TextInputBase(name).Placeholder("Name").OnSubmit(n.submit).OnChange(func() { changed(name.Peek()) })
			field.Key("bot-name").Label("Name").Disabled(n.busy).FocusRing(false).AutoFocus().
				Style(fill, style.PlaceholderColor(p.TextMuted), style.Height(32), style.FontSize(21), semibold, style.TextColor(p.TextPrimary))
			uikit.Button("Change picture", p, uikit.ButtonProps{Icon: icons.Paintbrush, AlignStart: true, Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: n.busy}).
				Key("edit-picture").OnClick(func() { n.change(picture) })
		})
	})
	if d.ImportApp != "" {
		n.note(d.ImportPath)
	} else {
		uikit.TextAreaBuffer(&d.Purpose, p, uikit.TextAreaProps{Label: "Identity", Placeholder: "Who it is and what it does", Height: 112, Disabled: n.busy}).Key("bot-identity")
		ui.Show(func() bool { return n.identityLen() >= 800 }, func() {
			ui.Text(func() string { return fmt.Sprintf("%d / 1,000", n.identityLen()) }).Style(style.TextColor(p.TextMuted), style.FontSize(theme.FontXS))
		})
	}
	if d.Template != nil {
		n.templateParts()
	}
	n.agentFields()
	ui.Row().Style(fill, style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
		ui.Text("Permissions").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary), style.Grow(1))
		mode, changed := control(n.view, func() int { return d.Mode }, func(mode int) { d.Mode = mode })
		uikit.Segmented(mode, modeNames, p, uikit.SegmentedProps{Size: theme.SizeSM, OnChange: changed}).Key("new-mode")
	})
	problem := ui.NewMemo(n.read(func() string {
		d.Purpose.Edits()
		if _, problem := d.request(s.Bots); d.Submitted || strings.TrimSpace(d.Name) != "" {
			return problem
		}
		return ""
	}))
	n.problem(problem.Get)
	n.problem(n.read(func() string { return s.ActionError }))
}

func (n *newBotDialog) problem(text func() string) {
	ui.Show(func() bool { return text() != "" }, func() { ui.Text(text).Style(n.small(n.p.Danger)) })
}

// agentFields choose the agent the bot runs, of those this computer has.
func (n *newBotDialog) agentFields() {
	d, p, cb := n.d, n.p, n.cb
	scanning := func() bool { return rx.On(cb.ScanningAgents) }
	missing := n.read(func() [3]bool {
		var missing [3]bool
		if available := n.available(); available != nil {
			for i, id := range agents {
				missing[i] = !available[id]
			}
		}
		return missing
	})
	ui.Row().Style(fill, style.Align(style.Center)).Children(func() {
		ui.Text("Runs on").Style(style.TextColor(p.TextPrimary), medium, style.FontSize(theme.FontBase), style.Grow(1))
		ui.Text("This computer").Style(n.small(p.TextSecondary))
		if cb.OnRescan != nil {
			uikit.ActionIcon(icons.Refresh, p, uikit.ActionIconProps{Title: "Rescan agents", Tooltip: "Scan this computer for agent CLIs", BoxSize: 24, GlyphSize: 14}).
				Key("rescan-bot-agents").OnClick(func() {
				if !scanning() {
					n.change(cb.OnRescan)
				}
			})
		}
	})
	idle := style.Of(style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Hover(style.Background(p.FillTertiary), style.BorderColor(style.Transparent)))
	ui.Row().Style(fill, style.Gap(6)).Children(func() {
		for i, id := range agents {
			gone := func() bool { return missing()[i] }
			ui.ButtonBase().Key("agent-"+id).Label(agentNames[i]).
				Tooltip(func() string { return choose(gone(), "Not available for chat on this computer", "") }).
				Style(style.Direction(style.Horizontal), style.Grow(1), style.Basis(0), style.MinWidth(0), style.Height(40), style.Radius(9), style.Cursor(style.CursorPointer), centered, style.Gap(6),
					style.When(gone, style.Opacity(.52)),
					style.Dynamic(func() style.Attr { return choose(d.Agent == i, n.look().agent, idle) })).
				OnClick(func() {
					if !n.busy() {
						n.change(func() { d.Agent, d.PickedAgent = i, true })
					}
				}).
				Children(func() {
					icons.RenderAgent(id, 16, p.TextPrimary)
					ui.Text(agentNames[i]).Style(n.small(p.TextPrimary), style.SingleLine(true))
				})
		}
	})
	type status struct {
		text    string
		problem bool
	}
	ui.DynamicOn(n.read(func() status {
		switch {
		case scanning():
			return status{"Checking installed agents…", false}
		case rx.On(cb.ScanFailed):
			return status{"Couldn’t check all agents. Try scanning again.", true}
		case missing()[d.Agent]:
			return status{agentNames[d.Agent] + " isn’t available locally. Install and sign in before chatting.", true}
		}
		return status{}
	}), func(at status) {
		if at.text != "" {
			ui.Text(at.text).Style(n.small(choose(at.problem, p.Warning, p.TextMuted)))
		}
	})
	if cb.OtherAgents != nil {
		others := func() string { return strings.Join(cb.OtherAgents(), ", ") }
		ui.Show(func() bool { return others() != "" }, func() {
			n.note(func() string { return "Installed without Bot support · " + others() })
		})
	}
}

func (n *newBotDialog) picturePage() {
	d, p := n.d, n.p
	ui.Row().Style(fill, style.Justify(style.Center)).Children(func() {
		ui.Box().Style(style.Width(88), style.Height(88), style.Radius(22), style.Dynamic(func() style.Attr { return n.look().frame })).Children(func() { n.botImage(82) })
	})
	ui.Row().Style(fill, style.Gap(10), style.Justify(style.Center)).Children(func() {
		for i, col := range botTints {
			ui.ButtonBase().Key(col).Label("Color "+col).
				Style(style.Width(23), style.Height(23), style.Radius(12), style.Background(style.Hex(col)), style.Cursor(style.CursorPointer),
					style.When(n.read(func() bool { return d.Tint == i }), style.BorderWidth(2), style.BorderColor(p.TextPrimary))).
				OnClick(func() { n.change(func() { d.Tint = i }) })
		}
	})
	theme.HDivider(p.BorderSubtle)
	ui.Row().Style(fill, style.Justify(style.Center)).Children(func() {
		ui.Column().Style(style.Width(336), style.MaxWidth(style.Percent(100))).Children(func() {
			n.picturePicker(n.read(func() string { return d.Avatar }), func(avatar string) {
				d.generator.stop()
				d.Avatar, d.picture, d.png = avatar, nil, nil
			})
		})
	})
	n.avatarGenerator(&d.generator, func(data []byte, pic *ui.Bitmap) {
		d.picture, d.png = pic, data
		d.Panel = ""
	})
	uikit.Button("Done", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Block: true}).Key("picture-done").OnClick(func() { n.change(func() { n.show("") }) })
}

// importPage lists the bots of other apps found on this computer.
func (n *newBotDialog) importPage() {
	s, d := n.s, n.d
	type found struct {
		app, name, path, agent string
		imported               bool
	}
	rows := rx.DeriveDeep(func() []found {
		var rows []found
		for _, src := range s.Sources {
			for _, b := range src.Bots {
				rows = append(rows, found{src.App, b.Name, b.AbsolutePath, b.RuntimeAgent, b.ImportedAs != nil})
			}
		}
		return rows
	}, &s.Rev)
	type status struct {
		searching bool
		problem   string
	}
	ui.DynamicOn(n.read(func() status {
		if s.Busy["sources"] {
			return status{searching: true}
		}
		return status{problem: s.ActionError}
	}), func(at status) {
		if at.searching {
			ui.Text("Looking for local bots…").Style(style.TextColor(n.p.TextMuted))
			return
		}
		if at.problem != "" {
			ui.Text(at.problem).Style(style.TextColor(n.p.Danger))
			return
		}
		ui.For(rows, func(b found) string { return b.app + b.path }, func(b found) {
			n.action("source-"+b.app+b.path, b.name+" · "+b.app+choose(b.imported, " · Already imported", ""), rx.Const(b.imported), func() {
				d.Name, d.ImportApp, d.ImportPath = b.name, b.app, b.path
				d.Agent, d.PickedAgent = indexOf(agents, b.agent), b.agent != ""
				d.Panel = ""
			})
		})
		ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
			ui.Text("No local bots found in Orca, OpenClaw, Hermes or OpenBot.").Style(style.TextColor(n.p.TextMuted))
		})
	})
}
