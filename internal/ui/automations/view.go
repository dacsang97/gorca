package automations

import (
	"fmt"
	"runtime"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Callbacks are what the page shows besides its State, and what it asks of
// the app. RailVisible and Machines are followed; nil is false, or none.
type Callbacks struct {
	AgentModels           func(machineID, agent string) tabstrip.LauncherModels
	Palette               theme.Palette
	RailVisible           func() bool
	Machines              func() []MachineInfo
	OnRefresh             func()
	OnOpenCreate          func(defaultMachineID string)
	OnOpenEdit            func(row HostAutomationRow)
	OnToggleEnabled       func(row HostAutomationRow, enabled bool)
	OnRunNow              func(row HostAutomationRow)
	OnRerun               func(row HostAutomationRow, runID string)
	OnCancelRun           func(row HostAutomationRow, run orcarpc.AutomationRunItem)
	OnDelete              func(row HostAutomationRow)
	OnSelectAutomation    func(row HostAutomationRow)
	OnLoadRuns            func()
	OnLoadMore            func(row HostAutomationRow)
	OnOpenTarget          func(row HostAutomationRow)
	OnCopyWebhookURL      func(row HostAutomationRow, cloud bool)
	CloudWebhookAvailable func(hookID string) bool
	OnEditInChat          func(row HostAutomationRow)
	OnBotSettings         func(row HostAutomationRow, page string)
	OnLoadItems           func(machineID, botID, id string, done func([]BotItemOption, error))
	OnOpenItem            func(machineID, botID string, number int)
	OnLoadEventHealth     func(machineID, botID string, done func(EventHealth))
	OnFetchFullRun        func(machineID, automationID, runID string)
	OnOpenSession         func(machineID string, auto orcarpc.AutomationItem, run orcarpc.AutomationRunItem)
	OnOpenRunLink         func(machineID, workspaceID, link string)
	OnLoadRepoHooks       func(machineID, repoID, baseBranch string)
	OnSubmitEditor        func(sub EditorSubmission)
}

// view is one mount of the page: its model, and what its parts derive from it.
type view struct {
	s  *State
	p  theme.Palette
	cb Callbacks
	looks

	machines *ui.Memo[[]MachineInfo]
	showHost *ui.Memo[bool]
	width    *ui.Memo[float32] // of the page, without the rail
	selected *ui.Memo[HostAutomationRow]
	runs     *ui.Memo[[]orcarpc.AutomationRunItem] // of the selected automation, newest first
	run      *ui.Memo[*orcarpc.AutomationRunItem]  // the one Run Details shows, nil for none
}

// looks are the text and card styles the page repeats.
type looks struct {
	column, value, note, heading, figure, card style.Attr
}

func makeLooks(p theme.Palette) looks {
	line := style.SingleLine(true)
	return looks{
		column:  style.Of(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextMuted), line),
		value:   style.Of(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextSecondary), line),
		note:    style.Of(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), line),
		heading: style.Of(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), line),
		figure:  style.Of(style.FontSize(theme.FontLG-1), style.FontWeight(style.Weight(theme.WeightSemibold)), line),
		card: style.Of(style.Width(style.Fill), style.Radius(theme.RadiusLG), style.Background(p.BgSurface),
			style.BorderWidth(1), style.BorderColor(p.BorderSubtle)),
	}
}

var (
	tnum     = style.FontFeatures("tnum")
	ellipsis = style.Ellipsis("…")
)

func newView(s *State, cb Callbacks) *view {
	v := &view{s: s, p: cb.Palette, cb: cb, looks: makeLooks(cb.Palette)}
	size := ui.Current().Size()
	v.machines = rx.DeriveDeep(func() []MachineInfo {
		if cb.Machines == nil {
			return nil
		}
		return cb.Machines()
	}, &s.Rev)
	if cb.OnLoadEventHealth != nil {
		v.machines = v.watchEventHealth(v.machines)
	}
	v.showHost = rx.Derive(func() bool { return hasMultipleHosts(s, v.machines.Get()) }, &s.Rev)
	v.width = ui.NewMemo(func() float32 {
		w := size.Get().Width
		if w <= 0 {
			return 1200
		}
		if rx.On(cb.RailVisible) && w > 40 {
			w -= 40
		}
		return w
	})
	v.selected = rx.DeriveDeep(func() HostAutomationRow {
		if s.ArchivedRun != nil {
			return *s.ArchivedRun
		}
		if row := s.FindRow(s.SelectedRowKey); row != nil {
			return *row
		}
		return HostAutomationRow{}
	}, &s.Rev)
	// The model edits a history in place, so the view compares copies.
	v.runs = rx.DeriveDeep(func() []orcarpc.AutomationRunItem { return slices.Clone(s.RowRuns(v.selected.Get())) }, &s.Rev)
	v.run = rx.DeriveDeep(func() *orcarpc.AutomationRunItem { return resolveCurrentRun(s, v.selected.Get()) }, &s.Rev)
	return v
}

// change runs a handler's edit of the model and tells the views.
func (v *view) change(edit func()) {
	edit()
	v.s.Rev.Touch()
}

// has is a condition on the model's plain fields.
func (v *view) has(cond func() bool) func() bool {
	return func() bool { v.s.Rev.Track(); return cond() }
}

// atLeast tells whether the page is as wide as w.
func (v *view) atLeast(w float32) func() bool {
	return func() bool { return v.width.Get() >= w }
}

// gutter is the page's side padding.
func (v *view) gutter() float32 {
	if v.width.Get() < 760 {
		return 14
	}
	return 24
}

func (v *view) busy(rowKey func() string) func() bool {
	return v.has(func() bool { return v.s.BusyByKey[rowKey()] })
}

func (v *view) openDetail(row HostAutomationRow) {
	v.change(func() { v.s.OpenDetail(row.Key()) })
	v.notifySelected(row)
}

func (v *view) notifySelected(row HostAutomationRow) {
	if v.cb.OnSelectAutomation != nil {
		v.cb.OnSelectAutomation(row)
	}
}

func (v *view) openEdit(row HostAutomationRow) {
	v.s.OpenEditModal(row)
	if v.cb.OnOpenEdit != nil {
		v.cb.OnOpenEdit(row)
	}
}

func (v *view) runNow(row HostAutomationRow) {
	if v.cb.OnRunNow != nil && v.automationBlocked(row) == "" && !v.s.BusyByKey[row.Key()] {
		v.cb.OnRunNow(row)
	}
}

func (v *view) toggleEnabled(row HostAutomationRow) {
	if v.cb.OnToggleEnabled != nil {
		v.cb.OnToggleEnabled(row, !row.Automation.Enabled)
	}
}

func (v *view) openSession(row HostAutomationRow, run orcarpc.AutomationRunItem) {
	if v.cb.OnOpenSession != nil {
		v.cb.OnOpenSession(row.MachineID, row.Automation, run)
	}
}

// relativeTime returns FormatRelativeTime's text, which its reader follows as
// time passes for as long as the part of the page that made it shows. Those
// texts count minutes at the finest.
func relativeTime() func(ms int64) string {
	c := ui.Current()
	passed := ui.NewSignal(0)
	var cancel func()
	var wait func()
	wait = func() {
		cancel = c.After(30*time.Second, func() {
			passed.Set(passed.Peek() + 1)
			wait()
		})
	}
	wait()
	ui.OnCleanup(func() { cancel() })
	return func(ms int64) string {
		passed.Get()
		return FormatRelativeTime(ms)
	}
}

// pageKey is what the page is about: another key is another page.
type pageKey struct{ view, row string }

func (s *State) pageKey() pageKey {
	if s.PendingRecord.AutomationID != "" || s.CatalogLoading && len(s.Rows) == 0 {
		return pageKey{view: "loading"}
	}
	switch page := s.EffectivePageView(); page {
	case "detail", "run", "archive":
		return pageKey{page, s.SelectedRowKey}
	case "automations":
		if len(s.Rows) == 0 && len(s.CatalogErrors) == 0 {
			return pageKey{view: "empty"}
		}
	}
	return pageKey{view: "list"}
}

// Render builds GOrca's Orca-inspired full-width Automations workbench:
//   - Unified window-drag top bar with contextual drill-down breadcrumbs & single primary CTA
//   - Automations | Runs sub-navigation with consolidated Filters popover & active chips
//   - Full-width sortable Automations table (adaptive single-host vs multi-host columns)
//   - Drill-down Automation Detail (3-cell Run Health Strip + Prompt/Config + Recent Runs rail) & Run Details
//
// It runs once per mount, and follows s.Rev, the signals of s and the functions of cb.
func Render(s *State, cb Callbacks) {
	v := newView(s, cb)
	p := v.p
	page := rx.Derive(s.pageKey, &s.Rev)
	ui.Column().Style(style.Grow(1), style.Height(style.Fill), style.MinWidth(0), style.Background(p.BgChrome)).Children(func() {
		v.topBar(page)
		ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Background(p.BgPanel), style.Overflow(style.Clip), style.Radius(theme.RadiusSheet, 0, 0, 0)).Children(func() {
			theme.HDivider(p.BorderSubtle)
			v.catalogNotice()
			ui.DynamicOn(page.Get, func(page pageKey) {
				switch page.view {
				case "detail":
					v.automationDetailPage()
				case "run", "archive":
					v.runDetailsPage()
				case "loading":
					ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
						ui.Text("Loading automations…").Style(v.value)
					})
				case "empty":
					v.emptyState()
				default:
					v.listSurface()
				}
			})
		})
	})

	ui.Show(v.has(func() bool {
		return (s.PageView == "detail" || s.PageView == "run") && !s.Editor.Open.Get() && !s.ConfirmDeleteOpen.Get()
	}), func() {
		ui.Shortcut(0, ui.KeyEscape, func() {
			v.change(func() {
				if s.PageView == "run" && !s.fromRuns && s.ArchivedRun == nil {
					s.OpenDetail(s.SelectedRowKey)
				} else {
					s.backToList()
				}
			})
		})
	})
	v.fetchFullRuns()
	v.watchHistory()
	v.editorModal()
	v.deleteConfirmModal()
}

func hasMultipleHosts(s *State, machines []MachineInfo) bool {
	if len(machines) > 1 {
		return true
	}
	for _, r := range s.Rows {
		if r.MachineID != "" {
			return true
		}
	}
	return false
}

func (v *view) topBar(page *ui.Memo[pageKey]) {
	p := v.p
	crumb := style.Of(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.SingleLine(true))
	slash := func() {
		ui.Text("/").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.SingleLine(true))
	}
	spacer := func() { ui.Box().Style(style.Grow(1), style.MinWidth(0)) }
	root := func(icon *ui.SVG) {
		label := func() string {
			v.s.Rev.Track()
			if v.s.fromRuns {
				return "Runs"
			}
			return "Automations"
		}
		uikit.Button(label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icon}).
			Key("bc-root").OnClick(func() { v.change(v.s.backToList) })
	}
	name := func() string { return v.selected.Get().Automation.Name }

	ui.Row().Style(style.Width(style.Fill), style.Height(theme.HeaderH), style.PaddingRight(16), style.PaddingLeft(func() float32 {
		switch {
		case runtime.GOOS != "darwin":
			return 16
		case rx.On(v.cb.RailVisible):
			return 36
		default:
			return 76
		}
	}), style.Gap(8), style.Align(style.Center), style.NoShrink(true), style.Background(p.BgChrome)).DragWindow().Children(func() {
		ui.DynamicOn(func() pageKey {
			key := page.Get()
			if key.view == "empty" {
				key.view = "list"
			}
			return key
		}, func(page pageKey) {
			switch page.view {
			case "detail":
				root(icons.ChevronLeft)
				slash()
				ui.Text(name).Style(crumb, style.Shrink(1), style.MinWidth(0), ellipsis)
				spacer()
				v.refreshIcon()
				v.detailHeaderActions()
			case "archive":
				root(icons.ChevronLeft)
				slash()
				ui.Text(name).Style(crumb, style.Shrink(1), style.MinWidth(0), ellipsis)
				spacer()
				uikit.Tag("History only", p, uikit.TagProps{Tone: uikit.ToneNeutral})
			case "run":
				root(nil)
				slash()
				uikit.Button(name, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).
					Key("bc-auto-run").OnClick(func() { v.openDetail(v.selected.Get()) })
				ui.Show(v.hasRun, func() {
					slash()
					ui.Text(func() string { return runTitle(v.currentRun()) }).Style(crumb, tnum)
				})
				spacer()
				v.refreshIcon()
				ui.Show(v.hasRun, v.runHeaderActions)
			default:
				ui.Text("Automations").Style(style.FontSize(theme.FontMD), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.SingleLine(true))
				spacer()
				v.refreshIcon()
				uikit.Button("New Automation", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Icon: icons.Plus}).
					Key("auto-new-btn").OnClick(func() { v.openCreate(nil) })
			}
		})
	})
}

func runTitle(run orcarpc.AutomationRunItem) string {
	if run.RunNumber > 0 {
		return fmt.Sprintf("Run #%d", run.RunNumber)
	}
	return "Run"
}

func (v *view) refreshIcon() {
	uikit.ActionIcon(icons.Refresh, v.p, uikit.ActionIconProps{BoxSize: theme.ControlSM, GlyphSize: 14, Title: "Refresh automations"}).
		Key("auto-refresh").OnClick(func() {
		if v.cb.OnRefresh != nil {
			v.cb.OnRefresh()
		}
	})
}

// openCreate opens the editor on the machine the list is filtered to, filled
// from tpl unless it is nil.
func (v *view) openCreate(tpl *AutomationTemplate) {
	machine := v.s.FilterMachine
	if machine == "__all__" || machine == "__local__" {
		machine = ""
	}
	if v.s.FilterBotID != "" && tpl == nil {
		machine = v.s.FilterBotMachineID
		v.s.OpenCreateForBot(machine, v.s.FilterBotID, v.machines.Get())
	} else if tpl != nil {
		v.s.OpenCreateModalFromTemplate(machine, v.machines.Get(), *tpl)
	} else {
		v.s.OpenCreateModal(machine, v.machines.Get())
	}
	if v.cb.OnOpenCreate != nil {
		v.cb.OnOpenCreate(machine)
	}
}

func (v *view) latestRunMenuItem(m *ui.Menu, row HostAutomationRow) {
	if row.LatestRun == nil || !CanOpenRunSession(*row.LatestRun) {
		return
	}
	run := *row.LatestRun
	label := "Resume latest run"
	if IsActiveRunStatus(run.Status) {
		label = "Open live session"
	}
	m.Item(label).OnClick(func() { v.openSession(row, run) })
}

func (v *view) rowActionMenu(m *ui.Menu, row HostAutomationRow) {
	m.Item("Open details").OnClick(func() { v.openDetail(row) })
	if label := v.targetLabel(row); label != "" {
		m.Item(label).OnClick(func() { v.openTarget(row) })
	}
	v.latestRunMenuItem(m, row)
	m.Item("Run now").Disabled(v.s.BusyByKey[row.Key()] || v.automationBlocked(row) != "").OnClick(func() { v.runNow(row) })
	m.Item("View all runs").OnClick(func() { v.showRunsOf(row.Key()) })
	m.Item("Edit automation…").OnClick(func() { v.openEdit(row) })
	if pendingSetupReview(row) {
		m.Item("Review setup…").OnClick(func() { v.openEdit(row) })
	}
	v.webhookMenu(m, row)
	toggle := "Pause automation"
	if !row.Automation.Enabled {
		toggle = "Resume automation"
	}
	m.Item(toggle).OnClick(func() { v.toggleEnabled(row) })
	v.deleteMenuItem(m, row)
}

func (v *view) deleteMenuItem(m *ui.Menu, row HostAutomationRow) {
	m.Separator()
	m.Item("Delete automation…").OnClick(func() {
		v.change(func() { v.s.ConfirmDeleteTarget = &row })
		v.s.ConfirmDeleteOpen.Set(true)
	})
}

func (v *view) runActionMenu(m *ui.Menu, row HostAutomationRow, run orcarpc.AutomationRunItem) {
	if CanOpenRunSession(run) {
		m.Item(RunSessionActionLabel(run, false)).OnClick(func() { v.openSession(row, run) })
	}
	m.Item("Inspect run details").OnClick(func() { v.change(func() { v.s.OpenRun(row.Key(), run.ID) }) })
	m.Item("Open automation").OnClick(func() { v.openDetail(row) })
	if label := v.targetLabel(row); label != "" {
		m.Item(label).OnClick(func() { v.openTarget(row) })
	}
	if v.canRerun(run) {
		m.Item("Rerun for original time").Disabled(v.s.BusyByKey[row.Key()] || v.automationBlocked(row) != "").OnClick(func() { v.cb.OnRerun(row, run.ID) })
	}
	if !IsActiveRunStatus(run.Status) {
		m.Item("Run automation now").Disabled(v.s.BusyByKey[row.Key()] || v.automationBlocked(row) != "").OnClick(func() { v.runNow(row) })
	}
}

func (v *view) deleteConfirmModal() {
	s := v.s
	shown := ""
	uikit.Modal(s.ConfirmDeleteOpen, v.p, uikit.ModalProps{
		Title: "Delete automation?",
		SubtitleFunc: func() string {
			s.Rev.Track()
			// The text stays as the dialog leaves, its target gone.
			if t := s.ConfirmDeleteTarget; t != nil {
				shown = fmt.Sprintf("Permanently remove %q from %s. Existing git worktrees on disk are preserved.", t.Automation.Name, t.MachineName)
				if t.Automation.Bot != nil {
					shown = fmt.Sprintf("Remove %q from %s? This stops future runs. Messages already sent to the bot’s chats will stay there.", t.Automation.Name, t.MachineName)
				}
			}
			return shown
		},
		Width:      420,
		OkText:     "Delete",
		DangerOk:   true,
		CancelText: "Cancel",
		OnOk: func() {
			target := s.ConfirmDeleteTarget
			s.ConfirmDeleteOpen.Set(false)
			if target == nil {
				return
			}
			v.change(func() {
				s.ConfirmDeleteTarget = nil
				if s.SelectedRowKey == target.Key() {
					s.ShowAutomationsList()
				}
			})
			if v.cb.OnDelete != nil {
				v.cb.OnDelete(*target)
			}
		},
	}, func() {})
}
