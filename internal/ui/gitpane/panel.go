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
	WorktreeID  string
	HostKind    string
	Status      *orcarpc.GitStatusResult
	Branches    []string
	CommitMsg   *ui.TextBuffer
	ListState   ui.ListState
	NewBranch   string
	BranchOpen  bool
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

	ui.Column(c).Fill().Background(p.BgSidebar).Children(func() {
		branch := "—"
		if s.Status != nil && s.Status.Branch != "" {
			branch = s.Status.Branch
		}
		ui.Row(c).FillWidth().Height(30).PaddingX(8).Gap(6).Background(p.BgSidebar).Border(1, p.Border).Children(func() {
			ui.Text(c, "SOURCE CONTROL").FontSize(11).FontWeight(600).TextColor(p.TextMuted).FillWidth()
			if ui.Button(c, "⎇ "+branch).Clicked() {
				s.BranchOpen = true
			}
		})

		// Commit composer
		ui.Column(c).FillWidth().Padding(8).Gap(6).Border(1, p.Border).Children(func() {
			ui.TextAreaBuffer(c, s.CommitMsg).Placeholder("Commit message...").FillWidth().Height(56)
			ui.Row(c).FillWidth().Gap(4).Children(func() {
				if ui.PrimaryButton(c, "Commit").Clicked() {
					msg := strings.TrimSpace(s.CommitMsg.String())
					if msg != "" && cb.OnCommit != nil {
						cb.OnCommit(s.WorktreeID, msg)
						s.CommitMsg.Set("")
					}
				}
				if ui.Button(c, "AI Msg").Clicked() && cb.OnGenerateCommit != nil {
					cb.OnGenerateCommit(s.WorktreeID)
				}
				if ui.Button(c, "Pull").Clicked() && cb.OnPull != nil {
					cb.OnPull(s.WorktreeID)
				}
				if ui.Button(c, "Push").Clicked() && cb.OnPush != nil {
					cb.OnPush(s.WorktreeID)
				}
			})
		})

		var entries []orcarpc.GitStatusEntry
		if s.Status != nil {
			entries = s.Status.Entries
		}
		if len(entries) == 0 {
			ui.Column(c).Fill().Padding(12).Children(func() {
				ui.Text(c, "Working tree clean").FontSize(12).TextColor(p.TextMuted)
			})
			return
		}

		s.ListState.Key = func(i int) any { return entries[i].Area + ":" + entries[i].Path }
		ui.List(c, &s.ListState, len(entries), func(i int) {
			e := entries[i]
			staged := e.Area == "staged"
			row := ui.Row(c).FillWidth().PaddingX(8).PaddingY(5).Gap(6)
			row.Children(func() {
				badge := e.Status
				if staged {
					badge = "S:" + badge
				}
				ui.Text(c, badge).FontSize(10).FontWeight(600).TextColor(p.Warning)
				ui.Text(c, e.Path).FontSize(12).TextColor(p.TextPrimary).SingleLine().FillWidth()
				if staged {
					if ui.Button(c, "-").Clicked() && cb.OnUnstage != nil {
						cb.OnUnstage(s.WorktreeID, e.Path)
					}
				} else {
					if ui.Button(c, "+").Clicked() && cb.OnStage != nil {
						cb.OnStage(s.WorktreeID, e.Path)
					}
					if ui.Button(c, "↺").Clicked() && cb.OnDiscard != nil {
						cb.OnDiscard(s.WorktreeID, e.Path)
					}
				}
			})
			if row.Clicked() && cb.OnOpenDiff != nil {
				cb.OnOpenDiff(s.WorktreeID, e.Path, staged)
			}
		}).Fill()
	})

	if s.BranchOpen {
		ui.Modal(c, &s.BranchOpen, func() {
			ui.Column(c).Width(380).Padding(16).Gap(8).Background(p.BgPanel).Border(1, p.BorderStrong).Radius(8).Children(func() {
				ui.Text(c, fmt.Sprintf("Branches (%d)", len(s.Branches))).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
				for _, b := range s.Branches {
					br := b
					if ui.Button(c, br).FillWidth().Clicked() {
						if cb.OnSwitchBranch != nil {
							cb.OnSwitchBranch(s.WorktreeID, br)
						}
						s.BranchOpen = false
					}
				}
				ui.Row(c).Gap(6).Children(func() {
					ui.TextInput(c, &s.NewBranch).Placeholder("new-branch").FillWidth()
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
