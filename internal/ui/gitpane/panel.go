package gitpane

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// PanelState holds Source Control right-panel state for the active worktree.
type PanelState struct {
	WorktreeID string
	HostKind   string
	Status     *orcarpc.GitStatusResult
	Branches   []string
	CommitMsg  *ui.TextBuffer
	ListState  ui.ListState
	NewBranch  string
	BranchOpen bool
}

func NewPanelState() *PanelState {
	return &PanelState{
		CommitMsg: ui.NewTextBuffer(""),
	}
}

type PanelCallbacks struct {
	Palette          theme.Palette
	OnOpenDiff       func(worktreeID, relPath string, staged bool)
	OnStage          func(worktreeID, relPath string)
	OnUnstage        func(worktreeID, relPath string)
	OnDiscard        func(worktreeID, relPath string)
	OnCommit         func(worktreeID, msg string)
	OnGenerateCommit func(worktreeID string)
	OnPush           func(worktreeID string)
	OnPull           func(worktreeID string)
	OnSwitchBranch   func(worktreeID, branch string)
	OnCreateBranch   func(worktreeID, branch string)
}

func RenderPanel(c *ui.Context, s *PanelState, cb PanelCallbacks) {
	p := cb.Palette
	if s.CommitMsg == nil {
		s.CommitMsg = ui.NewTextBuffer("")
	}

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		branch := "—"
		ahead, behind := 0, 0
		if s.Status != nil {
			if s.Status.Branch != "" {
				branch = s.Status.Branch
			}
			ahead = s.Status.AheadCount()
			behind = s.Status.BehindCount()
		}

		// Clean branch & sync header
		ui.Row(c).FillWidth().Height(34).PaddingX(10).Gap(6).Children(func() {
			brBtn := ui.ButtonBase(c).PaddingX(7).PaddingY(3).Radius(5).Background(p.BgSurface)
			if brBtn.Hovered() {
				brBtn.Background(p.BgSurfaceAlt)
			}
			brBtn.Children(func() {
				ui.Text(c, "⎇ "+branch).FontSize(11).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
			})
			if brBtn.Clicked() {
				s.BranchOpen = true
			}
			if ahead > 0 || behind > 0 {
				ui.Text(c, fmt.Sprintf("↑%d ↓%d", ahead, behind)).FontSize(10.5).TextColor(p.TextMuted)
			}
			ui.Box(c).FillWidth()
			if compactAction(c, "Pull", p) && cb.OnPull != nil {
				cb.OnPull(s.WorktreeID)
			}
			if compactAction(c, "Push", p) && cb.OnPush != nil {
				cb.OnPush(s.WorktreeID)
			}
		})
		theme.HDivider(c, p.BorderSubtle)

		// Changed files list
		var entries []orcarpc.GitStatusEntry
		if s.Status != nil {
			entries = s.Status.Entries
		}
		if len(entries) == 0 {
			ui.Column(c).Fill().Padding(14).Gap(4).Children(func() {
				ui.Text(c, "Working tree clean").FontSize(12).FontWeight(500).TextColor(p.TextSecondary)
				ui.Text(c, "Modified and untracked files will appear here.").FontSize(11).TextColor(p.TextMuted)
			})
		} else {
			s.ListState.Key = func(i int) any { return entries[i].Area + ":" + entries[i].Path }
			ui.List(c, &s.ListState, len(entries), func(i int) {
				e := entries[i]
				staged := e.Area == "staged"
				mark := e.ShortMark()
				markCol := gitStatusColor(mark, p)

				rowWrap := ui.Row(c).FillWidth().PaddingX(6).PaddingY(1)
				rowWrap.Children(func() {
					row := ui.Row(c).FillWidth().Height(28).PaddingX(8).Radius(6).Gap(7)
					if row.Hovered() {
						row.Background(p.BgHover)
					}
					row.Children(func() {
						badge := mark
						if staged {
							badge = "S·" + mark
						}
						ui.Text(c, badge).FontSize(10).FontWeight(700).TextColor(markCol)
						ui.Text(c, e.Path).FontSize(12).TextColor(p.TextPrimary).SingleLine().FillWidth()

						if row.Hovered() {
							if staged {
								if compactAction(c, "−", p) && cb.OnUnstage != nil {
									cb.OnUnstage(s.WorktreeID, e.Path)
								}
							} else {
								if compactAction(c, "+", p) && cb.OnStage != nil {
									cb.OnStage(s.WorktreeID, e.Path)
								}
								if compactAction(c, "↺", p) && cb.OnDiscard != nil {
									cb.OnDiscard(s.WorktreeID, e.Path)
								}
							}
						}
					})
					if row.Clicked() && cb.OnOpenDiff != nil {
						cb.OnOpenDiff(s.WorktreeID, e.Path, staged)
					}
				})
			}).Fill()
		}

		// Herdr-style bottom Commit bar
		theme.HDivider(c, p.BorderSubtle)
		ui.Column(c).FillWidth().Padding(10).Gap(6).Background(p.BgSurface).Children(func() {
			ui.TextAreaBuffer(c, s.CommitMsg).Placeholder("Commit message…").FillWidth().Height(54)
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				if compactAction(c, "✦ AI Msg", p) && cb.OnGenerateCommit != nil {
					cb.OnGenerateCommit(s.WorktreeID)
				}
				ui.Box(c).FillWidth()
				commitBtn := ui.ButtonBase(c).PaddingX(12).PaddingY(5).Radius(6).Background(p.Solid)
				commitBtn.Children(func() {
					ui.Text(c, "Commit").FontSize(11).FontWeight(600).TextColor(p.SolidText)
				})
				if commitBtn.Clicked() {
					msg := strings.TrimSpace(s.CommitMsg.String())
					if msg != "" && cb.OnCommit != nil {
						cb.OnCommit(s.WorktreeID, msg)
						s.CommitMsg.Set("")
					}
				}
			})
		})
	})

	if s.BranchOpen {
		ui.Modal(c, &s.BranchOpen, func() {
			ui.Column(c).Width(380).Padding(18).Gap(10).Background(p.BgSurface).Border(1, p.BorderStrong).Radius(10).Children(func() {
				ui.Text(c, fmt.Sprintf("Branches (%d)", len(s.Branches))).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
				theme.HDivider(c, p.BorderSubtle)
				for _, b := range s.Branches {
					br := b
					bRow := ui.ButtonBase(c).FillWidth().PaddingX(10).PaddingY(6).Radius(6)
					if bRow.Hovered() {
						bRow.Background(p.BgHover)
					}
					bRow.Children(func() {
						ui.Text(c, "⎇ "+br).FontSize(12).TextColor(p.TextPrimary).SingleLine()
					})
					if bRow.Clicked() {
						if cb.OnSwitchBranch != nil {
							cb.OnSwitchBranch(s.WorktreeID, br)
						}
						s.BranchOpen = false
					}
				}
				theme.HDivider(c, p.BorderSubtle)
				ui.Row(c).Gap(6).Children(func() {
					ui.TextInput(c, &s.NewBranch).Placeholder("new-branch-name").FillWidth()
					if ui.PrimaryButton(c, "Create").Clicked() {
						if nb := strings.TrimSpace(s.NewBranch); nb != "" && cb.OnCreateBranch != nil {
							cb.OnCreateBranch(s.WorktreeID, nb)
							s.NewBranch = ""
							s.BranchOpen = false
						}
					}
				})
			})
		})
	}
}

func compactAction(c *ui.Context, label string, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(6).PaddingY(3).Radius(5)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(p.TextSecondary)
	})
	return b.Clicked()
}

func gitStatusColor(mark string, p theme.Palette) ui.Color {
	switch mark {
	case "A", "?":
		return p.Success
	case "D", "U":
		return p.Danger
	default:
		return p.Warning
	}
}
