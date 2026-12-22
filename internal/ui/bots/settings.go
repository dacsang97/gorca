package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type botPreferences struct {
	generator             avatarDraft
	page, focus, at, name string
	renaming, remove      bool
	connectors            *connectorPage
	skills, topics        *homeListing
	tool, removeTool      string
	signInTool, address   string
	inheritedOpen         bool
	editor                *ToolEditor
	scan                  *skillScan
	look                  *pictureLook
	bindTo                string // a project waiting for the owner to confirm clearing the secret grants
	binding               bool
}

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
	if page != "Connectors" {
		d.prefs.connectors = old.connectors // the Connectors page itself always reads them afresh
	}
}

// ensureSettingsData reads, once per open Settings, what the rows' counts and labels are made of.
func ensureSettingsData(s *State, b Bot, cb Callbacks) {
	prefs := &s.Panel.prefs
	ensureSkillScan(prefs, b, cb, false)
	if b.WorkspaceID != "" {
		ensureSkills(prefs, b, cb)
		ensureTopics(prefs, b, cb)
	}
	ensureConnectors(prefs, b, cb)
	if cb.SettingsAgents != nil {
		cb.SettingsAgents() // starts the agent list the Picture page's Generate section waits for
	}
}

func ensureSkills(prefs *botPreferences, b Bot, cb Callbacks) {
	if prefs.skills != nil || cb.LoadSkills == nil {
		return
	}
	f := &homeListing{loading: true}
	prefs.skills = f
	cb.LoadSkills(b, func(names []string, err error) { f.names, f.err, f.loading = names, err, false })
}

func ensureTopics(prefs *botPreferences, b Bot, cb Callbacks) {
	if prefs.topics != nil || cb.LoadTopics == nil {
		return
	}
	f := &homeListing{loading: true}
	prefs.topics = f
	cb.LoadTopics(b, func(names []string, err error) { f.names, f.err, f.loading = names, err, false })
}

func renderSettings(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := &s.Panel
	prefs := &d.prefs
	back := func() {
		prefs.generator.stop()
		s.ClearKeys()
		switch {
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
			d.settings = false
		}
	}
	if s.NewBot == nil && prefs.editor == nil {
		c.OnWindowShortcut(0, ui.KeyEscape, back)
	}
	header := ui.Row(c).FillWidth().Height(44).Shrink(0).PaddingX(6).Gap(4).AlignItems(ui.Center)
	header.Children(func() {
		title := "Back to bot home"
		if prefs.page != "" {
			title = "Back to Settings"
			if prefs.tool != "" {
				title = "Back to Tools"
			}
		}
		if panelIcon(c, title, icons.ChevronLeft, p) {
			back()
		}
		crumb := func(key, label string, click func()) {
			btn := ui.ButtonBase(c.Key(key)).Label(label).Shrink(1).MinWidth(0).Padding(4, 3).Radius(4).Cursor(ui.CursorPointer)
			if btn.Hovered() {
				btn.Background(p.FillTertiary)
			}
			btn.Children(func() {
				ui.Text(c, label).SingleLine().MinWidth(0).Ellipsis("…").FontSize(theme.FontBase).TextColor(p.TextSecondary)
			})
			if btn.Clicked() {
				click()
			}
			ui.Text(c, "/").FontSize(theme.FontBase).TextColor(p.TextMuted)
		}
		crumb("bot-home", b.Name, func() { s.ClearKeys(); prefs.generator.stop(); d.settings = false })
		label := "Settings"
		if prefs.page != "" {
			if header.LayoutBounds().W > 300 || prefs.page == "Tools" {
				crumb("bot-settings", "Settings", func() { s.ClearKeys(); d.openPreferences(b, "") })
			}
			label = prefs.page
		}
		ui.Text(c, label).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Shrink(0)
	})
	theme.HDivider(c, p.BorderSubtle)
	ui.Scroll(c.Key("bot-prefs-" + b.ID + "-" + prefs.page)).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(12).Gap(16).Children(func() {
			if prefs.page == "" {
				settingsRoot(c, s, b, cb)
			} else {
				settingsPage(c, s, b, cb)
			}
		})
	})
	if prefs.editor != nil {
		renderToolEditor(c, s, b, cb, prefs.editor)
	}
}

func inset(c *ui.Context, p theme.Palette, title string, body func()) {
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		if title != "" {
			ui.Text(c, title).PaddingLeft(12).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextMuted)
		}
		ui.Column(c).FillWidth().Radius(10).Clip().Background(p.TextPrimary.Alpha(.04)).Children(body)
	})
}

func prefRow(c *ui.Context, p theme.Palette, icon *ui.SVG, title, value string, open func(), control func()) {
	ui.Row(c).FillWidth().MinHeight(36).AlignItems(ui.Center).PaddingRight(10).Gap(4).Children(func() {
		var row ui.Element
		if open != nil {
			row = ui.ButtonBase(c.Key("pref-" + title)).Row().Label("Open " + title).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row.Background(p.FillTertiary)
			}
		} else {
			row = ui.Row(c)
		}
		row.Grow(1).MinWidth(0).MinHeight(36).Padding(5, 0, 5, 12).Gap(6).AlignItems(ui.Center).Children(func() {
			if icon != nil {
				ui.Icon(c, icon).Size(15, 15).TextColor(p.TextSecondary).Shrink(0)
			}
			label := ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			if value == "" {
				label.MinWidth(0).Shrink(1).Wrap()
			} else {
				label.SingleLine().Shrink(0)
			}
			ui.Box(c).Grow(1).MinWidth(0)
			if value != "" {
				ui.Text(c, value).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
			if open != nil && control == nil {
				ui.Icon(c, icons.ChevronRight).Size(14, 14).Shrink(0).TextColor(p.TextMuted)
			}
		})
		if open != nil && row.Clicked() {
			open()
		}
		if control != nil {
			control()
			if open != nil && panelIcon(c, "Configure "+title, icons.ChevronRight, p) {
				open()
			}
		}
	})
}

func prefSwitch(c *ui.Context, p theme.Palette, title string, on bool, change func(bool)) func() {
	return func() {
		if uikit.Switch(c.Key("toggle-"+title), &on, p, uikit.SwitchProps{Label: "Toggle " + title, Size: theme.SizeSM}) {
			change(on)
		}
	}
}

func settingsRoot(c *ui.Context, s *State, b Bot, cb Callbacks) {
	p, d := cb.Palette, &s.Panel.prefs
	ensureSettingsData(s, b, cb)
	goTo := func(page string) func() { return func() { s.Panel.openPreferences(b, page) } }
	inset(c, p, "", func() {
		ui.Row(c).FillWidth().Padding(12).Gap(10).AlignItems(ui.Center).Children(func() {
			pic := ui.ButtonBase(c.Key("picture")).Size(36, 36).Radius(8).Clip().Background(p.FillTertiary).Justify(ui.Center).AlignItems(ui.Center).Label("Change picture").Cursor(ui.CursorPointer)
			pic.Children(func() {
				if _, ok := botLookBox(c, b, 36); ok {
					return
				}
				if avatar := Picture(b.Avatar); avatar != nil {
					ui.Image(c, avatar).Size(36, 36)
				} else {
					icons.RenderAgent(c, b.Agent, 20, p.TextPrimary)
				}
			})
			if pic.Clicked() {
				goTo("Picture")()
			}
			if !d.renaming {
				name := ui.ButtonBase(c.Key("rename")).Grow(1).MinWidth(0).Row().Justify(ui.Start).AlignItems(ui.Center).Label("Rename bot").Cursor(ui.CursorPointer)
				name.Children(func() {
					ui.Text(c, b.Name).FontSize(theme.FontMD).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
				})
				if name.Clicked() || panelIcon(c, "Edit name", icons.Rename, p) {
					d.name = b.Name
					d.renaming = true
				}
				return
			}
			problem := botNameError(strings.TrimSpace(d.name), b.ID, s.Bots)
			input := uikit.Input(c.Key("bot-name"), &d.name, p, uikit.InputProps{Label: "Bot name", Grow: true, Size: theme.SizeSM, AutoFocus: true, Invalid: problem != ""})
			save := panelIcon(c, "Save name", icons.Check, p)
			name := strings.TrimSpace(d.name)
			if (input.Submitted() || save) && botNameError(name, b.ID, s.Bots) == "" {
				if name != b.Name && cb.OnRename != nil {
					cb.OnRename(b, name)
				}
				d.renaming = false
			}
		})
		if d.renaming {
			if problem := botNameError(strings.TrimSpace(d.name), b.ID, s.Bots); problem != "" {
				ui.Text(c, problem).Padding(0, 12, 10, 12).FontSize(theme.FontSM).TextColor(p.Warning).Wrap()
			}
		}
	})
	inset(c, p, "Agent", func() {
		prefRow(c, p, icons.Bot, "Agent", agentNames[indexOf(agents, b.Agent)], goTo("Agent"), nil)
		theme.HDivider(c, p.BorderSubtle)
		prefRow(c, p, icons.Shield, "Permissions", modeNames[indexOf(permModes, b.PermissionMode)], goTo("Permissions"), nil)
		theme.HDivider(c, p.BorderSubtle)
		prefRow(c, p, icons.Desktop, "Computer", "This computer", goTo("Computer"), nil)
		theme.HDivider(c, p.BorderSubtle)
		prefRow(c, p, icons.Folder, "Bound project", boundProjectLabel(b, d.scan), goTo("Bound project"), nil)
		theme.HDivider(c, p.BorderSubtle)
		prefRow(c, p, icons.Activity, "Active", "", nil, prefSwitch(c, p, "Active", !b.Paused, func(on bool) { cb.OnPause(b, !on) }))
	})
	if b.Agent == "claude" {
		inset(c, p, "Schedule", func() {
			var frequency, at string
			if b.LookAroundOn {
				for _, opt := range lookFrequencies {
					if b.LookAroundAt == opt.id {
						frequency = opt.short
					}
				}
			}
			if b.TidyUpOn {
				at = b.TidyAt
			}
			prefRow(c, p, icons.Search, "Look around", frequency, goTo("Look around"), prefSwitch(c, p, "Look around", b.LookAroundOn, func(on bool) { cb.OnLookAround(b, on) }))
			theme.HDivider(c, p.BorderSubtle)
			prefRow(c, p, icons.Clock, "Memory upkeep", at, goTo("Memory upkeep"), prefSwitch(c, p, "Memory upkeep", b.TidyUpOn, func(on bool) { cb.OnTidyUp(b, on, b.TidyEvery, b.TidyAt) }))
		})
	}
	inset(c, p, "Items", func() {
		prefRow(c, p, icons.Clock, "Stale after", "", nil, func() {
			options := make([]uikit.Option[string], 0, len(staleDays))
			label := func(v string) string {
				if v == "never" {
					return "Never"
				}
				return v + " days"
			}
			for _, v := range staleDays {
				options = append(options, uikit.Option[string]{Value: v, Label: label(v)})
			}
			v := b.ItemsStale
			uikit.Select(c.Key("stale"), &v, label(v), options, p, uikit.SelectProps{Label: "Mark items stale after", Size: theme.SizeSM})
			if v != b.ItemsStale {
				cb.OnItemsStale(b, v)
			}
		})
	})
	if b.WorkspaceID != "" {
		inset(c, p, "Soul and memory", func() {
			prefRow(c, p, icons.Sparkles, "Soul", "", goTo("Soul"), nil)
			theme.HDivider(c, p.BorderSubtle)
			prefRow(c, p, icons.Layers, "Memory", topicsCountLabel(d.topics), goTo("Memory"), nil)
		})
	}
	inset(c, p, "Access", func() {
		prefRow(c, p, icons.Plug, "Connectors", connectorsCountLabel(d.connectors), goTo("Connectors"), nil)
		theme.HDivider(c, p.BorderSubtle)
		prefRow(c, p, icons.Hammer, "Tools", fmt.Sprint(len(s.Detail(b.ID).Tools)+len(s.Detail(b.ID).Inherited)), goTo("Tools"), nil)
		if b.WorkspaceID != "" {
			theme.HDivider(c, p.BorderSubtle)
			prefRow(c, p, icons.File, "Skills", skillsCountLabel(d.skills, d.scan), goTo("Skills"), nil)
		}
	})
	inset(c, p, "Notifications", func() {
		for i, n := range []struct{ key, title string }{{"needsPermission", "When it needs your permission"}, {"taskComplete", "When it finishes"}, {"couldNotFinish", "When it could not finish"}} {
			if i > 0 {
				theme.HDivider(c, p.BorderSubtle)
			}
			prefRow(c, p, nil, n.title, "", nil, prefSwitch(c, p, n.title, b.Notifications[n.key], func(on bool) { cb.OnNotification(b, n.key, on) }))
		}
	})
	if !d.remove {
		if uikit.Button(c.Key("delete-bot"), "Delete bot…", p, uikit.ButtonProps{Icon: icons.Trash, Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
			d.remove = true
		}
	} else {
		panelNote(c, "Delete "+b.Name+"? Its home folder will stay on disk.", p)
		ui.Row(c).Gap(8).Children(func() {
			if action(c, "cancel-delete", "Cancel", p, false) {
				d.remove = false
			}
			if uikit.Button(c.Key("confirm-delete"), "Delete bot", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM, Disabled: s.Busy["remove"]}).Clicked() {
				cb.OnDelete(b)
			}
		})
	}
}
