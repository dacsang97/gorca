package bots

import (
	"strconv"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// settingsRoot is the bot's settings, whose rows open their pages.
func (v *view) settingsRoot() {
	s, p, cb := v.s, v.p, v.cb
	row := func(icon *ui.SVG, title string, value func(Bot) string) func() {
		return func() {
			at := pref{icon: icon, title: title, open: v.openPreferences(title)}
			if value != nil {
				at.value = func() string { return value(v.bot()) }
			}
			v.prefRow(at)
		}
	}
	homed := func() bool { return v.bot().WorkspaceID != "" }
	d := v.prefs()
	// What the rows' counts and labels are made of is read once per open Settings.
	v.loadSkillScan()
	v.ensureConnectors()
	ui.Show(homed, func() {
		v.homeList(&d.skills, cb.LoadSkills)
		v.homeList(&d.topics, cb.LoadTopics)
	})
	if cb.SettingsAgents != nil {
		cb.SettingsAgents() // starts the agent list the Picture page's Generate section waits for
	}

	v.inset("", func() {
		ui.Row().Style(fill, style.Padding(12), style.Gap(10), style.Align(style.Center)).Children(func() {
			v.pictureButton("picture", "Change picture", 8, p.TextPrimary)
			v.rename()
		})
		ui.Show(func() bool { return v.renameProblem() != "" }, func() {
			ui.Text(v.renameProblem).Style(style.Padding(0, 12, 10, 12), v.small(p.Warning))
		})
	})
	v.inset("Agent", func() {
		v.divided(
			row(icons.Bot, "Agent and model", func(b Bot) string {
				var models tabstrip.LauncherModels
				if cb.AgentModels != nil {
					models = cb.AgentModels(b.MachineID, b.Agent)
				}
				return BotAgentAndModelSummary(b, models)
			}),
			row(icons.Shield, "Permissions", func(b Bot) string {
				hp := orcarpc.AgentPermissions{Default: orcarpc.PermAsk}
				known := true
				if cb.HostPermissions != nil {
					hp, known = cb.HostPermissions(b.MachineID)
				}
				return BotPermissionSummary(b, hp, known)
			}),
			row(icons.Desktop, "Computer", func(b Bot) string {
				if b.MachineID != "" {
					if b.MachineName != "" {
						return b.MachineName
					}
					return "Remote"
				}
				return "This computer"
			}),
			row(icons.Folder, "Bound project", func(b Bot) string { s.Rev.Track(); return boundProjectLabel(b, d.scan) }),
			func() {
				v.prefRow(pref{icon: icons.Activity, title: "Active", control: v.prefSwitch("Active", func(b Bot) bool { return !b.Paused }, func(on bool) { cb.OnPause(v.bot(), !on) })})
			},
		)
	})
	if cb.OnBotWork != nil {
		ui.Show(func() bool {
			b := v.bot()
			return b.EffectiveCodeWork != "" && b.EffectiveQuestions != ""
		}, func() {
			v.inset("How this bot works", func() {
				v.workRow("Use worker agents", "codeWork", "workers", "self", func(b Bot) (string, string) { return b.CodeWork, b.EffectiveCodeWork })
				theme.HDivider(p.BorderSubtle)
				v.workRow("Track tasks and questions", "questions", "needs-you", "chat", func(b Bot) (string, string) { return b.Questions, b.EffectiveQuestions })
			})
		})
	}
	v.inset("Schedule", v.scheduleRows)
	v.inset("Items", func() {
		v.prefRow(pref{icon: icons.Clock, title: "Stale after", control: func() {
			options := make([]uikit.Option[string], len(staleDays))
			for i, days := range staleDays {
				options[i] = uikit.Option[string]{Value: days, Label: choose(days == "never", "Never", days+" days")}
			}
			stale, changed := control(v, func() string { return v.bot().ItemsStale }, func(days string) {
				if b := v.bot(); days != b.ItemsStale {
					cb.OnItemsStale(b, days)
				}
			})
			uikit.Select(stale, rx.Const(options), p, uikit.SelectProps[string]{Label: "Mark items stale after", Size: theme.SizeSM, OnChange: changed}).Key("stale")
		}})
	})
	ui.Show(homed, func() {
		v.inset("Soul and memory", func() {
			v.divided(row(icons.Sparkles, "Soul", nil), row(icons.Layers, "Memory", func(Bot) string { s.Rev.Track(); return topicsCountLabel(d.topics) }))
		})
	})
	v.inset("Access", func() {
		v.divided(
			row(icons.Plug, "Connectors", func(Bot) string { s.Rev.Track(); return connectorsCountLabel(d.connectors) }),
			row(icons.Hammer, "Tools", func(Bot) string { return strconv.Itoa(len(v.detail().Tools) + len(v.detail().Inherited)) }),
		)
		ui.Show(homed, func() {
			theme.HDivider(p.BorderSubtle)
			row(icons.File, "Skills", func(Bot) string { s.Rev.Track(); return skillsCountLabel(d.skills, d.scan) })()
		})
	})
	v.inset("Notifications", func() {
		notify := func(key, title string) func() {
			return func() {
				v.prefRow(pref{title: title, control: v.prefSwitch(title, func(b Bot) bool { return b.Notifications[key] }, func(on bool) { cb.OnNotification(v.bot(), key, on) })})
			}
		}
		v.divided(
			notify("needsPermission", "When it needs your permission"),
			notify("taskComplete", "When it finishes"),
			notify("couldNotFinish", "When it could not finish"),
		)
	})

	if cb.OnExport != nil {
		ui.Show(homed, func() {
			uikit.Button("Export bot…", p, uikit.ButtonProps{Icon: icons.Upload, Variant: uikit.BtnGhost, Size: theme.SizeSM}).
				Key("export-bot").OnClick(func() { v.change(func() { cb.OnExport(v.bot()) }) })
		})
	}
	ui.Show(v.read(func() bool { return d.remove }), func() {
		v.panelNote(func() string { return "Delete " + v.bot().Name + "? Its home folder will stay on disk." })
		ui.Row().Style(style.Gap(8)).Children(func() {
			v.action("cancel-delete", "Cancel", nil, func() { d.remove = false })
			uikit.Button("Delete bot", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM, Disabled: v.read(func() bool { return s.Busy["remove"] })}).
				Key("confirm-delete").OnClick(func() { v.change(func() { cb.OnDelete(v.bot()) }) })
		})
	}, func() {
		uikit.Button("Delete bot…", p, uikit.ButtonProps{Icon: icons.Trash, Variant: uikit.BtnGhost, Size: theme.SizeSM}).
			Key("delete-bot").OnClick(func() { v.change(func() { d.remove = true }) })
	})
}

// Every bot can tidy memory without tools. Look around separately checks read-only access.
func (v *view) scheduleRows() {
	model := v.lookModel()
	look := func() {
		v.prefRow(pref{icon: icons.Search, title: "Look around", open: v.openPreferences("Look around"), control: v.lookSwitch(), value: func() string {
			switch m := model(); m.Kind {
			case lookUnavailable:
				return m.Detail
			case lookRunning:
				return "Looking…"
			case lookFailed:
				return "Failed"
			}
			if b := v.bot(); b.LookAroundOn {
				for _, opt := range lookFrequencies {
					if b.LookAroundAt == opt.id {
						return opt.short
					}
				}
			}
			return ""
		}})
	}
	upkeep := func() {
		v.prefRow(pref{icon: icons.Clock, title: "Memory upkeep", open: v.openPreferences("Memory upkeep"), control: v.upkeepSwitch(), value: func() string {
			b := v.bot()
			return choose(b.TidyUpOn, b.TidyAt, "")
		}})
	}
	v.divided(look, upkeep)
}

func WorkSaveKey(b Bot, topic string) string {
	return "bot-work:" + b.MachineID + "/" + b.ID + "/" + topic
}

func (v *view) workRow(title, topic, on, off string, choice func(Bot) (raw, effective string)) {
	p := v.p
	busy := v.read(func() bool { return v.s.Busy[WorkSaveKey(v.bot(), topic)] })
	save := func(value string) {
		if !busy() {
			v.cb.OnBotWork(v.bot(), topic, value)
		}
	}
	row := ui.Row().Style(fill, style.MinHeight(44), style.Align(style.Center), style.Padding(6, 10, 6, 12), style.Gap(8))
	uikit.SettingsTarget(row, p, v.read(func() bool { return v.prefs().workTarget == topic }))
	row.Children(func() {
		ui.Icon(choose(topic == "codeWork", icons.Users, icons.MessageSquare)).Style(square(15), style.TextColor(p.TextSecondary))
		ui.Column().Style(grow, style.Gap(2)).Children(func() {
			ui.Text(title).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary))
			ui.Show(func() bool { raw, _ := choice(v.bot()); return raw != "" }, func() {
				ui.Text(func() string { return "Only for " + v.bot().Name }).Style(oneLine, v.small(p.TextMuted))
				ui.ButtonBase().Key("reset-"+topic).Label(title+": Reset to default").Disabled(busy).
					Style(style.Direction(style.Horizontal), style.Justify(style.Start), style.Cursor(style.CursorPointer), v.hoverFill()).
					OnClick(func() { save("default") }).Children(func() {
					ui.Text("Reset to default").Style(v.small(p.Accent))
				})
			})
		})
		ui.Show(func() bool { raw, _ := choice(v.bot()); return raw == "" }, func() {
			uikit.Tag("Default", p, uikit.TagProps{Tone: uikit.ToneNeutral, Outlined: true})
		})
		v.toggle(func() bool { _, effective := choice(v.bot()); return effective == on },
			func(enabled bool) { save(choose(enabled, on, off)) },
			uikit.SwitchProps{Label: title, Size: theme.SizeSM, Disabled: busy}).Key("toggle-" + topic)
	})
}

func (v *view) lookSwitch() func() {
	return func() {
		v.toggle(func() bool { return v.bot().LookAroundOn }, func(on bool) { v.cb.OnLookAround(v.bot(), on) }, uikit.SwitchProps{
			Label: "Toggle Look around", Size: theme.SizeSM,
			// An agent that cannot look cannot be switched on; one saved as on can be switched off.
			Disabled: func() bool { b := v.bot(); return b.LookUnavailable && !b.LookAroundOn },
		}).Key("toggle-Look around")
	}
}

func (v *view) upkeepSwitch() func() {
	return v.prefSwitch("Memory upkeep", func(b Bot) bool { return b.TidyUpOn }, func(on bool) {
		b := v.bot()
		v.cb.OnTidyUp(b, on, b.TidyEvery, b.TidyAt)
	})
}
