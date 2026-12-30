package sidebar

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ThreadTab identifies an open tab, not an index that can change on reorder.
type ThreadTab struct {
	MachineID, WorkspaceID, PaneID, TabID string
	Kind                                  splittree.TabKind
	Title, FilePath, Shell                string
	Active, Dirty                         bool
}

// Workspace cards reuse the thread list's history, actions and status marks.
// Only the active card includes closed chats, and only when requested.
func (l *projectList) workspaceThreads(key, machineID, workspaceID string) {
	card := &threadList{view: l.view}
	card.model = ui.NewMemoFunc(func() threadsModel {
		source := l.threads.model.Get()
		r, ok := l.model.Get().rows[key]
		if !ok {
			return threadsModel{}
		}
		closed := l.s.ShowClosedThreads && r.machine.Active && r.worktree.Active
		m := threadsModel{projects: source.projects}
		for _, row := range source.all {
			if row.ThreadHome || row.Agent.MachineID != machineID || row.Agent.WorktreeID != workspaceID ||
				row.group() != threadsActive || row.Closed && !closed {
				continue
			}
			if m.rows == nil {
				m.rows = make(map[threadRef]Thread)
			}
			ref := threadRef{key: row.Key()}
			for {
				if _, exists := m.rows[ref]; !exists {
					break
				}
				ref.n++
			}
			m.rows[ref] = row
			m.order = append(m.order, ref)
		}
		return m
	}, never)
	order := ui.NewMemoFunc(func() []threadRef { return card.model.Get().order }, slices.Equal)
	ui.For(order, func(ref threadRef) threadRef { return ref }, func(ref threadRef) {
		ui.Column().Style(fillWidth, style.PaddingLeft(17)).Children(func() { card.threadRow(ref) })
	})
}

func (v *view) inlineThreadTabs(machineID, workspaceID string) {
	cb := v.cb
	if cb.ThreadTabs == nil || workspaceID == "" {
		return
	}
	tabs := ui.NewMemoFunc(func() []ThreadTab {
		v.s.Rev.Track()
		if v.s.LegacySidebar {
			return nil
		}
		return cb.ThreadTabs(machineID, workspaceID)
	}, slices.Equal)
	ui.For(tabs, func(tab ThreadTab) ThreadTab { return tab }, v.inlineThreadTab)
}

func (v *view) inlineThreadTab(tab ThreadTab) {
	cb, p := v.cb, v.p
	active := func() bool { return tab.Active && workspaceVisible(cb) }
	ui.Row().Group().Style(fillWidth, style.PaddingLeft(22), style.PaddingRight(5), style.Align(style.Center)).Children(func() {
		ui.ButtonBase().Label("Open tab: "+tab.Title).Selected(active).Tooltip(tab.Title).
			Style(grow, style.Height(theme.ControlMD), style.Radius(theme.RadiusMD), style.PaddingLeft(8), style.PaddingRight(28), pointer, hoverFill(p.BgHover), chosen(active, p)).
			OnClick(func() {
				if cb.OnOpenThreadTab != nil {
					cb.OnOpenThreadTab(tab)
				}
			}).Children(func() {
			ui.Row().Style(fillWidth, style.Align(style.Center), style.Gap(7)).Children(func() {
				splittree.TabIcon{
					Palette: p, Active: active,
					Tab: func() splittree.Tab {
						return splittree.Tab{Kind: tab.Kind, FilePath: tab.FilePath, Shell: tab.Shell}
					},
					Ink: func() style.Color { return p.TextMuted }, Opacity: func() float32 { return 1 },
				}.Render()
				ui.Text(tab.Title).Style(grow, oneLine, style.FontSize(13), style.TextColor(p.TextPrimary))
				if tab.Dirty {
					ui.Box().Style(size(6, 6), style.Radius(3), style.Background(p.TextMuted))
				}
			})
		})
		if cb.OnCloseThreadTab != nil {
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Close tab: " + tab.Title, Tooltip: "Close tab", BoxSize: 22, GlyphSize: 14}).
				Style(style.Position(style.Absolute), style.Right(9), style.Opacity(0), style.GroupHover(style.Opacity(1)), style.Focused(style.Opacity(1))).
				OnClick(func() { cb.OnCloseThreadTab(tab) })
		}
	})
}
