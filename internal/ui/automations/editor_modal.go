package automations

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// editorSize is the room the window gives the editor.
type editorSize struct {
	twoPane               bool
	width, height, prompt float32
}

func editorSizeFor(win ui.Size) editorSize {
	w, h := win.Width, win.Height
	if w <= 0 {
		w = 1200
	}
	if h <= 0 {
		h = 800
	}
	size := editorSize{twoPane: w >= 760, width: 900, height: min(640, h*0.92), prompt: 156}
	if size.height < 480 {
		size.height = min(480, h-24)
	}
	if size.twoPane {
		size.prompt = max(190, size.height-220)
	} else {
		size.width = min(560, w-32)
	}
	return size
}

func (v *view) editorModal() {
	d, p := &v.s.Editor, v.p
	window := ui.Current().Size()
	size := ui.NewMemo(func() editorSize { return editorSizeFor(window.Get()) })
	v.loadRepoHooks()

	ui.DialogBase(d.Open, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Padding(20, 16), style.Background(p.BgMask))
		title := func() string {
			if d.IsEdit.Get() {
				return "Edit automation"
			}
			return "Create automation"
		}
		panel.Label(title).Style(style.Direction(style.Vertical),
			style.Width(func() float32 { return size.Get().width }), style.MaxWidth(style.Percent(96)), style.MaxHeight(style.Percent(92)),
			style.Height(func() style.Length {
				if s := size.Get(); s.twoPane {
					return style.Length(s.height)
				}
				return style.Auto
			}),
			style.Radius(theme.RadiusLG), style.Overflow(style.Clip), style.Background(p.BgElevated), style.TextColor(p.TextPrimary),
			theme.DialogTransition, p.Elevate(theme.ElevationDialog))

		// 1. Slim Studio Header
		ui.Row().Style(style.Width(style.Fill), style.Height(46), style.PaddingX(18), style.Gap(10), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Text(title).Style(v.figure, style.TextColor(p.TextPrimary))
			ui.Box().Style(style.Grow(1), style.MinWidth(0))
			ui.Show(func() bool { return !d.IsEdit.Get() }, func() {
				button := uikit.Button("Use template", p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					Size:         theme.SizeSM,
					Icon:         icons.Sparkles,
					TrailingIcon: icons.ChevronDown,
					Active:       d.TemplateMenuOpen.Get,
				}).Key("ed-tpl-btn").OnClick(func() { d.TemplateMenuOpen.Set(!d.TemplateMenuOpen.Peek()) })
				ui.PopoverBase(button, d.TemplateMenuOpen, func(panel ui.Element) {
					uikit.StyleMenuPopup(panel, 320, p)
					v.templatePicker()
				})
			})
			uikit.Hotkey("esc", true, p)
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 26, GlyphSize: 14, Title: "Close"}).
				Key("ed-close").OnClick(func() { d.Open.Set(false) })
		})
		theme.HDivider(p.BorderSubtle)

		// 2. Studio Body: Prompt-First Main Canvas (Left) + Recessed Settings Sidebar (Right)
		promptHeight := func() float32 { return size.Get().prompt + 20 }
		ui.Show(func() bool { return size.Get().twoPane }, func() {
			ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Grow(1), style.Height(style.Fill), style.MinWidth(0), style.Padding(18, 22), style.Gap(12)).Children(func() {
					v.promptCanvas(promptHeight, true)
				})
				theme.VDivider(p.BorderSubtle)
				ui.Column().Style(style.Width(320), style.Height(style.Fill), style.NoShrink(true), style.Background(p.FillQuaternary)).Children(func() {
					ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
						ui.Column().Style(style.Width(style.Fill), style.Padding(14, 15, 18, 15), style.Gap(12)).Children(v.settingsSidebar)
					})
				})
			})
		}, func() {
			ui.ScrollView().Style(style.Shrink(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(16, 18), style.Gap(16)).Children(func() {
					v.promptCanvas(promptHeight, false)
					theme.HDivider(p.BorderSubtle)
					v.settingsSidebar()
				})
			})
		})

		// 3. Slim Footer with Live Schedule Summary + Cancel / Primary Submit
		theme.HDivider(p.BorderSubtle)
		ui.Row().Style(style.Width(style.Fill), style.Height(52), style.PaddingX(18), style.Gap(12), style.Align(style.Center), style.NoShrink(true), style.Background(p.BgElevated)).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(7), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.CalendarClock).Style(style.Width(13), style.Height(13), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Text(func() string { return previewDraftSummary(d) }).Style(v.note, style.FontSize(theme.FontSM), tnum, style.Grow(1), style.MinWidth(0), ellipsis)
			})
			uikit.Button("Cancel", p, uikit.ButtonProps{Variant: uikit.BtnDefault}).
				Key("ed-cancel").OnClick(func() { d.Open.Set(false) })
			uikit.Button(func() string {
				if d.IsEdit.Get() {
					return "Save changes"
				}
				return "Create automation"
			}, p, uikit.ButtonProps{
				Variant: uikit.BtnPrimary,
				Disabled: func() bool {
					return d.Submitting.Get() || (d.WorkspaceIndex.Get() == 1 && d.SetupIndex.Get() == 1 && d.HooksLoading.Get())
				},
			}).Key("ed-submit").OnClick(v.submitEditor)
		})
	})
}

func (v *view) submitEditor() {
	d := &v.s.Editor
	sub, problem := BuildEditorSubmission(d, findMachineInfo(v.machines.Get(), d.MachineID.Get()))
	d.ValidationErr.Set(problem)
	if problem != "" {
		return
	}
	d.Open.Set(false)
	if v.cb.OnSubmitEditor != nil {
		v.cb.OnSubmitEditor(sub)
	}
}

// loadRepoHooks asks for the setup commands of the project and branch the
// open editor is set to run them for, one request at a time.
func (v *view) loadRepoHooks() {
	d := &v.s.Editor
	if v.cb.OnLoadRepoHooks == nil {
		return
	}
	ui.Watch(func() string {
		if !d.Open.Get() || d.WorkspaceIndex.Get() != 1 || d.SetupIndex.Get() != 1 || d.RepoID.Get() == "" || d.HooksLoading.Get() {
			return ""
		}
		if target := d.hookTarget(); d.HooksLoadedFor.Get() != target {
			return target
		}
		return ""
	}, func(target, _ string) {
		if target == "" {
			return
		}
		d.HooksLoadedFor.Set(target)
		d.HooksLoading.Set(true)
		d.HooksInfo.Set(nil)
		d.HooksErr.Set("")
		v.cb.OnLoadRepoHooks(d.MachineID.Peek(), d.RepoID.Peek(), strings.TrimSpace(d.BaseBranch.Peek()))
	})
}

func (v *view) templatePicker() {
	d, p := &v.s.Editor, v.p
	ui.Text("STARTER TEMPLATES").Style(style.FontSize(theme.FontXS-0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextMuted), style.Padding(6, 8, 4, 8), style.SingleLine(true))
	tint := style.Background(p.FillTertiary)
	for i, tpl := range StarterTemplates() {
		if i > 0 {
			ui.Box().Style(style.Width(style.Fill), style.PaddingX(6)).Children(func() { theme.HDivider(p.Split) })
		}
		ui.ButtonBase().Key("ed-pop-tpl-"+tpl.ID).Label(tpl.Name).OnClick(func() { ApplyTemplate(d, tpl) }).
			Style(style.Width(style.Fill), style.Padding(8, 9), style.Radius(theme.RadiusXS), style.Align(style.Start), style.Cursor(style.CursorPointer),
				style.Hover(tint), style.Focused(tint), theme.MenuItemTransition).
			Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(3), style.Align(style.Start)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Text(tpl.Name).Style(style.FontSize(theme.FontSM+0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.SingleLine(true))
						ui.Text(tpl.ScheduleBadge).Style(v.note, tnum, style.NoShrink(true))
					})
					ui.Text(tpl.Description).Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextSecondary))
				})
			})
	}
}

func (v *view) promptCanvas(height func() float32, grow bool) {
	d, p := &v.s.Editor, v.p
	ui.Show(func() bool { return d.ValidationErr.Get() != "" }, func() {
		uikit.Alert(d.ValidationErr.Get, p, uikit.AlertProps{Tone: uikit.ToneDanger})
	})

	// Borderless large editorial title input with subtle focus underline
	ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.NoShrink(true)).Children(func() {
		name := ui.TextInputBase(d.Name).Placeholder("Weekday repo audit")
		name.Key("ed-name").Label("Automation name").FocusRing(false).
			Style(style.Width(style.Fill), style.Height(theme.ControlForm), style.FontSize(20), style.FontWeight(style.Weight(theme.WeightSemibold)),
				style.TextColor(p.TextPrimary), style.PlaceholderColor(p.TextPlaceholder))
		hovered := ui.NewSignal(false)
		name.OnHover(hovered.Set)
		ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Split),
			style.When(hovered, style.Background(p.BorderSubtle)), style.When(name.Focused, style.Background(p.BorderFocus)))
	})

	// Prompt section kicker
	ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Text("PROMPT").Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextMuted), style.SingleLine(true))
		ui.Text(func() string {
			if d.SurfaceIndex.Get() == 1 && SupportsStructuredChat(d.AgentID.Get()) {
				return "Runs in Chat"
			}
			return "Runs in Terminal (PTY)"
		}).Style(v.note)
	})

	ui.DynamicOn(d.PromptBuf.Get, func(buf *ui.TextBuffer) {
		if buf == nil {
			return
		}
		prompt := uikit.TextAreaBuffer(buf, p, uikit.TextAreaProps{
			Placeholder: "Run the weekly dependency audit, inspect failing checks, and summarize risky changes.",
			Label:       "Automation prompt",
		})
		prompt.Key("ed-prompt").Style(style.Height(height))
		if grow {
			prompt.Style(style.Grow(1), style.MinHeight(0))
		}
	})
	ui.Text("Supports installed skills, workspace file paths, and agent slash commands.").
		Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextMuted), style.NoShrink(true))
}

func previewDraftSummary(d *EditorDraft) string {
	rrule, _, problem := compileDraftSchedule(d)
	sched := "Invalid schedule"
	if problem == "" {
		if rule, ok := rrule.(string); ok {
			sched = FormatScheduleHuman(rule, strings.TrimSpace(d.Timezone.Get()))
		}
	}
	mode := "Existing workspace"
	if d.WorkspaceIndex.Get() == 1 {
		mode = "New worktree per run"
	}
	return fmt.Sprintf("%s  ·  %s  ·  %s", sched, AgentDisplayName(d.AgentID.Get()), mode)
}
