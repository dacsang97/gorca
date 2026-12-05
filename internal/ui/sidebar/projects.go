package sidebar

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

	// Group ONLY explicit parentWorktreeId children (matching Orca's worktree lineage).
	childrenByParent := make(map[string][]state.Worktree)
	hasParent := make(map[string]bool)
	for _, wt := range snap.Worktrees {
		if _, ok := eligible[wt.ID]; !ok {
			continue
		}
		pid := wt.ParentWorktreeID
		if pid != "" && pid != wt.ID {
			if _, ok := eligible[pid]; ok {
				childrenByParent[pid] = append(childrenByParent[pid], wt)
				hasParent[wt.ID] = true
			}
		}
	}
	for pid, kids := range childrenByParent {
		sort.SliceStable(kids, func(i, j int) bool {
			if kids[i].RolledUrgency != kids[j].RolledUrgency {
				return kids[i].RolledUrgency > kids[j].RolledUrgency
			}
			return strings.ToLower(kids[i].Name) < strings.ToLower(kids[j].Name)
		})
		childrenByParent[pid] = kids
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

func renderProjectsSection(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	p := cb.Palette
	rows := buildProjectRows(snap)

	ui.Column(c).Fill().MinHeight(0).Background(p.BgSidebar).Children(func() {
		uikit.SectionHeader(c, "Spaces", len(snap.Projects), p, func() {
			if uikit.ActionIcon(c, icons.Plus, p, uikit.ActionIconProps{
				BoxSize:   22,
				GlyphSize: 13,
				Title:     "Open project folder",
				Tooltip:   "Open project folder (⌘O)",
			}).Clicked() && cb.OnBrowseProject != nil {
				cb.OnBrowseProject()
			}
		})

		if len(rows) == 0 {
			ui.Column(c).Fill().PaddingX(10).PaddingY(6).Children(func() {
				ui.Column(c).FillWidth().Padding(14).Radius(theme.RadiusMD+2).
					Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(8).Children(func() {
					ui.Text(c, "No spaces yet").FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
					ui.Text(c, "Open a local folder or git repository to start working.").FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).Wrap()
					if uikit.Button(c, "Open Project Folder…", p, uikit.ButtonProps{
						Variant: uikit.BtnPrimary,
						Size:    theme.SizeSM,
						Icon:    icons.FolderPlus,
						Block:   true,
					}).Clicked() && cb.OnBrowseProject != nil {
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
				ui.Row(c).FillWidth().PaddingX(8).PaddingY(1).Children(func() {
					hdr := ui.ButtonBase(c).FillWidth().Height(theme.ControlMD).PaddingX(8).Radius(theme.RadiusMD).
						Label(projName).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
					if hdr.Hovered() || hdr.Focused() {
						hdr.Background(p.BgHover)
					}
					hdr.Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							uikit.SpaceAvatar(c, projName, r.colorIdx, 18)
							ui.Text(c, projName).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).
								TextColor(p.TextSecondary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
							if r.project.HostKind != "" && r.project.HostKind != "local" {
								uikit.Tag(c, strings.ToUpper(r.project.HostKind), p, uikit.TagProps{Tone: uikit.ToneAccent})
							}
							if hdr.Hovered() {
								if uikit.ActionIcon(c, icons.Plus, p, uikit.ActionIconProps{
									BoxSize:   20,
									GlyphSize: 12,
									Title:     "New worktree in " + projName,
								}).Clicked() {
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
				})
				return
			}

			wt := r.worktree
			rowH := theme.ControlMD
			if r.isNestedWT {
				rowH = theme.ControlSM
			}
			clickedPlus := false
			ui.Row(c).FillWidth().PaddingX(8).PaddingY(1).Children(func() {
				title := wt.Name
				if (!r.isNestedWT || wt.IsMain) && r.project.Name != "" {
					title = r.project.Name
				} else if wt.IsMain && wt.RepoName != "" {
					title = wt.RepoName
				}
				if title == "" && wt.Path != "" {
					title = filepath.Base(wt.Path)
				}

				btn := ui.ButtonBase(c).FillWidth().Height(rowH).PaddingX(8).Radius(theme.RadiusMD).
					Label(title).Selected(wt.Active).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
				if wt.Active {
					btn.Background(p.BgActive)
				} else if btn.Hovered() || btn.Focused() {
					btn.Background(p.BgHover)
				}

				btn.Children(func() {
					rowInner := ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center)
					if r.isNestedWT {
						rowInner.PaddingLeft(18)
					}
					rowInner.Children(func() {
						if r.isNestedWT {
							ui.Icon(c, icons.Branch).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
						} else {
							uikit.SpaceAvatar(c, title, r.colorIdx, 18)
						}

						txtCol := p.TextSecondary
						weight := theme.WeightRegular
						if wt.Active {
							txtCol = p.TextPrimary
							weight = theme.WeightMedium
						} else if btn.Hovered() || btn.Focused() {
							txtCol = p.TextPrimary
						}
						ui.Text(c, title).FontSize(theme.FontSM + 0.5).FontWeight(weight).
							TextColor(txtCol).SingleLine().Grow(1).MinWidth(48).Ellipsis("…")

						branchTail := unusualBranchTail(wt.Branch, title)
						if branchTail != "" {
							ui.Text(c, branchTail).FontSize(theme.FontXS).TextColor(p.TextMuted).
								SingleLine().MaxWidth(96).Ellipsis("…")
						}

						if wt.RolledUrgency != state.UrgencyIdle {
							ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Shrink(0).Background(p.UrgencyColor(wt.RolledUrgency))
						}

						if !r.isNestedWT && r.project.ID != "" && btn.Hovered() {
							if uikit.ActionIcon(c, icons.Plus, p, uikit.ActionIconProps{
								BoxSize:   20,
								GlyphSize: 12,
								Title:     "New worktree",
							}).Clicked() {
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
		}).FillWidth().Grow(1).MinHeight(0)
	})
}

func unusualBranchTail(branch, title string) string {
	b := strings.TrimSpace(branch)
	b = strings.TrimPrefix(b, "refs/heads/")
	b = strings.TrimPrefix(b, "refs/remotes/origin/")
	if b == "" || b == "main" || b == "master" || b == title || strings.EqualFold(b, title) {
		return ""
	}
	if len(b) > 16 {
		return b[:15] + "…"
	}
	return b
}
