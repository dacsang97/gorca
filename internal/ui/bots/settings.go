package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type botPreferences struct {
	generator             avatarDraft
	page, focus, at, name string
	workTarget            string
	renaming, remove      bool
	agentSearch           string
	confirmAgent          string
	connectors            *connectorPage
	skills, topics        *homeListing
	tool, removeTool      string
	signInTool, address   string
	inheritedOpen         bool
	editor                *ToolEditor
	scan                  *skillScan
	look                  *pictureLook
	bindTo                string // the project waiting for confirmation; "" is None
	confirmBind           bool   // the owner must confirm that binding bindTo clears the secret grants
	binding               bool
}

// homeListing is what a folder of the bot's home holds.
type homeListing struct {
	names   []string
	err     error
	loading bool
}

func (d *DetailPanel) openPreferences(b Bot, page string) {
	d.prefs.generator.stop()
	d.settings = true
	old := d.prefs
	d.prefs = botPreferences{page: page, focus: b.LookFocus, at: b.TidyAt, scan: old.scan, skills: old.skills, topics: old.topics}
	if page == "codeWork" || page == "questions" {
		d.prefs.page, d.prefs.workTarget = "", page
	}
	if page != "Connectors" {
		d.prefs.connectors = old.connectors // the Connectors page itself always reads them afresh
	}
}

// ShowSettings opens b's settings in its right panel, on page or on their first one when page is "".
func (s *State) ShowSettings(b Bot, page string) {
	defer s.Rev.Touch()
	d := &s.Panel
	d.own(b.ID)
	s.Page, d.Hidden, d.tab = "", false, panelHome
	d.home()
	d.openPreferences(b, page)
}

// RefreshConnectors marks the connectors view to reload in place without losing open folds.
func (d *DetailPanel) RefreshConnectors() {
	if d.prefs.connectors != nil {
		d.prefs.connectors.stale = true
	}
}

func (v *view) prefs() *botPreferences { return &v.s.Panel.prefs }

// settingsBack leaves what is open in the settings, the innermost first.
func (v *view) settingsBack() {
	prefs := v.prefs()
	prefs.generator.stop()
	v.s.ClearKeys()
	switch {
	case prefs.confirmAgent != "":
		prefs.confirmAgent = ""
	case prefs.removeTool != "":
		prefs.removeTool = ""
	case prefs.tool != "":
		prefs.tool = ""
	case prefs.renaming:
		prefs.renaming = false
	case prefs.remove:
		prefs.remove = false
	case prefs.page != "":
		prefs.page = ""
	default:
		v.s.Panel.settings = false
	}
}

func (v *view) settings() {
	s, prefs := v.s, v.prefs()
	page := v.read(func() string { return prefs.page })
	ui.Show(v.read(func() bool { return s.NewBot == nil && prefs.editor == nil }), func() {
		ui.Shortcut(0, ui.KeyEscape, func() { v.change(v.settingsBack) })
	})
	v.settingsHeader(page)
	theme.HDivider(v.p.BorderSubtle)
	ui.DynamicOn(page, func(name string) {
		ui.ScrollView().Key("bot-prefs-"+v.botID+"-"+name).Style(fill, style.Height(style.Fill)).Children(func() {
			ui.Column().Style(fill, style.Padding(12), style.Gap(16)).Children(func() {
				if name == "" {
					v.settingsRoot()
				} else {
					v.settingsPage(name)
				}
			})
		})
	})
	ui.DynamicOn(v.read(func() *ToolEditor { return prefs.editor }), func(e *ToolEditor) {
		if e != nil {
			v.toolEditor(e)
		}
	})
}

func (v *view) settingsHeader(page func() string) {
	s, p, prefs := v.s, v.p, v.prefs()
	header := ui.Row().Style(fill, style.Height(44), style.NoShrink(true), style.Padding(0, 6, 0, 6), style.Gap(4), style.Align(style.Center))
	size := header.Size()
	header.Children(func() {
		title := v.read(func() string {
			switch {
			case prefs.page == "":
				return "Back to bot home"
			case prefs.tool != "":
				return "Back to Tools"
			}
			return "Back to Settings"
		})
		uikit.ActionIcon(icons.ChevronLeft, p, uikit.ActionIconProps{TitleFunc: title, BoxSize: theme.ControlSM, GlyphSize: 15}).
			Key("settings-back").OnClick(func() { v.change(v.settingsBack) })
		crumb := func(key string, label func() string, run func()) {
			ui.ButtonBase().Key(key).Label(label).
				Style(style.Shrink(1), style.MinWidth(0), style.Padding(4, 3), style.Radius(4), style.Cursor(style.CursorPointer), v.hoverFill()).
				OnClick(func() { v.change(run) }).
				Children(func() {
					ui.Text(label).Style(oneLine, style.MinWidth(0), style.FontSize(theme.FontBase), style.TextColor(p.TextSecondary))
				})
			ui.Text("/").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted))
		}
		crumb("bot-home", func() string { return v.bot().Name }, func() {
			s.ClearKeys()
			prefs.generator.stop()
			s.Panel.settings = false
		})
		// A narrow panel keeps its room for the page's own title.
		ui.Show(func() bool { return page() != "" && (page() == "Tools" || size.Get().Width > 300) }, func() {
			crumb("bot-settings", func() string { return "Settings" }, func() {
				s.ClearKeys()
				s.Panel.openPreferences(v.bot(), "")
			})
		})
		ui.Text(func() string { return choose(page() == "", "Settings", page()) }).
			Style(style.FontSize(theme.FontBase), semibold, style.TextColor(p.TextPrimary), style.SingleLine(true), style.NoShrink(true))
	})
}

func (v *view) inset(title string, body func()) {
	ui.Column().Style(fill, style.Gap(6)).Children(func() {
		if title != "" {
			ui.Text(title).Style(style.Padding(0, 0, 0, 12), v.small(v.p.TextMuted), medium)
		}
		ui.Column().Style(fill, style.Radius(10), style.Overflow(style.Clip), style.Background(insetFill)).Children(body)
	})
}

// divided makes parts with a line between each.
func (v *view) divided(parts ...func()) {
	for i, part := range parts {
		if i > 0 {
			theme.HDivider(v.p.BorderSubtle)
		}
		part()
	}
}

// pref is a row of the settings. It opens a page, holds a control, or both.
type pref struct {
	icon    *ui.SVG
	title   string
	value   func() string // nil is none
	open    func()
	control func()
}

func (v *view) prefRow(row pref) {
	p := v.p
	value := func() string {
		if row.value == nil {
			return ""
		}
		return row.value()
	}
	ui.Row().Style(fill, style.MinHeight(36), style.Align(style.Center), style.Padding(0, 10, 0, 0), style.Gap(4)).Children(func() {
		var body ui.Element
		if row.open != nil {
			body = ui.ButtonBase().Key("pref-"+row.title).Label("Open "+row.title).
				Style(style.Direction(style.Horizontal), style.Cursor(style.CursorPointer), v.hoverFill()).
				OnClick(func() { v.change(row.open) })
		} else {
			body = ui.Row()
		}
		body.Style(grow, style.MinHeight(36), style.Padding(5, 0, 5, 12), style.Gap(6), style.Align(style.Center)).Children(func() {
			if row.icon != nil {
				ui.Icon(row.icon).Style(square(15), style.TextColor(p.TextSecondary))
			}
			valued := func() bool { return value() != "" }
			ui.Text(row.title).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), style.MinWidth(0),
				style.When(valued, style.SingleLine(true), style.NoShrink(true)))
			ui.Box().Style(grow)
			ui.Show(valued, func() { ui.Text(value).Style(v.small(p.TextMuted), oneLine, style.Shrink(1), style.MinWidth(0)) })
			if row.open != nil && row.control == nil {
				ui.Icon(icons.ChevronRight).Style(square(14), style.TextColor(p.TextMuted))
			}
		})
		if row.control != nil {
			row.control()
			if row.open != nil {
				v.panelIcon("Configure "+row.title, icons.ChevronRight, row.open)
			}
		}
	})
}

func (v *view) prefSwitch(title string, on func(Bot) bool, set func(bool)) func() {
	return func() {
		v.toggle(func() bool { return on(v.bot()) }, set, uikit.SwitchProps{Label: "Toggle " + title, Size: theme.SizeSM}).Key("toggle-" + title)
	}
}

// rename edits the bot's name in place.
func (v *view) rename() {
	s, d, p := v.s, v.prefs(), v.p
	ui.Show(v.read(func() bool { return d.renaming }), func() {
		save := func() {
			name := strings.TrimSpace(d.name)
			if botNameError(name, v.botID, s.Bots) != "" {
				return
			}
			if name != v.bot().Name && v.cb.OnRename != nil {
				v.cb.OnRename(v.bot(), name)
			}
			d.renaming = false
		}
		v.input(func() string { return d.name }, func(name string) { d.name = name }, uikit.InputProps{
			Label: "Bot name", Grow: true, Size: theme.SizeSM, AutoFocus: true, Invalid: func() bool { return v.renameProblem() != "" },
		}).OnSubmit(func() { v.change(save) }).Key("bot-name")
		v.panelIcon("Save name", icons.Check, save)
	}, func() {
		edit := func() { d.name, d.renaming = v.bot().Name, true }
		ui.ButtonBase().Key("rename").Label("Rename bot").
			Style(grow, style.Direction(style.Horizontal), style.Justify(style.Start), style.Align(style.Center), style.Cursor(style.CursorPointer)).
			OnClick(func() { v.change(edit) }).
			Children(func() {
				ui.Text(func() string { return v.bot().Name }).Style(style.FontSize(theme.FontMD), semibold, style.TextColor(p.TextPrimary), oneLine)
			})
		v.panelIcon("Edit name", icons.Rename, edit)
	})
}

func (v *view) renameProblem() string {
	v.s.Rev.Track()
	d := v.prefs()
	if !d.renaming {
		return ""
	}
	return botNameError(strings.TrimSpace(d.name), v.botID, v.s.Bots)
}
