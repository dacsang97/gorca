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
	isHeader   bool
	isNestedWT bool
	colorIdx   int
	project    state.Project
	worktree   state.Worktree
}

func buildProjectRows(snap state.Snapshot) []projectRow {
	rows := make([]projectRow, 0, len(snap.Projects)+len(snap.Worktrees))
	seenWT := make(map[string]bool)

	for pIdx, proj := range snap.Projects {
		if snap.HostFilter != "" && proj.HostKind != "" && proj.HostKind != snap.HostFilter {
			continue
		}
		var activeWTs []state.Worktree
		for _, wtID := range proj.WorktreeIDs {
			wt, ok := snap.WorktreeByID[wtID]
			if !ok || wt.Archived {
				continue
			}
			if snap.HostFilter != "" && wt.HostKind != "" && wt.HostKind != snap.HostFilter {
				continue
			}
			activeWTs = append(activeWTs, wt)
			seenWT[wt.ID] = true
		}

		// Herdr-style simplicity: when a project has exactly 1 main worktree, render it as a single
		// clean Space row (with colored square swatch + hover `+` to add linked worktrees) instead of
		// duplicating the repo name as a separate header + child row.
		if len(activeWTs) == 1 {
			rows = append(rows, projectRow{
				isHeader:   false,
				isNestedWT: false,
				colorIdx:   pIdx,
				project:    proj,
				worktree:   activeWTs[0],
			})
			continue
		}

		rows = append(rows, projectRow{
			isHeader: true,
			colorIdx: pIdx,
			project:  proj,
		})
		for _, wt := range activeWTs {
			rows = append(rows, projectRow{
				isNestedWT: true,
				colorIdx:   pIdx,
				project:    proj,
				worktree:   wt,
			})
		}
	}

	extraIdx := len(snap.Projects)
	for _, wt := range snap.Worktrees {
		if wt.Archived || seenWT[wt.ID] {
			continue
		}
		if snap.HostFilter != "" && wt.HostKind != "" && wt.HostKind != snap.HostFilter {
			continue
		}
		rows = append(rows, projectRow{
			colorIdx: extraIdx,
			worktree: wt,
		})
		extraIdx++
	}
	return rows
}

func renderProjectsSection(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	p := cb.Palette
	rows := buildProjectRows(snap)

	ui.Column(c).Fill().Background(p.BgSidebar).Children(func() {
		// Section header (Herdr 30px calm heading + trailing + button)
		ui.Row(c).FillWidth().Height(30).PaddingLeft(12).PaddingRight(8).Gap(4).Background(p.BgSidebar).Children(func() {
			title := "Spaces"
			if len(snap.Projects) > 0 {
				title = fmt.Sprintf("Spaces · %d", len(snap.Projects))
			}
			ui.Text(c, title).FontSize(11).FontWeight(600).TextColor(p.TextMuted).FillWidth()

			addBtn := ui.ButtonBase(c).Width(24).Height(22).Radius(5)
			if addBtn.Hovered() {
				addBtn.Background(p.BgHover)
			}
			addBtn.Children(func() {
				ui.Row(c).Fill().PaddingX(6).PaddingY(2).Children(func() {
					ui.Text(c, "+").FontSize(14).TextColor(p.TextSecondary)
				})
			})
			if addBtn.Clicked() && cb.OnBrowseProject != nil {
				cb.OnBrowseProject()
			}
		})

		if len(rows) == 0 {
			ui.Column(c).Fill().PaddingX(10).PaddingY(8).Gap(8).Children(func() {
				ui.Column(c).FillWidth().Padding(12).Radius(8).Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(8).Children(func() {
					ui.Text(c, "No spaces yet").FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
					ui.Text(c, "Open a local folder or git repo to start.").FontSize(11).TextColor(p.TextMuted)
					openBtn := ui.ButtonBase(c).FillWidth().PaddingX(10).PaddingY(6).Radius(6).Background(p.Solid)
					openBtn.Children(func() {
						ui.Text(c, "Open Project Folder…").FontSize(11).FontWeight(600).TextColor(p.SolidText)
					})
					if openBtn.Clicked() && cb.OnBrowseProject != nil {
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
				hdr := ui.Row(c).FillWidth().PaddingLeft(12).PaddingRight(8).PaddingTop(8).PaddingBottom(3).Gap(7)
				hdr.Children(func() {
					ui.Box(c).Width(8).Height(8).Radius(2).Background(theme.SpaceColor(r.colorIdx))
					ui.Text(c, projName).FontSize(12).FontWeight(600).TextColor(p.TextSecondary).SingleLine().FillWidth()
					if r.project.HostKind != "" && r.project.HostKind != "local" {
						ui.Text(c, strings.ToUpper(r.project.HostKind)).FontSize(9).FontWeight(600).TextColor(p.Accent)
					}
					if hdr.Hovered() {
						plusBtn := ui.ButtonBase(c).PaddingX(5).PaddingY(1).Radius(4)
						if plusBtn.Hovered() {
							plusBtn.Background(p.BgHover)
						}
						plusBtn.Children(func() {
							ui.Text(c, "+").FontSize(12).TextColor(p.TextSecondary)
						})
						if plusBtn.Clicked() {
							s.NewWorktreeRepo = r.project.ID
							s.NewWorktreeOpen = true
						}
					}
				})
				return
			}

			wt := r.worktree
			leftPad := float32(8)
			if r.isNestedWT {
				leftPad = 20
			}
			rowEl := ui.Row(c).FillWidth().PaddingLeft(leftPad).PaddingRight(8).PaddingY(1)
			rowEl.Children(func() {
				inner := ui.Row(c).FillWidth().Height(30).PaddingX(8).Radius(7).Gap(8)
				if wt.Active {
					inner.Background(p.BgActive)
				} else if inner.Hovered() {
					inner.Background(p.BgHover)
				}
				inner.Children(func() {
					if r.isNestedWT {
						ui.Text(c, "↳").FontSize(11).TextColor(p.TextMuted)
					} else {
						ui.Box(c).Width(8).Height(8).Radius(2).Background(theme.SpaceColor(r.colorIdx))
					}

					// Smart title: for single-worktree project use repo name; for nested worktree use wt label
					title := wt.Name
					if !r.isNestedWT && r.project.Name != "" {
						title = r.project.Name
					}
					if title == "" && wt.Path != "" {
						title = filepath.Base(wt.Path)
					}
					txtCol := p.TextSecondary
					weight := 400
					if wt.Active {
						txtCol = p.TextPrimary
						weight = 500
					}
					ui.Text(c, title).FontSize(12.5).FontWeight(weight).TextColor(txtCol).SingleLine().FillWidth()

					// Herdr signal-only git tail: suppress redundant main/master or duplicate branch names
					branchTail := unusualBranchTail(wt.Branch, title)
					if branchTail != "" {
						ui.Text(c, branchTail).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
					}

					if wt.RolledUrgency != state.UrgencyIdle {
						ui.Box(c).Width(6).Height(6).Radius(3).Background(p.UrgencyColor(wt.RolledUrgency))
					}

					// Hover-only `+` to spawn a linked git worktree from a single-worktree project
					if !r.isNestedWT && r.project.ID != "" && inner.Hovered() {
						plusBtn := ui.ButtonBase(c).PaddingX(4).PaddingY(1).Radius(4)
						if plusBtn.Hovered() {
							plusBtn.Background(p.BgSurfaceAlt)
						}
						plusBtn.Children(func() {
							ui.Text(c, "+").FontSize(12).TextColor(p.TextSecondary)
						})
						if plusBtn.Clicked() {
							s.NewWorktreeRepo = r.project.ID
							s.NewWorktreeOpen = true
						}
					}
				})
			})
			if rowEl.Clicked() && cb.OnSelectWorktree != nil {
				cb.OnSelectWorktree(wt.ID)
			}
		}).Fill()
	})
}

func unusualBranchTail(branch, title string) string {
	b := strings.TrimSpace(branch)
	b = strings.TrimPrefix(b, "refs/heads/")
	b = strings.TrimPrefix(b, "refs/remotes/origin/")
	if b == "" || b == "main" || b == "master" || b == title || strings.EqualFold(b, title) {
		return ""
	}
	if len(b) > 14 {
		return b[:13] + "…"
	}
	return b
}
