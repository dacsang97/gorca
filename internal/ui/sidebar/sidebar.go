package sidebar

import (
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type State struct {
	ProjectsList ui.ListState
	AgentsList   ui.ListState

	CollapsedParents map[string]bool
	NewWorktreeOpen  bool
	NewWorktreeRepo  string
	NewWorktreeName  string
	NewWorktreeBase  string
}

func NewState() *State {
	return &State{
		CollapsedParents: make(map[string]bool),
	}
}

type Callbacks struct {
	Palette           theme.Palette
	OnBrowseProject   func()
	OnSelectWorktree  func(worktreeID string)
	OnCreateWorktree  func(repoID, name, baseBranch string)
	OnArchiveWorktree func(worktreeID string)
	OnRemoveWorktree  func(worktreeID string)
	OnJumpToAgent     func(agent *state.AgentItem)
	OnToggleCollapse  func()
	OnSplitChanged    func()
}

// Render builds the Herdr-style resizable split left sidebar:
//   - Top half: Projects & Worktrees across Local/SSH/WSL with native folder browser CTA
//   - Bottom half: Live Agents & nested collapsible Orchestrator workers
func Render(c *ui.Context, s *State, snap state.Snapshot, splitY *float32, collapsed bool, cb Callbacks) {
	p := cb.Palette
	if collapsed {
		ui.Row(c).Width(40).FillHeight().Background(p.BgSidebar).Children(func() {
			ui.Column(c).Fill().Padding(6).Gap(8).Children(func() {
				btn := ui.ButtonBase(c).Padding(6).Radius(6)
				if btn.Hovered() {
					btn.Background(p.BgHover)
				}
				btn.Children(func() {
					ui.Text(c, "»").FontSize(13).TextColor(p.TextSecondary)
				})
				if btn.Clicked() && cb.OnToggleCollapse != nil {
					cb.OnToggleCollapse()
				}
			})
			theme.VDivider(c, p.BorderSubtle)
		})
		return
	}

	ui.Row(c).Fill().Background(p.BgSidebar).Children(func() {
		c.Key("gorca-sidebar-split")
		sp := ui.SplitVertical(c, splitY,
			func() { renderProjectsSection(c, s, snap, cb) },
			func() { renderAgentsSection(c, s, snap, cb) },
		).SplitLimits(ui.SplitLimits{FirstMin: 140, SecondMin: 130}).Fill()
		if sp.Changed() && cb.OnSplitChanged != nil {
			cb.OnSplitChanged()
		}
		theme.VDivider(c, p.BorderSubtle)
	})

	if s.NewWorktreeOpen {
		ui.Modal(c, &s.NewWorktreeOpen, func() {
			ui.Column(c).
				Width(420).
				Padding(18).
				Gap(12).
				Background(p.BgPanel).
				Border(1, p.BorderStrong).
				Radius(10).
				Children(func() {
					ui.Text(c, "New Worktree").FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Text(c, "Worktree / branch name").FontSize(11).TextColor(p.TextSecondary)
						ui.TextInput(c, &s.NewWorktreeName).Placeholder("feat/my-task").FillWidth()
					})
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Text(c, "Base branch (optional)").FontSize(11).TextColor(p.TextSecondary)
						ui.TextInput(c, &s.NewWorktreeBase).Placeholder("main").FillWidth()
					})
					ui.Row(c).Gap(8).Children(func() {
						ui.Box(c).FillWidth()
						if ui.Button(c, "Cancel").Clicked() {
							s.NewWorktreeOpen = false
						}
						if ui.PrimaryButton(c, "Create Worktree").Clicked() {
							if s.NewWorktreeName != "" && cb.OnCreateWorktree != nil {
								cb.OnCreateWorktree(s.NewWorktreeRepo, s.NewWorktreeName, s.NewWorktreeBase)
							}
							s.NewWorktreeName = ""
							s.NewWorktreeOpen = false
						}
					})
				})
		})
	}
}
