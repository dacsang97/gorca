package automations

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Compare the inputs themselves, not a submission: even incomplete or invalid
// edits need protection. Expanding sections, loading hooks and polling don't.
type editorInputs struct {
	name, machine, agent, permission, model, args                   string
	prompt                                                          ui.TextSnapshot
	destination, surface, workspaceMode, setup                      int
	workspace, repo, branch                                         string
	approval                                                        setupApproval
	reuse, react                                                    bool
	bot, botAgent, botModel, effort, runsIn, resultsTo              string
	eventCount                                                      int
	preset, clock, day, date, interval, minute, custom, zone, grace string
	precheck, precheckTimeout, timeout, keep                        string
}

func (d *EditorDraft) inputs() editorInputs {
	x := editorInputs{
		name: d.Name.Peek(), prompt: d.PromptBuf.Peek().Snapshot(), machine: d.MachineID.Peek(),
		destination: d.DestinationIndex.Peek(), agent: d.AgentID.Peek(), surface: d.SurfaceIndex.Peek(),
		permission: d.PermissionMode.Peek(), model: d.Model.Peek(), args: d.ExtraAgentArgs.Peek(),
		workspaceMode: d.WorkspaceIndex.Peek(), workspace: d.WorkspaceID.Peek(), repo: d.RepoID.Peek(),
		branch: d.BaseBranch.Peek(), setup: d.SetupIndex.Peek(), approval: d.setupApproval.Peek(), reuse: d.ReuseSession.Peek(),
		bot: d.BotID.Peek(), botAgent: d.BotAgent.Peek(), botModel: d.BotModel.Peek(), effort: d.BotEffort.Peek(),
		runsIn: d.RunsIn.Peek(), resultsTo: d.ResultsTo.Peek(), react: d.LetBotReact.Peek(), eventCount: len(d.events.Peek()),
		preset: d.Preset.Peek(), zone: d.Timezone.Peek(), grace: d.MissedRunGraceMinutes.Peek(),
		precheck: d.PrecheckCommand.Peek(), precheckTimeout: d.PrecheckTimeoutSeconds.Peek(),
		timeout: d.TimeoutMinutes.Peek(), keep: d.KeepWorkspaces.Peek(),
	}
	// Visiting Custom or Once seeds fields that survive leaving the preset.
	// Switching back to the original schedule must still undo the change.
	switch x.preset {
	case "custom":
		x.custom = d.CustomSchedule.Peek()
	case "hourly":
		x.interval, x.minute = d.IntervalHours.Peek(), d.HourlyMinute.Peek()
	case "once":
		x.date, x.clock = d.OnceDate.Peek(), d.TimeHHMM.Peek()
	case "weekly":
		x.day, x.clock = d.Weekday.Peek(), d.TimeHHMM.Peek()
	case "daily", "weekdays":
		x.clock = d.TimeHHMM.Peek()
	}
	return x
}

func (d *EditorDraft) markClean() { d.baseline = d.inputs() }

func (d *EditorDraft) dirty() bool {
	now := d.inputs()
	// Unchanged buffers share a snapshot. Compare text only for possible
	// same-length edits or undo, not on every keystroke or catalog refresh.
	a, b := d.baseline.prompt, now.prompt
	now.prompt = a
	if now != d.baseline || a.ByteLen() != b.ByteLen() || (a != b && a.String() != b.String()) {
		return true
	}
	// Each event owns its saved inputs, including nested webhook conditions.
	for _, event := range d.events.Peek() {
		if _, edited := event.payload(); edited {
			return true
		}
	}
	return false
}

func (d *EditorDraft) requestClose() {
	if d.Submitting.Peek() || d.decisionOpen.Peek() {
		return
	}
	if !d.dirty() {
		d.Open.Set(false)
		return
	}
	d.replacement = nil
	d.decisionOpen.Set(true)
}

func (d *EditorDraft) requestTemplate(tpl AutomationTemplate) {
	d.TemplateMenuOpen.Set(false)
	if d.Submitting.Peek() || d.decisionOpen.Peek() {
		return
	}
	// A starter opened from the gallery is clean, but already has content.
	if d.dirty() || strings.TrimSpace(d.Name.Peek()) != "" || strings.TrimSpace(d.PromptBuf.Peek().String()) != "" {
		d.replacement = &tpl
		d.decisionOpen.Set(true)
		return
	}
	ApplyTemplate(d, tpl)
}

func (v *view) editorDecision() {
	d, p := &v.s.Editor, v.p
	ui.DialogBase(d.decisionOpen, func(backdrop, panel ui.Element) {
		tpl := d.replacement
		title, detail := "Discard unsaved changes?", "Closing the editor will delete this draft."
		if tpl != nil {
			title = "Replace this draft?"
			detail = "This replaces the automation’s name, prompt, schedule and grace period."
		} else if name := strings.TrimSpace(d.Name.Peek()); name != "" {
			detail = "Changes to “" + name + "” will be lost."
		}
		cancel := func() { d.decisionOpen.Set(false) }
		confirm := func() {
			if d.Submitting.Peek() {
				return
			}
			cancel()
			if tpl == nil {
				d.Open.Set(false)
			} else {
				ApplyTemplate(d, *tpl)
			}
		}
		backdrop.Style(style.Padding(20, 16), style.Background(p.BgMask))
		panel.Label(title).Style(style.Direction(style.Vertical), style.Width(430), style.MaxWidth(style.Percent(100)),
			style.MaxHeight(style.Percent(92)), style.Radius(theme.RadiusLG), style.Overflow(style.Clip),
			style.Background(p.BgElevated), style.TextColor(p.TextPrimary), theme.DialogTransition, p.Elevate(theme.ElevationDialog))
		ui.Row().Style(style.Width(style.Fill), style.Padding(14, 14, 0, 18), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Text(title).Style(style.FontSize(theme.FontLG), style.FontWeight(style.Weight(theme.WeightSemibold)), style.Grow(1), style.MinWidth(0))
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 26, GlyphSize: 14, Title: "Close"}).OnClick(cancel)
		})
		ui.ScrollView().Style(style.Width(style.Fill), style.Shrink(1), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(8, 18, 16, 18), style.Gap(12)).Children(func() {
				ui.Text(detail).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary), style.Pretty(true))
				if tpl != nil {
					ui.Column().Style(v.card, style.Padding(12), style.Gap(6)).Children(func() {
						ui.Text(tpl.Name).Style(v.heading)
						ui.Text(tpl.ScheduleBadge+"  ·  "+MissedRunGraceOptionLabel(tpl.MissedRunGraceMinutes)+" grace").Style(tnum, style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
						ui.Text(tpl.Prompt).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
					})
				}
			})
		})
		theme.HDivider(p.BorderSubtle)
		ui.Row().Style(style.Width(style.Fill), style.Padding(12, 18), style.Gap(8), style.Justify(style.End), style.NoShrink(true)).Children(func() {
			keep := uikit.BtnPrimary
			if tpl == nil {
				uikit.Button("Discard", p, uikit.ButtonProps{Variant: uikit.BtnGhost}).Key("ed-discard").OnClick(confirm)
			} else {
				keep = uikit.BtnDefault
			}
			uikit.Button("Keep editing", p, uikit.ButtonProps{Variant: keep}).Key("ed-keep").AutoFocus().OnClick(cancel)
			if tpl != nil {
				uikit.Button("Use template", p, uikit.ButtonProps{Variant: uikit.BtnPrimary}).Key("ed-replace").OnClick(confirm)
			}
		})
	})
}
