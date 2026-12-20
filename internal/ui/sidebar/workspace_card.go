package sidebar

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

var workspaceStatuses = []optionChoice{{"No status", ""}, {"Todo", "todo"}, {"In progress", "in-progress"}, {"In review", "in-review"}, {"Done", "completed"}}

func workspaceStatusLabel(id string) string {
	for _, item := range workspaceStatuses {
		if item.value == id {
			return item.label
		}
	}
	return id
}

// WorkspaceTitle is the name a workspace goes by in the sidebar.
func WorkspaceTitle(project state.Project, wt state.Worktree) string {
	title := strings.TrimSpace(wt.Name)
	mainWorktreeName := title == project.Name || title == filepath.Base(wt.Path)
	if wt.Branch != "" && (title == "" || wt.IsMain && mainWorktreeName) {
		return wt.Branch
	}
	if title != "" {
		return title
	}
	if wt.Path != "" {
		return filepath.Base(wt.Path)
	}
	return wt.ID
}

func (s *State) workspaceFilterActive() bool {
	return strings.TrimSpace(s.FilterQuery) != "" || s.FilterRunning || s.FilterAttention
}

func renderWorkspaceCard(c *ui.Context, s *State, r projectRow, cb Callbacks, highlight bool) {
	p, wt := cb.Palette, r.worktree
	title := WorkspaceTitle(r.project, wt)
	var meta []string
	if (r.pinned || s.WorkspaceGroup != "") && r.project.Name != "" {
		meta = append(meta, r.project.Name)
	}
	glyph := icons.Branch
	switch {
	case wt.Detached:
		glyph = icons.GitCommit
		meta = append(meta, "Detached HEAD")
	case wt.Branch == "":
		glyph = icons.Folder
		if wt.Path != "" {
			meta = append(meta, filepath.Base(wt.Path))
		}
	case wt.Branch != title:
		meta = append(meta, wt.Branch)
	case wt.IsMain:
		meta = append(meta, "Main worktree")
	}
	if wt.CreatedByAutomation {
		meta = append(meta, "Automation")
	}
	if wt.CreatedByCLI {
		meta = append(meta, "CLI")
	}
	if wt.Comment != "" {
		meta = append(meta, wt.Comment)
	}
	if wt.WorkspaceStatus != "" && s.WorkspaceGroup != "Status" {
		meta = append(meta, workspaceStatusLabel(wt.WorkspaceStatus))
	}
	if wt.PRState != "" && s.WorkspaceGroup != "PR" {
		meta = append(meta, wt.PRState)
	}
	key := r.machine.key() + "/children:" + wt.ID
	expanded := !s.collapsedProjects[key] || s.workspaceFilterActive()
	height := float32(30)
	if len(meta) > 0 {
		height = 46
	}
	inset := float32(10 + 14*min(6, r.projectDepth) + 18*min(6, r.depth))
	if s.WorkspaceGroup == "" && !r.pinned {
		inset += 10
	}
	actionClicked := false
	ui.Row(c).FillWidth().PaddingX(4).PaddingY(1).Children(func() {
		btn := ui.ButtonBase(c).FillWidth().Height(height).PaddingLeft(inset).PaddingRight(7).Radius(8).Label(title).Selected(wt.Active).Cursor(ui.CursorPointer)
		if wt.Path != "" {
			btn.Tooltip(strings.Join([]string{title, wt.Path}, " · "))
		}
		if wt.Active {
			btn.Background(p.BgSidebarActive)
		} else if btn.Hovered() || btn.Focused() || highlight {
			btn.Background(p.BgHover)
		}
		toggle := false
		btn.Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if r.children > 0 {
					chevron := icons.ChevronRight
					if expanded {
						chevron = icons.ChevronDown
					}
					if uikit.ActionIcon(c, chevron, p, uikit.ActionIconProps{BoxSize: 16, GlyphSize: 12, Title: "Toggle child workspaces of " + title}).Clicked() {
						toggle = true
						s.toggleProjectSection(key)
					}
				} else if wt.RolledUnread || wt.RolledUrgency == state.UrgencyBlocked || wt.RolledUrgency == state.UrgencyWorking {
					renderWorktreeAttention(c, wt, p)
				} else {
					color := p.TextMuted
					if wt.Active {
						color = p.Accent
					}
					ui.Icon(c, glyph).Size(14, 14).TextColor(color).Shrink(0)
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					color := p.TextPrimary
					if wt.Sleeping && !wt.Active {
						color = p.TextMuted
					}
					ui.Text(c, title).FontSize(13).FontWeight(theme.WeightMedium).TextColor(color).SingleLine().FillWidth().Ellipsis("…")
					if len(meta) > 0 {
						ui.Text(c, strings.Join(meta, " · ")).FontSize(11).TextColor(p.TextMuted).SingleLine().FillWidth().Ellipsis("…")
					}
				})
				if r.children > 0 {
					ui.Text(c, strconv.Itoa(r.children)).FontSize(11).TextColor(p.TextMuted)
					renderWorktreeAttention(c, wt, p)
				}
				if wt.IsPinned {
					ui.Icon(c, icons.Pin).Size(12, 12).TextColor(p.TextMuted)
				}
				if wt.Sleeping && !wt.Active {
					ui.Icon(c, icons.Clock).Size(12, 12).TextColor(p.TextMuted)
				}
				menuKey := rowKey(r) + "/workspace-actions"
				menuOpen := s.menuOpen(menuKey)
				if cb.OnWorkspaceAction != nil && (btn.Hovered() || btn.Focused() || *menuOpen) {
					menu := ui.MenuBase(c, menuOpen)
					trigger := menu.Trigger.Size(20, 20).Radius(4).Label("Workspace actions for " + title).Tooltip("New terminal or agent").AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
					if trigger.Hovered() || *s.menuOpen(menuKey) {
						trigger.Background(p.FillSecondary)
					}
					trigger.Children(func() { ui.Icon(c, icons.Plus).Size(13, 13).TextColor(p.TextSecondary) })
					actionClicked = trigger.Clicked() || actionClicked
					menu.Popup(func(panel ui.Element) {
						uikit.StyleMenuPopup(panel, 184, p)
						if uikit.MenuRow(c, menu, icons.Terminal, "New terminal", "", false, false, p).Clicked() {
							actionClicked = true
							machineID := ""
							if r.machine != nil {
								machineID = r.machine.ID
							}
							cb.OnWorkspaceAction(machineID, wt, "terminal")
						}
						if uikit.MenuRow(c, menu, icons.Sparkles, "New agent", "", false, false, p).Clicked() {
							actionClicked = true
							machineID := ""
							if r.machine != nil {
								machineID = r.machine.ID
							}
							cb.OnWorkspaceAction(machineID, wt, "agent")
						}
					})
				}
			})
		})
		spaceContextMenu(c, s, btn, rowKey(r), r.machine.ID, r.machine.Status, r.project, wt, title, cb)
		if btn.Clicked() && !toggle && !actionClicked {
			selectProjectRow(cb, r)
		}
	})
}
