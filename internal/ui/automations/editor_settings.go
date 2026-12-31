package automations

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (v *view) settingsSection(kicker string, body func()) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		ui.Text(kicker).Style(style.FontSize(theme.FontXS-0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(v.p.TextMuted), style.SingleLine(true))
		body()
	})
}

func (v *view) field(label string, control func()) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
		ui.Text(label).Style(v.column, style.TextColor(v.p.TextSecondary))
		control()
	})
}

// fieldRow lays fields side by side; share and fixed are their columns.
func fieldRow(fields func()) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(fields)
}

func share(field func()) {
	ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(field)
}

func fixed(width float32, field func()) {
	ui.Column().Style(style.Width(width), style.NoShrink(true)).Children(field)
}

func (v *view) input(key string, value *ui.Signal[string], size theme.Size, label, placeholder string) {
	uikit.Input(value, v.p, uikit.InputProps{Size: size, Placeholder: placeholder, Label: label, Disabled: v.s.Editor.Submitting.Get}).Key(key)
}

// choices are options that stay the same.
func choices[T comparable](options ...uikit.Option[T]) func() []uikit.Option[T] {
	return ui.NewSignalFunc(options, nil).Get
}

// valueSelect offers values, and shows the one it holds even when it is none of them.
func (v *view) valueSelect(key string, value *ui.Signal[string], values []string, label func(string) string) {
	options := make([]uikit.Option[string], len(values))
	for i, val := range values {
		options[i] = uikit.Option[string]{Value: val, Label: label(val)}
	}
	uikit.Select(value, choices(options...), v.p, uikit.SelectProps[string]{
		Size: theme.SizeSM, Block: true, Tabular: true, Disabled: v.s.Editor.Submitting.Get,
		Text: func() string { return label(value.Get()) },
	}).Key(key)
}

func (v *view) settingsSidebar() {
	d, p := &v.s.Editor, v.p
	ui.Show(func() bool {
		if d.IsEdit.Get() || d.item != nil {
			return false
		}
		if d.isBot() {
			return true
		}
		for _, machine := range v.machines.Get() {
			if len(machine.Bots) != 0 {
				return true
			}
		}
		return false
	}, func() {
		uikit.Segmented(d.DestinationIndex, []string{"Workspace", "Bot"}, p, uikit.SegmentedProps{
			Size: theme.SizeSM, Block: true, LabelPrefix: "Run as ",
			OnChange: func(index int) {
				d.ValidationErr.Set("")
				d.TemplateMenuOpen.Set(false)
				if index == 0 {
					d.botPreset = d.Preset.Peek()
					if d.botPreset == "once" || d.botPreset == "events" {
						d.Preset.Set("daily")
					}
				} else if d.botPreset == "once" || d.botPreset == "events" {
					d.Preset.Set(d.botPreset)
				}
			},
		}).Key("ed-destination")
	})
	v.hostSettings()
	ui.Show(d.isBot, func() {
		v.settingsSection("DESTINATION", v.botSettings)
	}, func() {
		if d.setupReview != nil {
			v.settingsSection("REVIEW WORKTREE SETUP", v.workspaceSettings)
			theme.HDivider(p.Split)
			v.settingsSection("AGENT", v.agentSettings)
		} else {
			v.settingsSection("AGENT", v.agentSettings)
			theme.HDivider(p.Split)
			v.settingsSection("WORKSPACE", v.workspaceSettings)
		}
	})
	theme.HDivider(p.Split)
	if d.fixedTrigger() {
		v.settingsSection("TRIGGER", func() {
			ui.Text(d.savedTriggerLabel()).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary), style.Width(style.Fill))
			if len(d.original.On) > 0 {
				v.botEventActions()
			}
		})
	} else {
		v.settingsSection("SCHEDULE", v.scheduleSettings)
		ui.Show(d.isBot, func() {
			theme.HDivider(p.Split)
			v.settingsSection("EVENTS", v.eventSettings)
		})
	}
	theme.HDivider(p.Split)
	v.advancedSettings()
}

func (v *view) agentSettings() {
	d, p := &v.s.Editor, v.p
	agents := make([]uikit.Option[string], len(agentSlugs))
	for i, slug := range agentSlugs {
		agents[i] = uikit.Option[string]{Value: slug, Label: AgentDisplayName(slug), Leading: func() { icons.RenderAgent(slug, 16, p.TextPrimary) }}
	}
	name := func() string { return AgentDisplayName(d.AgentID.Get()) }
	uikit.Select(d.AgentID, choices(agents...), p, uikit.SelectProps[string]{
		Size: theme.SizeSM, Block: true, Text: name, Disabled: d.Submitting.Get,
		OnChange: func(agent string) {
			if !SupportsStructuredChat(agent) {
				d.SurfaceIndex.Set(0)
			}
		},
	}).Label(func() string { return "Agent: " + name() }).Key("ed-agent")

	surface := func() {
		v.field("Surface", func() {
			uikit.Segmented(d.SurfaceIndex, []string{"Terminal", "Chat"}, p, uikit.SegmentedProps{Size: theme.SizeSM, Block: true}).Key("ed-surface")
		})
	}
	permissions := func() {
		v.field("Permissions", func() {
			uikit.Select(d.PermissionMode, choices(
				uikit.Option[string]{Value: "default", Label: "Default (prompt)"},
				uikit.Option[string]{Value: "auto", Label: "Auto"},
				uikit.Option[string]{Value: "bypassPermissions", Label: "Full access"},
			), p, uikit.SelectProps[string]{Size: theme.SizeSM, Block: true, Disabled: d.Submitting.Get, Text: func() string { return permissionModeLabel(d.PermissionMode.Get()) }}).
				Key("ed-permissions")
		})
	}
	hasSurface := func() bool { return SupportsStructuredChat(d.AgentID.Get()) }
	hasPermissions := func() bool { return d.MachineID.Get() == "" }
	ui.Show(func() bool { return hasSurface() || hasPermissions() }, func() {
		fieldRow(func() {
			ui.Show(hasSurface, func() { share(surface) })
			ui.Show(hasPermissions, func() { share(permissions) })
		})
	})
}

func (v *view) hostSettings() {
	d, p := &v.s.Editor, v.p
	ui.Show(func() bool { return len(v.machines.Get()) > 1 || d.MachineID.Get() != "" }, func() {
		v.field("Host", func() {
			uikit.Select(d.MachineID, func() []uikit.Option[string] {
				options := []uikit.Option[string]{{Label: "This computer"}}
				for _, m := range v.machines.Get() {
					if m.ID != "" {
						options = append(options, uikit.Option[string]{Value: m.ID, Label: m.Name})
					}
				}
				return options
			}, p, uikit.SelectProps[string]{
				Size: theme.SizeSM, Block: true, Disabled: func() bool { return d.item != nil || d.IsEdit.Get() || d.Submitting.Get() },
				Text:     func() string { return lookupMachineName(v.machines.Get(), d.MachineID.Get()) },
				OnChange: func(id string) { selectDraftMachine(d, id, v.machines.Get()) },
			}).Key("ed-machine")
		})
	})
}

func (v *view) workspaceSettings() {
	d, p := &v.s.Editor, v.p
	machine := rx.DeriveDeep(func() MachineInfo { return findMachineInfo(v.machines.Get(), d.MachineID.Get()) })
	uikit.Segmented(d.WorkspaceIndex, []string{"Existing space", "New worktree"}, p, uikit.SegmentedProps{Size: theme.SizeSM, Block: true}).Key("ed-wsmode")

	ui.Show(func() bool { return d.WorkspaceIndex.Get() == 0 }, func() {
		v.field("Target workspace", func() {
			uikit.Select(d.WorkspaceID, func() []uikit.Option[string] {
				spaces := machine.Get().Spaces
				options := make([]uikit.Option[string], len(spaces))
				for i, sp := range spaces {
					options[i] = uikit.Option[string]{Value: sp.ID, Label: spaceLabel(sp)}
				}
				return options
			}, p, uikit.SelectProps[string]{
				Size: theme.SizeSM, Block: true, Disabled: d.Submitting.Get,
				Text: func() string { return selectSpaceLabel(machine.Get().Spaces, d.WorkspaceID.Get()) },
			}).Key("ed-space")
		})
		v.field("Session", func() {
			uikit.Select(d.ReuseSession, choices(
				uikit.Option[bool]{Label: "Fresh each run"},
				uikit.Option[bool]{Value: true, Label: "Reuse live session"},
			), p, uikit.SelectProps[bool]{Size: theme.SizeSM, Block: true, Disabled: d.Submitting.Get}).Key("ed-reuse")
		})
	}, func() {
		v.field("Project", func() {
			uikit.Select(d.RepoID, func() (options []uikit.Option[string]) {
				for _, pr := range machine.Get().Projects {
					if pr.Kind != "folder" {
						options = append(options, uikit.Option[string]{Value: pr.ID, Label: pr.Name})
					}
				}
				return options
			}, p, uikit.SelectProps[string]{
				Size: theme.SizeSM, Block: true, Disabled: d.Submitting.Get,
				Text: func() string { return selectProjectLabel(machine.Get().Projects, d.RepoID.Get()) },
			}).Key("ed-repo")
		})
		fieldRow(func() {
			share(func() {
				v.field("Base branch", func() { v.input("ed-basebranch", d.BaseBranch, theme.SizeSM, "Base branch", "HEAD") })
			})
			share(func() {
				v.field("Setup (orca.yaml)", func() {
					uikit.Segmented(d.SetupIndex, []string{"Skip", "Run"}, p, uikit.SegmentedProps{Size: theme.SizeSM, Block: true}).Key("ed-setup")
				})
			})
		})
		ui.Show(func() bool { return d.SetupIndex.Get() == 1 && d.RepoID.Get() != "" }, v.setupReview)
	})
}

type setupStage int

const (
	setupChecking setupStage = iota
	setupFailed
	setupEmpty
	setupApproved
	setupUnapproved
)

// setupReview shows what running the project's setup commands needs: they
// are approved for the exact commands, project and branch shown.
func (v *view) setupReview() {
	d, p := &v.s.Editor, v.p
	type review struct {
		stage    setupStage
		text     string // the problem, or the commands to approve
		approval setupApproval
	}
	ui.DynamicOn(func() review {
		target := d.hookTarget()
		if d.HooksLoadedFor.Get() != target || d.HooksLoading.Get() {
			return review{}
		}
		if problem := d.setupInspectionError(); problem != "" {
			return review{stage: setupFailed, text: problem}
		}
		info := d.HooksInfo.Get()
		if info.SetupTrustHash == "" {
			return review{stage: setupEmpty}
		}
		approval := setupApproval{target: target, hash: info.SetupTrustHash}
		if d.setupApproval.Get() == approval {
			return review{stage: setupApproved}
		}
		return review{setupUnapproved, info.TrustContent, approval}
	}, func(r review) {
		note := func(text string, ink style.Color) {
			ui.Text(text).Style(style.FontSize(theme.FontXS), style.TextColor(ink))
		}
		switch r.stage {
		case setupChecking:
			note("Checking setup commands…", p.TextMuted)
		case setupFailed:
			note(r.text, p.Danger)
			uikit.Button("Retry setup check", p, uikit.ButtonProps{Size: theme.SizeSM}).
				Key("ed-setup-retry").OnClick(func() { d.HooksLoadedFor.Set("") })
		case setupEmpty:
			if d.setupReview != nil {
				note("No setup commands on this base. Saving removes the previous approval.", p.TextSecondary)
			} else {
				note("No setup commands in orca.yaml.", p.TextMuted)
			}
		case setupApproved:
			if d.setupReview != nil {
				note("Save changes to approve setup for later runs.", p.Success)
			} else {
				note("Current setup commands approved.", p.Success)
			}
		case setupUnapproved:
			if d.setupReview != nil {
				if d.skippedSetupHash != "" && !strings.EqualFold(d.skippedSetupHash, r.approval.hash) {
					note("Setup differs from the skipped run. Review the current commands below.", p.Warning)
				} else {
					note("Setup was skipped. Review the current commands for later runs.", p.Warning)
				}
				note("Nothing runs now. Save changes to keep your approval.", p.TextSecondary)
			} else {
				note("Review the commands before allowing this automation to run them.", p.TextSecondary)
			}
			ui.Column().Style(style.Width(style.Fill), style.Padding(8), style.Radius(theme.RadiusSM), style.Background(p.FillTertiary)).Children(func() {
				ui.Text(r.text).Style(style.Width(style.Fill), style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary))
			})
			uikit.Button("Approve setup commands", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: d.Submitting.Get}).
				Key("ed-setup-approve").OnClick(func() {
				if d.HooksLoading.Peek() || d.HooksLoadedFor.Peek() != r.approval.target || d.hookTarget() != r.approval.target {
					return
				}
				if info := d.HooksInfo.Peek(); info != nil && info.SetupTrustHash == r.approval.hash && info.TrustContent == r.text {
					d.setupApproval.Set(r.approval)
					if d.ValidationErr.Peek() == setupApprovalRequired {
						d.ValidationErr.Set("")
					}
				}
			})
		}
	})
}

var schedulePresets = []string{"hourly", "daily", "weekdays", "weekly", "custom"}

func (v *view) scheduleSettings() {
	d, p := &v.s.Editor, v.p
	// The presets that take the same fields share them, so a choice keeps
	// the keyboard and the field's own state.
	form := func() string {
		switch preset := d.Preset.Get(); preset {
		case "hourly", "weekly", "custom", "once", "events":
			return preset
		}
		return "daily"
	}
	at := func(key string) { v.input(key, d.TimeHHMM, theme.SizeSM, "Time HH:MM", "09:00") }
	ui.Watch(d.Preset.Get, func(preset, previous string) {
		switch preset {
		case "custom":
			if strings.TrimSpace(d.CustomSchedule.Peek()) == "" {
				d.CustomSchedule.Set(ui.Untrack(func() string { return d.cronSeed(previous) }))
			}
		case "once":
			if d.OnceDate.Peek() == "" {
				if loc, err := time.LoadLocation(d.Timezone.Peek()); err == nil {
					d.OnceDate.Set(time.Now().In(loc).AddDate(0, 0, 1).Format(time.DateOnly))
				}
			}
		}
	})

	preview := watchSchedule(func() draftSchedule {
		if d.Preset.Get() == "events" {
			return draftSchedule{}
		}
		return d.schedule()
	})
	fieldRow(func() {
		share(func() {
			v.field("Repeats", func() {
				options := make([]uikit.Option[string], 0, len(schedulePresets)+2)
				for _, preset := range append([]string{"once", "events"}, schedulePresets...) {
					options = append(options, uikit.Option[string]{Value: preset, Label: schedulePresetLabel(preset)})
				}
				uikit.Select(d.Preset, func() []uikit.Option[string] {
					if !d.isBot() {
						return options[2:]
					}
					if d.IsEdit.Get() {
						return options[1:]
					}
					return options
				}, p, uikit.SelectProps[string]{
					Size: theme.SizeSM, Block: true, Disabled: d.Submitting.Get, Text: func() string { return schedulePresetLabel(d.Preset.Get()) },
				}).Key("ed-preset")
			})
		})
		ui.DynamicOn(form, func(form string) {
			switch form {
			case "hourly":
				share(func() {
					v.field("Interval", func() {
						v.valueSelect("ed-interval", d.IntervalHours, []string{"1", "2", "3", "4", "6", "8", "12", "24"}, hourlyIntervalLabel)
					})
				})
			case "daily":
				fixed(88, func() { v.field("Time (24h)", func() { at("ed-time") }) })
			}
		})
	})
	ui.DynamicOn(form, func(form string) {
		switch form {
		case "once":
			fieldRow(func() {
				share(func() {
					v.field("Date", func() { v.input("ed-once-date", d.OnceDate, theme.SizeSM, "Date YYYY-MM-DD", "YYYY-MM-DD") })
				})
				fixed(88, func() { v.field("Time (24h)", func() { at("ed-once-time") }) })
			})
			ui.Show(d.hasEvents, func() {
				v.editorHint("Runs once, on the first matching event or at this time, whichever comes first.")
			}, func() {
				v.editorHint("Runs once, then the host removes this automation.")
			})
		case "hourly":
			v.field("Minute", func() { v.input("ed-minute", d.HourlyMinute, theme.SizeSM, "Minute of the hour", "00") })
		case "weekly":
			fieldRow(func() {
				share(func() {
					v.field("Day", func() {
						v.valueSelect("ed-weekday", d.Weekday, []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}, WeekdayLabel)
					})
				})
				fixed(88, func() { v.field("Time", func() { at("ed-time-wk") }) })
			})
		case "custom":
			v.customScheduleFields(preview)
		}
	})

	ui.Show(func() bool { return d.Preset.Get() != "events" }, func() {
		fieldRow(func() {
			share(func() {
				v.field("Timezone", func() { v.input("ed-tz", d.Timezone, theme.SizeSM, "IANA Timezone", "UTC") })
			})
			ui.Show(func() bool { return d.Preset.Get() != "once" }, func() {
				fixed(112, func() {
					v.field("Missed-run grace", func() {
						v.valueSelect("ed-grace", d.MissedRunGraceMinutes, []string{"15", "30", "60", "180", "720", "1440", "2880"}, MissedRunGraceOptionLabel)
					})
				})
			})
		})
		v.schedulePreview(preview)
		ui.Show(func() bool { return d.hasEvents() && d.Preset.Get() != "once" }, func() {
			v.editorHint("Matching events also start runs. Choose “Only on events” to turn off the schedule.")
		})
	})
}

func (v *view) advancedSettings() {
	d, p := &v.s.Editor, v.p
	filled := func(value *ui.Signal[string]) bool { return strings.TrimSpace(value.Get()) != "" }
	tint := style.Background(p.FillTertiary)
	ui.ButtonBase().Key("ed-adv-toggle").Label("Advanced options").OnClick(func() { d.AdvancedOpen.Set(!d.AdvancedOpen.Peek()) }).
		Style(style.Width(style.Fill), style.Height(28), style.PaddingX(4), style.Radius(theme.RadiusXS), style.Align(style.Center), style.Cursor(style.CursorPointer),
			style.Hover(tint), style.Focused(tint)).
		Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(func() *ui.SVG {
					if d.AdvancedOpen.Get() {
						return icons.ChevronDown
					}
					return icons.ChevronRight
				}).Style(style.Width(13), style.Height(13), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Text("Advanced").Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextSecondary), style.SingleLine(true), style.Grow(1))
				ui.Show(func() bool {
					return !d.AdvancedOpen.Get() && (filled(d.PrecheckCommand) || (!d.isBot() && (filled(d.Model) || filled(d.ExtraAgentArgs))))
				}, func() {
					ui.Box().Style(style.Width(6), style.Height(6), style.Radius(theme.RadiusPill), style.Background(p.Accent), style.NoShrink(true))
				})
			})
		})

	ui.Show(d.AdvancedOpen, func() {
		// These fields are of the regular size, unlike those above.
		text := func(key, title, label, placeholder string, value *ui.Signal[string]) func() {
			return func() {
				v.field(title, func() { v.input(key, value, theme.SizeMD, label, placeholder) })
			}
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(10), style.PaddingTop(2)).Children(func() {
			text("ed-precheck", "Precheck command", "Precheck command", "Optional shell command", d.PrecheckCommand)()
			ui.Show(func() bool { return filled(d.PrecheckCommand) }, func() {
				ui.Text(func() string {
					if d.isBot() {
						return "Runs in the bot’s home folder outside agent permissions. Exit 0 to start the bot."
					}
					return "Runs outside agent permissions. Exit 0 to start the agent."
				}).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextSecondary))
				v.field("Precheck timeout", func() {
					v.valueSelect("ed-precheck-timeout", d.PrecheckTimeoutSeconds, []string{"30", "60", "120", "300", "600"}, PrecheckTimeoutOptionLabel)
				})
			})
			ui.Show(func() bool { return !d.isBot() }, func() {
				text("ed-model", "Model override", "Model", "Default agent model", d.Model)()
				text("ed-extra", "Extra CLI arguments", "Extra agent args", "--effort high", d.ExtraAgentArgs)()
			})
			fieldRow(func() {
				share(text("ed-timeout", "Timeout (min)", "Run timeout minutes", "60", d.TimeoutMinutes))
				ui.Show(func() bool { return !d.isBot() && d.WorkspaceIndex.Get() == 1 }, func() {
					share(text("ed-keep", "Keep worktrees", "Keep clean worktrees", "5", d.KeepWorkspaces))
				})
			})
		})
	})
}

func hourlyIntervalLabel(ivStr string) string {
	iv, err := strconv.Atoi(strings.TrimSpace(ivStr))
	if err != nil || iv <= 1 {
		return "Every hour"
	}
	return fmt.Sprintf("Every %d hours", iv)
}

func findMachineInfo(machines []MachineInfo, id string) MachineInfo {
	for _, m := range machines {
		if m.ID == id {
			return m
		}
	}
	return MachineInfo{ID: id, Name: lookupMachineName(machines, id)}
}

func spaceLabel(sp state.Worktree) string {
	if sp.RepoName != "" && sp.RepoName != sp.Name {
		return sp.RepoName + " / " + sp.Name
	}
	return sp.Name
}

func selectSpaceLabel(spaces []state.Worktree, id string) string {
	for _, sp := range spaces {
		if sp.ID == id {
			return spaceLabel(sp)
		}
	}
	return firstNonEmptyStr(id, "Select workspace…")
}

func selectProjectLabel(projects []state.Project, id string) string {
	for _, pr := range projects {
		if pr.ID == id {
			return pr.Name
		}
	}
	return firstNonEmptyStr(id, "Select project…")
}

func schedulePresetLabel(preset string) string {
	switch preset {
	case "events":
		return "Only on events"
	case "once":
		return "Once"
	case "weekdays":
		return "Weekdays (Mon–Fri)"
	case "hourly":
		return "Hourly"
	case "weekly":
		return "Weekly"
	case "custom":
		return "Custom cron / RRULE"
	default:
		return "Daily"
	}
}

func permissionModeLabel(pm string) string {
	switch pm {
	case "auto":
		return "Auto"
	case "bypassPermissions", "full-access":
		return "Full access"
	default:
		return "Default"
	}
}
