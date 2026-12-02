package sidebar

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type projectRow struct {
	isHeader bool
	project  state.Project
	worktree state.Worktree
}

func buildProjectRows(snap state.Snapshot) []projectRow {
	rows := make([]projectRow, 0, len(snap.Projects)+len(snap.Worktrees))
	seenWT := make(map[string]bool)

	for _, proj := range snap.Projects {
		if snap.HostFilter != "" && proj.HostKind != snap.HostFilter {
			continue
		}
		rows = append(rows, projectRow{isHeader: true, project: proj})
		for _, wtID := range proj.WorktreeIDs {
			wt, ok := snap.WorktreeByID[wtID]
			if !ok || wt.Archived {
				continue
			}
			if snap.HostFilter != "" && wt.HostKind != snap.HostFilter {
				continue
			}
			seenWT[wt.ID] = true
			rows = append(rows, projectRow{worktree: wt})
		}
	}
	for _, wt := range snap.Worktrees {
		if wt.Archived || seenWT[wt.ID] {
			continue
		}
		if snap.HostFilter != "" && wt.HostKind != snap.HostFilter {
			continue
		}
		rows = append(rows, projectRow{worktree: wt})
	}
	return rows
}

func renderProjectsSection(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	p := cb.Palette
	rows := buildProjectRows(snap)

	ui.Column(c).Fill().Background(p.BgSidebar).Children(func() {
		// Section header
		ui.Row(c).FillWidth().Height(34).PaddingX(10).Gap(4).Background(p.BgSidebar).Children(func() {
			ui.Text(c, fmt.Sprintf("PROJECTS · %d", len(snap.Projects))).
				FontSize(11).FontWeight(700).TextColor(p.TextMuted).FillWidth()

			addFolder := ui.ButtonBase(c).PaddingX(7).PaddingY(3).Radius(5).Background(p.AccentSoft)
			addFolder.Children(func() {
				ui.Text(c, "+ Folder").FontSize(11).FontWeight(600).TextColor(p.Accent)
			})
			if addFolder.Clicked() && cb.OnBrowseProject != nil {
				cb.OnBrowseProject()
			}

			colBtn := ui.ButtonBase(c).PaddingX(5).PaddingY(3).Radius(5)
			if colBtn.Hovered() {
				colBtn.Background(p.BgHover)
			}
			colBtn.Children(func() {
				ui.Text(c, "«").FontSize(12).TextColor(p.TextMuted)
			})
			if colBtn.Clicked() && cb.OnToggleCollapse != nil {
				cb.OnToggleCollapse()
			}
		})
		theme.HDivider(c, p.BorderSubtle)

		if len(rows) == 0 {
			ui.Column(c).Fill().Padding(14).Gap(10).Children(func() {
				ui.Column(c).FillWidth().Padding(12).Radius(8).Background(p.BgSurface).Border(1, p.Border).Gap(8).Children(func() {
					ui.Text(c, "No projects added yet").FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
					ui.Text(c, "Pick a local git repository or project folder to start working with terminals, agents, and files.").
						FontSize(11).TextColor(p.TextMuted)
					if ui.PrimaryButton(c, "Open Project Folder…").FillWidth().Clicked() && cb.OnBrowseProject != nil {
						cb.OnBrowseProject()
					}
				})
			})
			return
		}

		s.ProjectsList.Key = func(i int) any {
			if rows[i].isHeader {
				return "proj:" + rows[i].project.ID
			}
			return "wt:" + rows[i].worktree.ID
		}

		ui.List(c, &s.ProjectsList, len(rows), func(i int) {
			r := rows[i]
			if r.isHeader {
				projName := r.project.Name
				if projName == "" && r.project.Path != "" {
					projName = filepath.Base(r.project.Path)
				}
				ui.Row(c).FillWidth().PaddingLeft(10).PaddingRight(8).PaddingTop(10).PaddingBottom(4).Gap(6).Children(func() {
					ui.Box(c).Width(6).Height(6).Radius(3).Background(p.UrgencyColor(r.project.RolledUrgency))
					ui.Text(c, projName).FontSize(11).FontWeight(700).TextColor(p.TextSecondary).SingleLine().FillWidth()
					if r.project.HostKind != "" && r.project.HostKind != "local" {
						ui.Box(c).PaddingX(5).PaddingY(1).Radius(4).Background(p.AccentSoft).Children(func() {
							ui.Text(c, strings.ToUpper(r.project.HostKind)).FontSize(9).FontWeight(600).TextColor(p.Accent)
						})
					}
					plusBtn := ui.ButtonBase(c).PaddingX(5).PaddingY(1).Radius(4)
					if plusBtn.Hovered() {
						plusBtn.Background(p.BgHover)
					}
					plusBtn.Children(func() {
						ui.Text(c, "+").FontSize(12).TextColor(p.TextMuted)
					})
					if plusBtn.Clicked() {
						s.NewWorktreeRepo = r.project.ID
						s.NewWorktreeOpen = true
					}
				})
				return
			}

			wt := r.worktree
			rowEl := ui.Row(c).FillWidth().PaddingX(8).PaddingY(2).Children(func() {
				inner := ui.Row(c).FillWidth().PaddingX(8).PaddingY(6).Radius(6).Gap(8)
				if wt.Active {
					inner.Background(p.BgActive)
				} else if inner.Hovered() {
					inner.Background(p.BgHover)
				}
				inner.Children(func() {
					// Subtle vertical active indicator bar
					barCol := ui.RGBA(0, 0, 0, 0)
					if wt.Active {
						barCol = p.Accent
					}
					ui.Box(c).Width(3).Height(18).Radius(2).Background(barCol)
					ui.Box(c).Width(7).Height(7).Radius(4).Background(p.UrgencyColor(wt.RolledUrgency))
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						name := wt.Name
						if name == "" {
							name = wt.Branch
						}
						if name == "" && wt.Path != "" {
							name = filepath.Base(wt.Path)
						}
						txtCol := p.TextSecondary
						if wt.Active {
							txtCol = p.TextPrimary
						}
						ui.Text(c, name).FontSize(12).FontWeight(500).TextColor(txtCol).SingleLine()
						if wt.Branch != "" && wt.Branch != name {
							ui.Text(c, "⎇ "+wt.Branch).FontSize(10).TextColor(p.TextMuted).SingleLine()
						}
					})
					if wt.HostKind != "" && wt.HostKind != "local" {
						ui.Text(c, strings.ToUpper(wt.HostKind)).FontSize(9).FontWeight(600).TextColor(p.Accent)
					}
				})
			})
			if rowEl.Clicked() && cb.OnSelectWorktree != nil {
				cb.OnSelectWorktree(wt.ID)
			}
		}).Fill()
	})
}
