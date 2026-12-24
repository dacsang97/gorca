package bots

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var lookFrequencies = []struct{ id, name, short string }{
	{"mornings", "Mornings", "08:00"},
	{"twice-daily", "Twice daily", "2×/day"},
	{"every-4h", "Every 4 hours", "4h"},
	{"every-2h", "Every 2 hours", "2h"},
}

var modeNames = []string{"Ask first", "Accept edits", "Plan"}

func (v *view) note[S ui.StringValue](text S) {
	ui.Text(text).Style(v.small(v.p.TextMuted))
}

// option is one of the choices of a settings page.
type option struct {
	title, detail string
	agent         string // its mark, if any
	missing       bool   // cannot be chosen
}

// choice draws an option, which picking runs unless it is the one in force.
func (v *view) choice(at option, checked func() bool, pick func()) {
	p := v.p
	ui.ButtonBase().Key("choice-"+at.title).Label(at.title).Disabled(at.missing).
		Style(fill, style.Padding(12), style.Cursor(style.CursorPointer), v.hoverFill(), style.Disabled(style.Background(style.Transparent))).
		OnClick(func() {
			if !ui.Untrack(checked) {
				v.change(pick)
			}
		}).
		Children(func() {
			ui.Row().Style(fill, style.Align(style.Center), style.Gap(8)).Children(func() {
				if at.agent != "" {
					icons.RenderAgent(at.agent, 16, p.TextPrimary)
				}
				ui.Column().Style(grow, style.Gap(4)).Children(func() {
					ui.Text(at.title).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary))
					if at.detail != "" {
						v.note(at.detail)
					}
				})
				ui.Show(checked, func() { ui.Icon(icons.Check).Style(square(15), style.TextColor(p.TextPrimary)) })
			})
		})
}

func (v *view) settingsPage(page string) {
	d, cb := v.prefs(), v.cb
	switch page {
	case "Picture":
		if cb.UploadAvatar != nil {
			v.avatarGenerator(&d.generator, func(data []byte, _ *ui.Bitmap) {
				cb.UploadAvatar(v.bot(), data)
				d.page = ""
			})
		}
		v.pictureLookPage()
	case "Agent":
		v.agentPage()
	case "Permissions":
		v.permissionsPage()
	case "Computer":
		v.computerPage()
	case "Look around":
		v.lookPage()
	case "Memory upkeep":
		v.upkeepPage()
	case "Soul":
		v.note("Edit the bot’s identity, instructions and working style.")
		v.openFile("SOUL.md")
	case "Memory":
		v.note("Saving changes records them in the bot’s memory history.")
		v.openFile("MEMORY.md")
		v.topics()
		v.memoryHistory()
	case "Bound project":
		v.boundProjectPage()
	case "Connectors":
		v.connectors()
	case "Tools":
		v.tools()
	case "Skills":
		v.skillsPage()
	}
}

func (v *view) openFile(file string) {
	uikit.Button("Open "+file, v.p, uikit.ButtonProps{Icon: icons.File, Block: true, AlignStart: true}).
		Key(file).OnClick(func() { v.change(func() { v.cb.OnOpenFile(v.bot(), file) }) })
}

func (v *view) agentPage() {
	missing := rx.DeriveDeep(func() []bool {
		missing := make([]bool, len(agents))
		if v.cb.SettingsAgents != nil {
			if available := v.cb.SettingsAgents(); available != nil {
				for i, id := range agents {
					missing[i] = !available[id]
				}
			}
		}
		return missing
	}, &v.s.Rev)
	v.note("Changing the agent starts new sessions for this bot’s chats.")
	v.inset("", func() {
		for i, id := range agents {
			if i > 0 {
				theme.HDivider(v.p.BorderSubtle)
			}
			ui.DynamicOn(func() bool { return missing.Get()[i] }, func(missing bool) {
				at := option{title: agentNames[i], agent: id, missing: missing, detail: choose(missing, "Unavailable on this computer", "")}
				v.choice(at, func() bool { return v.bot().Agent == id }, func() {
					v.cb.OnSetAgent(v.bot(), id)
					v.prefs().page = ""
				})
			})
		}
	})
}

func (v *view) permissionsPage() {
	choices := rx.DeriveDeep(func() []PermissionChoice { return PermissionChoices(v.bot().Agent, v.bot().PermissionMode) })
	v.inset("", func() {
		ui.For(choices, func(ch PermissionChoice) string { return ch.ID }, func(ch PermissionChoice) {
			ui.Show(func() bool { return choices.Get()[0].ID != ch.ID }, func() { theme.HDivider(v.p.BorderSubtle) })
			v.choice(option{title: ch.Name, detail: ch.Detail}, func() bool { return modeOf(v.bot()) == ch.ID }, func() {
				v.cb.OnSetPermMode(v.bot(), ch.ID)
				v.prefs().page = ""
			})
		})
	})
}

func (v *view) computerPage() {
	s, cb, c := v.s, v.cb, ui.Current()
	folder := rx.Derive(func() string {
		if cb.FolderPath == nil {
			return ""
		}
		return cb.FolderPath(v.bot())
	}, &s.Rev).Get
	found := func() bool { return folder() != "" }
	v.inset("", func() {
		b := ui.Untrack(v.bot)
		if b.MachineID != "" {
			name := b.MachineName
			if name == "" {
				name = "Remote machine"
			}
			v.prefRow(pref{icon: icons.Server, title: name, value: rx.Const("Remote")})
		} else {
			v.prefRow(pref{icon: icons.Desktop, title: "This computer", value: rx.Const("Local")})
		}
		theme.HDivider(v.p.BorderSubtle)
		v.prefRow(pref{icon: icons.Folder, title: "Folder", value: func() string { return v.bot().Folder }, control: func() {
			ui.Show(found, func() { v.panelIcon("Copy path", icons.Copy, func() { c.WriteClipboard(folder()) }) })
		}})
		ui.Show(found, func() {
			ui.Column().Style(fill, style.Padding(0, 12, 10, 12)).Children(func() { v.note(folder) })
			if cb.RevealFolder != nil && b.MachineID == "" {
				v.action("reveal-home", "Show in file manager", nil, func() { cb.RevealFolder(folder()) })
			}
		})
	})
	ui.Show(func() bool { return v.bot().WorkspaceID != "" }, func() {
		v.action("browse-home", "Browse bot files", nil, func() {
			s.Panel.tab, s.Panel.settings = panelFiles, false
			s.ClearKeys()
		})
	})
	v.note("This computer runs the bot’s chats, tools and automations.")
}

func (v *view) lookPage() {
	d, cb := v.prefs(), v.cb
	set := func(key string, value any) { cb.OnLookOptions(v.bot(), map[string]any{key: value}) }
	model := v.lookModel()
	v.note("Use this agent’s allowance to look for useful next steps. These runs are read-only.")
	v.inset("", func() {
		v.prefRow(pref{icon: icons.Search, title: "Look around", control: v.lookSwitch()})
	})
	ui.Show(func() bool { return model().Kind == lookUnavailable }, func() {
		v.note(func() string { return model().Detail + ". " + model().Note })
	})
	ui.Show(func() bool { return model().Kind == lookOff && model().Note != "" }, func() { v.note(func() string { return model().Note }) })
	// The rest is for a bot that looks: when it is off, the switch and what it does are all there is.
	ui.Show(func() bool { return v.bot().LookAroundOn && !v.bot().LookUnavailable }, func() {
		v.inset("", func() {
			v.prefRow(pref{title: "Weekdays only", control: v.prefSwitch("Weekdays only", func(b Bot) bool { return b.WeekdaysOnly }, func(on bool) { set("weekdaysOnly", on) })})
		})
		v.inset("Frequency", func() {
			for _, opt := range lookFrequencies {
				v.choice(option{title: opt.name, detail: lookHours(opt.id)}, func() bool { return v.bot().LookAroundAt == opt.id }, func() { set("every", opt.id) })
			}
		})
		v.note("Focus")
		focus := v.read(func() string { return d.focus })
		tooLong := func() bool { return utf8.RuneCountInString(focus()) > 500 }
		v.input(focus, func(text string) { d.focus = text }, uikit.InputProps{Label: "Focus", Placeholder: "What should the bot look for?", Invalid: tooLong}).Key("focus")
		v.action("save-focus", "Save focus", func() bool { return tooLong() || strings.TrimSpace(focus()) == v.bot().LookFocus }, func() { set("focus", strings.TrimSpace(d.focus)) })
		info := v.read(func() string {
			return lookPageText(lookInfoLines(v.bot(), v.detail().Look, len(v.detail().Suggestions), time.Now()))
		})
		ui.Show(func() bool { return info() != "" }, func() { v.note(info) })
		ui.Show(func() bool { return v.detail().Look.Error != "" }, func() {
			ui.Text(func() string { return "Last look failed: " + v.detail().Look.Error }).Style(v.small(v.p.Warning))
		})
		v.note("Looks run while GOrca is running on this computer, up to 12 scheduled looks a day, and each uses this agent’s allowance.")
		v.action("look-now", func() string { return choose(v.lookRunningNow(), "Looking around…", "Look now") }, v.lookNowWaits, func() { cb.OnLookNow(v.bot()) })
	})
}

func (v *view) upkeepPage() {
	d, cb := v.prefs(), v.cb
	v.note("Organize old or detailed entries in MEMORY.md. You can undo changes from Memory history.")
	v.inset("", func() {
		v.prefRow(pref{icon: icons.Clock, title: "Memory upkeep", control: v.upkeepSwitch()})
		for _, opt := range []struct{ id, name string }{{"night", "Nightly"}, {"week", "Weekly"}} {
			v.choice(option{title: opt.name}, func() bool { return v.bot().TidyEvery == opt.id }, func() {
				b := v.bot()
				cb.OnTidyUp(b, b.TidyUpOn, opt.id, b.TidyAt)
			})
		}
	})
	v.note("Local time · HH:MM")
	ui.Row().Style(fill, style.Align(style.Center), style.Gap(8)).Children(func() {
		at := v.read(func() string { return d.at })
		v.input(at, func(text string) { d.at = text }, uikit.InputProps{Label: "Local time", Grow: true}).Key("upkeep-at")
		v.action("save-time", "Save time", func() bool {
			t, err := time.Parse("15:04", at())
			return err != nil || t.Format("15:04") != at() || at() == v.bot().TidyAt
		}, func() {
			b := v.bot()
			cb.OnTidyUp(b, b.TidyUpOn, b.TidyEvery, d.at)
		})
	})
	busy := v.busy("upkeep")
	v.action("run-upkeep", "Run now", func() bool { return busy() || v.bot().Paused }, func() { cb.OnUpkeepNow(v.bot()) })
}

// memoryHistory lists the changes of the bot's memory, which the owner can undo.
func (v *view) memoryHistory() {
	type change struct {
		id, head       string
		added, removed []string
		undone, undo   bool
	}
	changes := rx.DeriveDeep(func() []change {
		rows := v.detail().Memory
		undone := map[string]bool{}
		for _, r := range rows {
			if r.By.Kind == "undo" {
				undone[r.By.Of] = true
			}
		}
		out := make([]change, len(rows))
		for i, r := range rows {
			ch := change{id: r.ID, undone: undone[r.ID], undo: r.Undoable}
			if r.At > 0 {
				ch.head = time.UnixMilli(r.At).Format("2 Jan 2006, 15:04") + " · " + r.By.Kind
			}
			for _, l := range r.Change.Added {
				ch.added = append(ch.added, l.Line)
			}
			for _, l := range r.Change.Removed {
				ch.removed = append(ch.removed, l.Line)
			}
			out[i] = ch
		}
		return out
	})
	v.note("Memory history")
	ui.Show(func() bool { return len(changes.Get()) == 0 }, func() { v.note("No memory changes yet.") })
	ui.For(changes, func(ch change) string { return ch.id }, func(ch change) {
		ui.Column().Style(fill, style.Gap(6), style.Padding(10), style.Radius(10), style.Background(v.p.FillTertiary)).Children(func() {
			if ch.head != "" {
				v.note(ch.head)
			}
			for _, line := range ch.added {
				v.note("+ " + line)
			}
			for _, line := range ch.removed {
				v.note("− " + line)
			}
			if ch.undone {
				v.note("Undone")
			} else if ch.undo {
				v.action("undo-"+ch.id, "Undo", v.busy(ch.id), func() { v.cb.OnUndo(v.bot(), ch.id) })
			}
		})
	})
}

// homeList follows a listing of the bot's home, which load reads while it is missing.
func (v *view) homeList(at **homeListing, load func(Bot, func([]string, error))) (names *ui.Memo[[]string], state func() (loading bool, problem string)) {
	ui.Watch(v.read(func() bool { return *at == nil }), func(missing, _ bool) {
		if !missing {
			return
		}
		list := &homeListing{loading: load != nil}
		v.change(func() { *at = list })
		if load != nil {
			load(v.bot(), func(names []string, err error) {
				v.change(func() { list.names, list.err, list.loading = names, err, false })
			})
		}
	})
	names = rx.DeriveDeep(func() []string {
		if *at == nil {
			return nil
		}
		return slices.Clone((*at).names)
	}, &v.s.Rev)
	return names, func() (bool, string) {
		v.s.Rev.Track()
		list := *at
		if list == nil || list.loading {
			return true, ""
		}
		if list.err != nil {
			return false, list.err.Error()
		}
		return false, ""
	}
}

// homeStatus shows a listing's state, or what it holds.
func (v *view) homeStatus(names *ui.Memo[[]string], state func() (bool, string), loading, none string, note func(string), list func()) {
	type status struct {
		text string // "" while there are names
	}
	ui.DynamicOn(func() status {
		busy, problem := state()
		switch {
		case busy:
			return status{loading}
		case problem != "":
			return status{problem}
		case len(names.Get()) == 0:
			return status{none}
		}
		return status{}
	}, func(at status) {
		if at.text != "" {
			note(at.text)
			return
		}
		list()
	})
}

func (v *view) skillsPage() {
	d := v.prefs()
	v.note("Local skills live in the skills folder of this bot’s home.")
	names, state := v.homeList(&d.skills, v.cb.LoadSkills)
	v.homeStatus(names, state, "Loading skills…", "No local skills yet.", func(text string) { v.note(text) }, func() {
		ui.For(names, itself, func(name string) {
			v.panelRow("skill-"+name, rx.Const(name), rx.Const("SKILL.md"), icons.File, func() { v.cb.OnOpenFile(v.bot(), "skills/"+name+"/SKILL.md") })
		})
	})
	v.action("refresh-skills", "Refresh skills", func() bool { busy, _ := state(); return busy }, func() {
		d.skills = nil
		v.ensureSkillScan(true)
	})
	v.skillProjects()
}

func (v *view) topics() {
	if v.cb.LoadTopics == nil {
		return
	}
	const archive = "archive.md"
	d := v.prefs()
	names, state := v.homeList(&d.topics, v.cb.LoadTopics)
	open := func(name string) func() { return func() { v.cb.OnOpenFile(v.bot(), "memory/"+name) } }
	v.inset("Topic files", func() {
		v.homeStatus(names, state, "Loading topics…", "No topic files yet.", func(text string) { v.panelNote(text) }, func() {
			files := rx.DeriveDeep(func() []string {
				return slices.DeleteFunc(slices.Clone(names.Get()), func(name string) bool { return name == archive })
			})
			ui.For(files, itself, func(name string) { v.panelRow("topic-"+name, rx.Const(name), nil, icons.File, open(name)) })
			ui.Show(func() bool { return slices.Contains(names.Get(), archive) }, func() {
				v.panelRow("archive", rx.Const(archive), rx.Const("Archived memories"), icons.Clock, open(archive))
			})
		})
		v.action("reload-topics", "Refresh topics", func() bool { busy, _ := state(); return busy }, func() { d.topics = nil })
	})
}

func itself(s string) string { return s }
