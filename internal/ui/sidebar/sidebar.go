package sidebar

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type State struct {
	ProjectsList ui.ListState
	AgentsList   ui.ListState

	AgentSortMode    string // "priority" (default) | "grouped"
	CollapsedParents map[string]bool
	ShowIdleAgents   bool
	NewWorktreeOpen  bool
	NewWorktreeRepo  string
	NewWorktreeName  string
	NewWorktreeBase  string
}

func NewState() *State {
	return &State{
		AgentSortMode:    "priority",
		CollapsedParents: make(map[string]bool),
		ShowIdleAgents:   true,
	}
}

type Callbacks struct {
	Palette           theme.Palette
	TerminalTitle     func(handle string) string
	OnOpenPalette     func()
	OnBrowseProject   func()
	OnSelectWorktree  func(worktreeID string)
	OnCreateWorktree  func(repoID, name, baseBranch string)
	OnArchiveWorktree func(worktreeID string)
	OnRemoveWorktree  func(worktreeID string)
	OnJumpToAgent     func(agent *state.AgentItem)
	OnToggleCollapse  func()
	OnSplitChanged    func()
	OnCycleHostFilter func()
	OnOpenPairing     func()
	OnOpenSettings    func()
}

// Render builds the Herdr-inspired left sidebar on the outer chrome surface:
//   - Top traffic-light strip (macOS) + collapse toggle
//   - "Search or run   ⌘K" command pill
//   - 1:1 resizable split: Spaces (Projects/Worktrees) on top, Agents on bottom
//   - Compact 36px footer: machine/runtime status pill + Pair QR + Settings gear
func Render(c *ui.Context, s *State, snap state.Snapshot, splitY *float32, collapsed bool, cb Callbacks) {
	p := cb.Palette
	if collapsed {
		// Compact icon rail (76px on macOS to clear traffic lights cleanly, 44px elsewhere)
		railW := float32(44)
		topPad := float32(10)
		if runtime.GOOS == "darwin" {
			railW = 72
			topPad = 40
		}
		ui.Column(c).Width(railW).FillHeight().Background(p.BgSidebar).PaddingTop(topPad).PaddingX(8).PaddingBottom(8).Gap(6).Children(func() {
			if railIconBtn(c, "»", p) && cb.OnToggleCollapse != nil {
				cb.OnToggleCollapse()
			}
			if railIconBtn(c, "+", p) && cb.OnBrowseProject != nil {
				cb.OnBrowseProject()
			}
			if railIconBtn(c, "⌘", p) && cb.OnOpenPalette != nil {
				cb.OnOpenPalette()
			}
			ui.Box(c).FillHeight()
			if railIconBtn(c, "⊞", p) && cb.OnOpenPairing != nil {
				cb.OnOpenPairing()
			}
			if railIconBtn(c, "⚙", p) && cb.OnOpenSettings != nil {
				cb.OnOpenSettings()
			}
		})
		return
	}

	ui.Column(c).Fill().Background(p.BgSidebar).Children(func() {
		// 1. Top drag header row (44px): macOS traffic-light clearance on left, collapse button on right
		leftPad := float32(12)
		if runtime.GOOS == "darwin" {
			leftPad = 76
		}
		ui.Row(c).FillWidth().Height(44).PaddingLeft(leftPad).PaddingRight(10).Gap(6).DragWindow().Children(func() {
			ui.Box(c).FillWidth()
			colBtn := ui.ButtonBase(c).Width(26).Height(26).Radius(6)
			if colBtn.Hovered() {
				colBtn.Background(p.BgHover)
			}
			colBtn.Children(func() {
				ui.Row(c).Fill().PaddingX(6).PaddingY(6).Children(func() {
					ui.Icon(c, icons.SidebarLeft).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
				})
			})
			if colBtn.Clicked() && cb.OnToggleCollapse != nil {
				cb.OnToggleCollapse()
			}
		})

		// 2. "Search or run   ⌘K" pill directly under top bar (Herdr signature)
		ui.Box(c).FillWidth().PaddingX(10).PaddingBottom(8).Children(func() {
			searchPill := ui.ButtonBase(c).
				FillWidth().
				Height(30).
				PaddingX(10).
				Radius(7).
				Background(p.BgSurface).
				Border(1, p.BorderSubtle)
			if searchPill.Hovered() {
				searchPill.Background(p.BgSurfaceAlt)
			}
			searchPill.Children(func() {
				ui.Row(c).Fill().Gap(6).Children(func() {
					ui.Icon(c, icons.Search).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, "Search or run…").FontSize(12).TextColor(p.TextMuted).SingleLine().FillWidth()
					ui.Text(c, "⌘K").FontSize(10).FontWeight(600).TextColor(p.TextMuted)
				})
			})
			if searchPill.Clicked() && cb.OnOpenPalette != nil {
				cb.OnOpenPalette()
			}
		})

		// 3. Vertically split Spaces & Agents lists (MinHeight(0) + Grow(1) ensures it never pushes the footer off-screen)
		c.Key("gorca-sidebar-split")
		sp := ui.SplitVertical(c, splitY,
			func() { renderProjectsSection(c, s, snap, cb) },
			func() { renderAgentsSection(c, s, snap, cb) },
		).SplitLimits(ui.SplitLimits{FirstMin: 120, SecondMin: 110}).FillWidth().Grow(1).MinHeight(0).Clip()
		if sp.Changed() && cb.OnSplitChanged != nil {
			cb.OnSplitChanged()
		}

		// 4. Compact 36px footer: host/runtime pill on left, Pair QR + Settings on right
		theme.HDivider(c, p.BorderSubtle)
		renderSidebarFooter(c, snap, p, cb)
	})

	if s.NewWorktreeOpen {
		ui.Modal(c, &s.NewWorktreeOpen, func() {
			ui.Column(c).
				Width(420).
				Padding(18).
				Gap(12).
				Background(p.BgSurface).
				Border(1, p.BorderStrong).
				Radius(10).
				Children(func() {
					ui.Text(c, "New Worktree").FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Text(c, "Branch / worktree name").FontSize(11).TextColor(p.TextSecondary)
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
							if strings.TrimSpace(s.NewWorktreeName) != "" && cb.OnCreateWorktree != nil {
								cb.OnCreateWorktree(s.NewWorktreeRepo, strings.TrimSpace(s.NewWorktreeName), strings.TrimSpace(s.NewWorktreeBase))
							}
							s.NewWorktreeName = ""
							s.NewWorktreeBase = ""
							s.NewWorktreeOpen = false
						}
					})
				})
		})
	}
}

func renderSidebarFooter(c *ui.Context, snap state.Snapshot, p theme.Palette, cb Callbacks) {
	ui.Row(c).FillWidth().Height(36).PaddingX(8).Gap(4).Background(p.BgSidebar).Children(func() {
		dotCol := p.Danger
		hostLabel := "Connecting…"
		if snap.Runtime.Connected {
			dotCol = p.Success
			switch snap.HostFilter {
			case "local":
				hostLabel = "This computer"
			case "ssh":
				hostLabel = "SSH hosts"
			case "wsl":
				hostLabel = "WSL distros"
			default:
				hostLabel = "This computer"
			}
			if snap.Runtime.BindMode == "paired" {
				hostLabel = snap.Runtime.BindHost
			}
		} else if snap.Runtime.LastError != "" {
			hostLabel = "orcad offline"
		}

		hostBtn := ui.ButtonBase(c).PaddingX(7).PaddingY(4).Radius(6)
		if hostBtn.Hovered() {
			hostBtn.Background(p.BgHover)
		}
		hostBtn.Children(func() {
			ui.Row(c).Gap(6).Children(func() {
				ui.Box(c).Width(7).Height(7).Radius(4).Background(dotCol)
				ui.Text(c, hostLabel).FontSize(11).FontWeight(500).TextColor(p.TextSecondary).SingleLine()
				if snap.Runtime.Connected {
					ui.Text(c, "▾").FontSize(10).TextColor(p.TextMuted)
				}
			})
		})
		if hostBtn.Clicked() {
			if !snap.Runtime.Connected && cb.OnOpenSettings != nil {
				cb.OnOpenSettings()
			} else if cb.OnCycleHostFilter != nil {
				cb.OnCycleHostFilter()
			}
		}

		ui.Box(c).FillWidth()

		// Mobile Pair QR icon button
		pairBtn := ui.ButtonBase(c).PaddingX(6).PaddingY(5).Radius(6)
		if pairBtn.Hovered() {
			pairBtn.Background(p.BgHover)
		}
		pairBtn.Children(func() {
			ui.Row(c).Gap(4).Children(func() {
				ui.Icon(c, icons.Desktop).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
				if snap.Runtime.PairedMobiles > 0 {
					ui.Text(c, fmt.Sprintf("%d", snap.Runtime.PairedMobiles)).FontSize(10.5).TextColor(p.TextMuted)
				}
			})
		})
		if pairBtn.Clicked() && cb.OnOpenPairing != nil {
			cb.OnOpenPairing()
		}

		// Settings gear icon button
		gearBtn := ui.ButtonBase(c).PaddingX(6).PaddingY(5).Radius(6)
		if gearBtn.Hovered() {
			gearBtn.Background(p.BgHover)
		}
		gearBtn.Children(func() {
			ui.Icon(c, icons.Gear).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
		})
		if gearBtn.Clicked() && cb.OnOpenSettings != nil {
			cb.OnOpenSettings()
		}
	})
}

func railIconBtn(c *ui.Context, glyph string, p theme.Palette) bool {
	b := ui.ButtonBase(c).FillWidth().Height(28).Radius(6)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Row(c).Fill().PaddingX(6).PaddingY(4).Children(func() {
			ui.Box(c).FillWidth()
			ui.Text(c, glyph).FontSize(13).TextColor(p.TextSecondary)
			ui.Box(c).FillWidth()
		})
	})
	return b.Clicked()
}
