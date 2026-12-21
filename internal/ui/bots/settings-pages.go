package bots

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

var lookFrequencies = []struct{ id, name, short string }{
	{"mornings", "Mornings", "08:00"},
	{"twice-daily", "Twice daily", "2×/day"},
	{"every-4h", "Every 4 hours", "4h"},
	{"every-2h", "Every 2 hours", "2h"},
}

var modeNames = []string{"Ask first", "Accept edits", "Plan"}

func settingsPage(c *ui.Context, s *State, b Bot, cb Callbacks) {
	p, d := cb.Palette, &s.Panel.prefs
	note := func(text string) { ui.Text(c, text).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap() }
	choose := func(title, detail string, checked, disabled bool, agent string) bool {
		row := ui.ButtonBase(c.Key("choice-" + title)).FillWidth().Padding(12).Label(title).Disabled(disabled).Cursor(ui.CursorPointer)
		if row.Hovered() && !disabled {
			row.Background(p.FillTertiary)
		}
		row.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				if agent != "" {
					icons.RenderAgent(c, agent, 16, p.TextPrimary)
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
					if detail != "" {
						note(detail)
					}
				})
				if checked {
					ui.Icon(c, icons.Check).Size(15, 15).Shrink(0).TextColor(p.TextPrimary)
				}
			})
		})
		return row.Clicked() && !checked && !disabled
	}
	switch d.page {
	case "Picture":
		if cb.UploadAvatar != nil {
			d.generator.render(c, cb, func(data []byte, _ *ui.Bitmap) { cb.UploadAvatar(b, data); d.page = "" })
		}
		picturePicker(c, p, b.Avatar, func(v string) {
			d.generator.stop()
			if cb.OnPicture != nil {
				cb.OnPicture(b, v)
			}
			d.page = ""
		})
	case "Agent":
		var available map[string]bool
		if cb.SettingsAgents != nil {
			available = cb.SettingsAgents()
		}
		note("Changing the agent starts new sessions for this bot’s chats.")
		inset(c, p, "", func() {
			for i, id := range agents {
				if i > 0 {
					theme.HDivider(c, p.BorderSubtle)
				}
				missing := available != nil && !available[id]
				detail := ""
				if missing {
					detail = "Unavailable on this computer"
				}
				if choose(agentNames[i], detail, id == b.Agent, missing, id) {
					cb.OnSetAgent(b, id)
					d.page = ""
				}
			}
		})
	case "Permissions":
		descriptions := []string{"Ask before making changes.", "Allow file edits. Other actions may still need approval.", "Read and plan without making changes."}
		if b.Agent == "omp" {
			descriptions[1] = "Oh My Pi asks before each tool call, including file edits."
		}
		inset(c, p, "", func() {
			for i, id := range permModes {
				if i > 0 {
					theme.HDivider(c, p.BorderSubtle)
				}
				if choose(modeNames[i], descriptions[i], id == b.PermissionMode, false, "") {
					cb.OnSetPermMode(b, id)
					d.page = ""
				}
			}
		})
	case "Computer":
		inset(c, p, "", func() {
			prefRow(c, p, icons.Desktop, "This computer", "Local", nil, nil)
			theme.HDivider(c, p.BorderSubtle)
			folder := ""
			if cb.FolderPath != nil {
				folder = cb.FolderPath(b)
			}
			prefRow(c, p, icons.Folder, "Folder", b.Folder, nil, func() {
				if folder != "" && panelIcon(c, "Copy path", icons.Copy, p) {
					c.WriteClipboard(folder)
				}
			})
			if folder != "" {
				ui.Column(c).FillWidth().Padding(0, 12, 10, 12).Children(func() { note(folder) })
				if cb.RevealFolder != nil && action(c, "reveal-home", "Show in file manager", p, false) {
					cb.RevealFolder(folder)
				}
			}
		})
		if b.WorkspaceID != "" && action(c, "browse-home", "Browse bot files", p, false) {
			s.Panel.tab = panelFiles
			s.Panel.settings = false
			s.ClearKeys()
		}
		note("This computer runs the bot’s chats, tools and automations.")
	case "Look around":
		note("Use this agent’s allowance to look for useful next steps. These runs are read-only.")
		inset(c, p, "", func() {
			prefRow(c, p, icons.Search, "Look around", "", nil, prefSwitch(c, p, "Look around", b.LookAroundOn, func(v bool) { cb.OnLookAround(b, v) }))
			prefRow(c, p, nil, "Weekdays only", "", nil, prefSwitch(c, p, "Weekdays only", b.WeekdaysOnly, func(v bool) { cb.OnLookOptions(b, map[string]any{"weekdaysOnly": v}) }))
		})
		inset(c, p, "Frequency", func() {
			for _, opt := range lookFrequencies {
				if choose(opt.name, "", b.LookAroundAt == opt.id, false, "") {
					cb.OnLookOptions(b, map[string]any{"every": opt.id})
				}
			}
		})
		note("Focus")
		uikit.Input(c.Key("focus"), &d.focus, p, uikit.InputProps{Label: "Focus", Placeholder: "What should the bot look for?", Invalid: utf8.RuneCountInString(d.focus) > 500})
		if action(c, "save-focus", "Save focus", p, strings.TrimSpace(d.focus) == b.LookFocus || utf8.RuneCountInString(d.focus) > 500) {
			cb.OnLookOptions(b, map[string]any{"focus": strings.TrimSpace(d.focus)})
		}
		if b.LookAroundOn && action(c, "look-now", "Look now", p, s.Busy["look-now"] || b.Paused) {
			cb.OnLookNow(b)
		}
	case "Memory upkeep":
		note("Organize old or detailed entries in MEMORY.md. You can undo changes from Memory history.")
		inset(c, p, "", func() {
			prefRow(c, p, icons.Clock, "Memory upkeep", "", nil, prefSwitch(c, p, "Memory upkeep", b.TidyUpOn, func(v bool) { cb.OnTidyUp(b, v, b.TidyEvery, b.TidyAt) }))
			for _, opt := range []struct{ id, name string }{{"night", "Nightly"}, {"week", "Weekly"}} {
				if choose(opt.name, "", b.TidyEvery == opt.id, false, "") {
					cb.OnTidyUp(b, b.TidyUpOn, opt.id, b.TidyAt)
				}
			}
		})
		note("Local time · HH:MM")
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			uikit.Input(c.Key("upkeep-at"), &d.at, p, uikit.InputProps{Label: "Local time", Grow: true})
			at, err := time.Parse("15:04", d.at)
			if action(c, "save-time", "Save time", p, err != nil || at.Format("15:04") != d.at || d.at == b.TidyAt) {
				cb.OnTidyUp(b, b.TidyUpOn, b.TidyEvery, d.at)
			}
		})
		if action(c, "run-upkeep", "Run now", p, b.Paused || s.Busy["upkeep"]) {
			cb.OnUpkeepNow(b)
		}
	case "Soul", "Memory":
		file := "SOUL.md"
		if d.page == "Memory" {
			file = "MEMORY.md"
			note("Saving changes records them in the bot’s memory history.")
		} else {
			note("Edit the bot’s identity, instructions and working style.")
		}
		if uikit.Button(c.Key(file), "Open "+file, p, uikit.ButtonProps{Icon: icons.File, Block: true, AlignStart: true}).Clicked() {
			cb.OnOpenFile(b, file)
		}
		if d.page == "Memory" {
			renderTopics(c, s, b, cb)
			rows := s.Detail(b.ID).Memory
			note("Memory history")
			if len(rows) == 0 {
				note("No memory changes yet.")
			}
			undone := map[string]bool{}
			for _, r := range rows {
				if r.By.Kind == "undo" {
					undone[r.By.Of] = true
				}
			}
			for _, r := range rows {
				ui.Column(c).FillWidth().Gap(6).Padding(10).Radius(10).Background(p.FillTertiary).Children(func() {
					if r.At > 0 {
						note(time.UnixMilli(r.At).Format("2 Jan 2006, 15:04") + " · " + r.By.Kind)
					}
					for _, l := range r.Change.Added {
						note("+ " + l.Line)
					}
					for _, l := range r.Change.Removed {
						note("− " + l.Line)
					}
					if undone[r.ID] {
						note("Undone")
					} else if r.Undoable && action(c, "undo-"+r.ID, "Undo", p, s.Busy[r.ID]) {
						cb.OnUndo(b, r.ID)
					}
				})
			}
		}
	case "Bound project":
		renderBoundProject(c, s, b, cb, note)
	case "Connectors":
		renderConnectors(c, s, b, cb, note)
	case "Tools":
		renderTools(c, s, b, cb)
	case "Skills":
		note("Local skills live in the skills folder of this bot’s home.")
		ensureSkills(d, b, cb)
		ensureSkillScan(d, b, cb, false)
		switch {
		case d.skills == nil:
			note("Skills are not available here.")
		case d.skills.loading:
			note("Loading skills…")
		case d.skills.err != nil:
			note(d.skills.err.Error())
		case len(d.skills.names) == 0:
			note("No local skills yet.")
		default:
			for _, name := range d.skills.names {
				if panelRow(c, "skill-"+name, name, "SKILL.md", icons.File, p) {
					cb.OnOpenFile(b, "skills/"+name+"/SKILL.md")
				}
			}
		}
		if d.skills != nil && action(c, "refresh-skills", "Refresh skills", p, d.skills.loading) {
			d.skills = nil
			ensureSkillScan(d, b, cb, true)
		}
		renderSkillProjects(c, s, b, cb, note)
	}
}
