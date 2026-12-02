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

	eligible := make(map[string]state.Worktree, len(snap.Worktrees))
	for _, wt := range snap.Worktrees {
		if wt.Archived {
			continue
		}
		if snap.HostFilter != "" && wt.HostKind != "" && wt.HostKind != snap.HostFilter {
			continue
		}
		eligible[wt.ID] = wt
	}

	// Group explicit parentWorktreeId children (including cross-repo nested workspaces like
	// sale-agent-app and its dep-ci-* worktrees inside m1-seller-ai) and path-nested main repos.
	childrenByParent := make(map[string][]state.Worktree)
	hasParent := make(map[string]bool)
	for _, wt := range snap.Worktrees {
		if _, ok := eligible[wt.ID]; !ok {
			continue
		}
		pid := wt.ParentWorktreeID
		if pid == "" || pid == wt.ID {
			if wt.IsMain && wt.Path != "" {
				pid = findEnclosingWorktreeID(wt, snap.Worktrees, eligible)
			}
		}
		if pid != "" && pid != wt.ID {
			if _, ok := eligible[pid]; ok {
				childrenByParent[pid] = append(childrenByParent[pid], wt)
				hasParent[wt.ID] = true
			}
		}
	}

	projByID := make(map[string]state.Project, len(snap.Projects))
	for _, p := range snap.Projects {
		projByID[p.ID] = p
	}

	appendChildren := func(parentID string, colorIdx int, fallbackProj state.Project) {
		for _, child := range childrenByParent[parentID] {
			if seenWT[child.ID] {
				continue
			}
			seenWT[child.ID] = true
			childProj := fallbackProj
			if p, ok := projByID[child.RepoID]; ok {
				childProj = p
			}
			rows = append(rows, projectRow{
				isNestedWT: true,
				colorIdx:   colorIdx,
				project:    childProj,
				worktree:   child,
			})
		}
	}

	for pIdx, proj := range snap.Projects {
		if snap.HostFilter != "" && proj.HostKind != "" && proj.HostKind != snap.HostFilter {
			continue
		}
		var activeWTs []state.Worktree
		for _, wtID := range proj.WorktreeIDs {
			wt, ok := eligible[wtID]
			if !ok || hasParent[wt.ID] || seenWT[wt.ID] {
				continue
			}
			activeWTs = append(activeWTs, wt)
		}
		if len(activeWTs) == 0 {
			continue
		}

		// Herdr-style simplicity: when a project has 1 top-level worktree, render it as a single
		// Space row and place any linked/nested child worktrees directly underneath.
		if len(activeWTs) == 1 {
			wt := activeWTs[0]
			seenWT[wt.ID] = true
			rows = append(rows, projectRow{
				isHeader:   false,
				isNestedWT: false,
				colorIdx:   pIdx,
				project:    proj,
				worktree:   wt,
			})
			appendChildren(wt.ID, pIdx, proj)
			continue
		}

		// When a workspace has multiple worktrees of its own, promote its main worktree to the
		// clickable parent row and render all linked child worktrees indented underneath.
		mainIdx := -1
		for idx, wt := range activeWTs {
			if wt.IsMain || (proj.Path != "" && wt.Path == proj.Path) {
				mainIdx = idx
				break
			}
		}
		if mainIdx >= 0 {
			mainWT := activeWTs[mainIdx]
			seenWT[mainWT.ID] = true
			rows = append(rows, projectRow{
				isHeader:   false,
				isNestedWT: false,
				colorIdx:   pIdx,
				project:    proj,
				worktree:   mainWT,
			})
			appendChildren(mainWT.ID, pIdx, proj)
			for idx, wt := range activeWTs {
				if idx == mainIdx || seenWT[wt.ID] {
					continue
				}
				seenWT[wt.ID] = true
				rows = append(rows, projectRow{
					isNestedWT: true,
					colorIdx:   pIdx,
					project:    proj,
					worktree:   wt,
				})
				appendChildren(wt.ID, pIdx, proj)
			}
		} else {
			rows = append(rows, projectRow{
				isHeader: true,
				colorIdx: pIdx,
				project:  proj,
				worktree: activeWTs[0],
			})
			for _, wt := range activeWTs {
				if seenWT[wt.ID] {
					continue
				}
				seenWT[wt.ID] = true
				rows = append(rows, projectRow{
					isNestedWT: true,
					colorIdx:   pIdx,
					project:    proj,
					worktree:   wt,
				})
				appendChildren(wt.ID, pIdx, proj)
			}
		}
	}

	extraIdx := len(snap.Projects)
	for _, wt := range snap.Worktrees {
		if _, ok := eligible[wt.ID]; !ok || seenWT[wt.ID] || hasParent[wt.ID] {
			continue
		}
		seenWT[wt.ID] = true
		rows = append(rows, projectRow{
			colorIdx: extraIdx,
			worktree: wt,
		})
		appendChildren(wt.ID, extraIdx, state.Project{})
		extraIdx++
	}
	return rows
}

func findEnclosingWorktreeID(child state.Worktree, all []state.Worktree, eligible map[string]state.Worktree) string {
	childClean := filepath.Clean(child.Path)
	bestID := ""
	bestLen := 0
	for _, cand := range all {
		if cand.ID == child.ID || cand.Path == "" {
			continue
		}
		if _, ok := eligible[cand.ID]; !ok {
			continue
		}
		candClean := filepath.Clean(cand.Path)
		if len(candClean) >= len(childClean) {
			continue
		}
		prefix := candClean + string(filepath.Separator)
		if strings.HasPrefix(childClean, prefix) && len(candClean) > bestLen {
			bestLen = len(candClean)
			bestID = cand.ID
		}
	}
	return bestID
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
		s.ProjectsList.KeepOffset = true

		ui.List(c, &s.ProjectsList, len(rows), func(i int) {
			r := rows[i]
			if r.isHeader {
				projName := r.project.Name
				if projName == "" && r.project.Path != "" {
					projName = filepath.Base(r.project.Path)
				}
				clickedPlus := false
				hdr := ui.ButtonBase(c).FillWidth().PaddingLeft(12).PaddingRight(8).PaddingTop(8).PaddingBottom(3).Radius(6)
				if hdr.Hovered() {
					hdr.Background(p.BgHover)
				}
				hdr.Children(func() {
					ui.Row(c).FillWidth().Gap(7).Children(func() {
						ui.Box(c).Width(8).Height(8).Radius(2).Background(theme.SpaceColor(r.colorIdx))
						ui.Text(c, projName).FontSize(12).FontWeight(600).TextColor(p.TextSecondary).SingleLine().FillWidth()
						if r.project.HostKind != "" && r.project.HostKind != "local" {
							ui.Text(c, strings.ToUpper(r.project.HostKind)).FontSize(9).FontWeight(600).TextColor(p.Accent)
						}
						if hdr.Hovered() {
							plusBtn := ui.ButtonBase(c).PaddingX(5).PaddingY(1).Radius(4)
							if plusBtn.Hovered() {
								plusBtn.Background(p.BgSurfaceAlt)
							}
							plusBtn.Children(func() {
								ui.Text(c, "+").FontSize(12).TextColor(p.TextSecondary)
							})
							if plusBtn.Clicked() {
								clickedPlus = true
								s.NewWorktreeRepo = r.project.ID
								s.NewWorktreeOpen = true
							}
						}
					})
				})
				if hdr.Clicked() && !clickedPlus && r.worktree.ID != "" && cb.OnSelectWorktree != nil {
					cb.OnSelectWorktree(r.worktree.ID)
				}
				return
			}

			wt := r.worktree
			leftPad := float32(8)
			if r.isNestedWT {
				leftPad = 20
			}
			clickedPlus := false
			ui.Row(c).FillWidth().PaddingLeft(leftPad).PaddingRight(8).PaddingY(1).Children(func() {
				btn := ui.ButtonBase(c).FillWidth().Height(30).PaddingX(8).Radius(7)
				if wt.Active {
					btn.Background(p.BgActive)
				} else if btn.Hovered() {
					btn.Background(p.BgHover)
				}
				btn.Children(func() {
					ui.Row(c).FillWidth().Gap(8).Children(func() {
						if r.isNestedWT {
							ui.Text(c, "↳").FontSize(11).TextColor(p.TextMuted)
						} else {
							ui.Box(c).Width(8).Height(8).Radius(2).Background(theme.SpaceColor(r.colorIdx))
						}

						// Smart title: for parent/single-worktree project or nested main repo use repo name;
						// for linked branch worktrees use wt label
						title := wt.Name
						if (!r.isNestedWT || wt.IsMain) && r.project.Name != "" {
							title = r.project.Name
						} else if wt.IsMain && wt.RepoName != "" {
							title = wt.RepoName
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

						// Hover-only `+` to spawn a linked git worktree from a parent Space row
						if !r.isNestedWT && r.project.ID != "" && btn.Hovered() {
							plusBtn := ui.ButtonBase(c).PaddingX(4).PaddingY(1).Radius(4)
							if plusBtn.Hovered() {
								plusBtn.Background(p.BgSurfaceAlt)
							}
							plusBtn.Children(func() {
								ui.Text(c, "+").FontSize(12).TextColor(p.TextSecondary)
							})
							if plusBtn.Clicked() {
								clickedPlus = true
								s.NewWorktreeRepo = r.project.ID
								s.NewWorktreeOpen = true
							}
						}
					})
				})
				if btn.Clicked() && !clickedPlus && cb.OnSelectWorktree != nil {
					cb.OnSelectWorktree(wt.ID)
				}
			})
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
