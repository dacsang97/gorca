package sidebar

import (
	"path/filepath"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type State struct {
	ProjectsList ui.ListState
	AgentsList   ui.ListState

	AgentSortMode     string // "priority" (default) | "grouped"
	CollapsedParents  map[string]bool
	collapsedProjects map[string]bool
	collapsedStatuses map[state.Urgency]bool
	pinnedAgents      map[string]bool
	machineFilter     string
	ShowIdleAgents    bool
	newSpaceOpen      bool
	newSpaceProject   state.Project
	newSpaceName      string
	newSpaceBase      string
	newSpaceGit       bool
}

func NewState() *State {
	return &State{
		AgentSortMode:    "priority",
		CollapsedParents: make(map[string]bool),
		ShowIdleAgents:   true,
	}
}

// OpenNewSpace opens a fresh form, defaulting to the shared project directory.
func (s *State) OpenNewSpace(project state.Project) {
	s.CloseNewSpace()
	s.newSpaceProject = project
	s.newSpaceOpen = true
}

// CloseNewSpace discards the form when switching projects or execution hosts.
func (s *State) CloseNewSpace() {
	s.newSpaceOpen = false
	s.newSpaceProject = state.Project{}
	s.newSpaceName = ""
	s.newSpaceBase = ""
	s.newSpaceGit = false
}

type Callbacks struct {
	Palette           theme.Palette
	TerminalTitle     func(handle string) string
	OnOpenPalette     func()
	OnBrowseProject   func()
	OnSelectWorktree  func(worktreeID string)
	OnCreateSpace     func(repoID, name, baseBranch string, gitWorktree bool)
	OnArchiveWorktree func(worktreeID string)
	OnRemoveWorktree  func(worktreeID string)
	OnJumpToAgent     func(agent *state.AgentItem)
	OnSetAgentUnread  func(agent *state.AgentItem, unread bool)
	OnToggleCollapse  func()
	OnSplitChanged    func()
	OnOpenPairing     func()
	OnOpenSettings    func()
	OnOpenMachines    func(add bool)

	// Active agent identity for the currently focused pane/tab on the active machine.
	ActiveTerminalHandle string
	ActiveSessionID      string
	ActiveAgentID        string

	Machines             []MachineCatalog
	OnSelectMachineSpace func(machineID string, space state.Worktree)
	OnOpenMachineProject func(machineID string, project state.Project)
	OnConnectMachine     func(machineID string)
}

// Render builds GOrca's Herdr × Lobe left chrome sidebar:
//   - Unified 46px top window-drag bar (aligned 1:1 with workspace tabstrip)
//   - "Search or run…  ⌘K" command trigger pill
//   - Resizable vertical split: Spaces (with monogram avatars) & Agents (by urgency or space)
//   - Compact 36px footer: machine/runtime selector + Pair Mobile QR + Settings
func Render(c *ui.Context, s *State, snap state.Snapshot, splitY *float32, collapsed bool, cb Callbacks) {
	p := cb.Palette
	if collapsed {
		renderCollapsedRail(c, snap, p, cb)
		renderNewSpaceDialog(c, s, cb)
		return
	}
	filtered := cb
	filteredAgents := snap
	if s.machineFilter != "" {
		for _, machine := range cb.Machines {
			if machine.key() == s.machineFilter && machineFilterAvailable(machine) {
				filtered.Machines = []MachineCatalog{machine}
				break
			}
		}
	}
	if len(filtered.Machines) > 0 {
		filteredAgents.Agents = mergeMachineAgents(filtered.Machines)
	}

	ui.Column(c).Fill().MinWidth(0).Clip().Background(p.BgSidebar).Children(func() {
		// 1. Unified 46px top drag bar (clears macOS traffic lights cleanly)
		leftPad := float32(12)
		if runtime.GOOS == "darwin" {
			leftPad = 76
		}
		ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(leftPad).PaddingRight(8).
			Gap(8).AlignItems(ui.Center).Shrink(0).DragWindow().Children(func() {
			if runtime.GOOS != "darwin" {
				if logo := icons.BrandLogo(); logo != nil {
					ui.Image(c, logo).Size(18, 18).Shrink(0)
				}
				ui.Text(c, "GOrca").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Shrink(0)
			}
			ui.Box(c).Grow(1).MinWidth(0)
			if uikit.ActionIcon(c, icons.PanelLeftClose, p, uikit.ActionIconProps{
				BoxSize:   26,
				GlyphSize: 15,
				Title:     "Toggle sidebar",
				Tooltip:   "Fold sidebar (⌘B)",
			}).Clicked() && cb.OnToggleCollapse != nil {
				cb.OnToggleCollapse()
			}
		})

		// 2. "Search or run…  ⌘K" command pill
		ui.Box(c).FillWidth().PaddingX(10).PaddingBottom(6).Shrink(0).Children(func() {
			var logo ui.ImageSource
			if runtime.GOOS == "darwin" {
				logo = icons.BrandLogo()
			}
			if uikit.SearchTrigger(c, "Search or run…", "mod+k", logo, p).Clicked() && cb.OnOpenPalette != nil {
				cb.OnOpenPalette()
			}
		})

		// 3. Vertically split Spaces & Agents lists
		c.Key("gorca-sidebar-split")
		sp := p.PaneSplit(c, ui.SplitVertical, splitY,
			func() { renderProjectsSection(c, s, snap, filtered) },
			func() { renderAgentsSection(c, s, filteredAgents, cb) },
		).SplitLimits(ui.SplitLimits{FirstMin: 120, SecondMin: 110}).FillWidth().Grow(1).MinHeight(0).Clip()
		if sp.Changed() && cb.OnSplitChanged != nil {
			cb.OnSplitChanged()
		}

		// 4. Compact 36px footer
		theme.HDivider(c, p.BorderSubtle)
		renderSidebarFooter(c, s, snap, p, cb)
	})

	renderNewSpaceDialog(c, s, cb)
}

func mergeMachineAgents(machines []MachineCatalog) []*state.AgentItem {
	var roots []*state.AgentItem
	combined := false
	for _, machine := range machines {
		if len(machine.Agents) == 0 || (!machine.Active && machine.Status != "") {
			continue
		}
		if len(roots) == 0 {
			roots = machine.Agents
			continue
		}
		if !combined {
			roots = append([]*state.AgentItem(nil), roots...)
			combined = true
		}
		roots = append(roots, machine.Agents...)
	}
	if combined {
		state.SortAgents(roots)
	}
	return roots
}

func renderNewSpaceDialog(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	name := strings.TrimSpace(s.newSpaceName)
	gitProject := s.newSpaceProject.Kind == "git"
	height := float32(214)
	if gitProject {
		height = 300
		if s.newSpaceGit {
			height = 376
		}
	}
	if uikit.Modal(c, &s.newSpaceOpen, p, uikit.ModalProps{
		Title:      "New Space",
		Subtitle:   "Create a separate session in this project.",
		Width:      420,
		Height:     height,
		OkText:     "Create Space",
		OkDisabled: name == "",
		OnClose:    s.CloseNewSpace,
	}, func() {
		uikit.Field(c, "Name", "", "", p, func() {
			uikit.Input(c, &s.newSpaceName, p, uikit.InputProps{
				Label:       "Space name",
				Placeholder: "My space",
			})
		})
		if gitProject {
			uikit.Field(c, "Directory", "Spaces share the project folder by default.", "", p, func() {
				uikit.Checkbox(c, &s.newSpaceGit, "Create a Git worktree instead", false, p)
			})
			if s.newSpaceGit {
				uikit.Field(c, "Base branch (optional)", "Leave blank to use the current checkout.", "", p, func() {
					uikit.Input(c, &s.newSpaceBase, p, uikit.InputProps{
						Label:       "Base branch",
						Placeholder: "main",
					})
				})
			}
		}
	}) {
		repoID := s.newSpaceProject.ID
		gitWorktree := gitProject && s.newSpaceGit
		base := ""
		if gitWorktree {
			base = strings.TrimSpace(s.newSpaceBase)
		}
		s.CloseNewSpace()
		if cb.OnCreateSpace != nil {
			cb.OnCreateSpace(repoID, name, base, gitWorktree)
		}
	}
}

func renderCollapsedRail(c *ui.Context, snap state.Snapshot, p theme.Palette, cb Callbacks) {
	railW := float32(48)
	topPad := float32(10)
	if runtime.GOOS == "darwin" {
		railW = 72
		topPad = theme.HeaderH
	}

	ui.Column(c).Width(railW).FillHeight().Shrink(0).Background(p.BgSidebar).
		PaddingTop(topPad).PaddingX(6).PaddingBottom(8).Gap(4).AlignItems(ui.Center).Children(func() {
		if uikit.ActionIcon(c, icons.PanelLeftOpen, p, uikit.ActionIconProps{
			BoxSize:      30,
			GlyphSize:    15,
			Title:        "Expand sidebar",
			Tooltip:      "Expand sidebar (⌘B)",
			TooltipRight: true,
		}).Clicked() && cb.OnToggleCollapse != nil {
			cb.OnToggleCollapse()
		}
		if uikit.ActionIcon(c, icons.Search, p, uikit.ActionIconProps{
			BoxSize:      30,
			GlyphSize:    15,
			Title:        "Command Palette",
			Tooltip:      "Search or run (⌘K)",
			TooltipRight: true,
		}).Clicked() && cb.OnOpenPalette != nil {
			cb.OnOpenPalette()
		}
		if uikit.ActionIcon(c, icons.Plus, p, uikit.ActionIconProps{
			BoxSize:      30,
			GlyphSize:    15,
			Title:        "Open Project Folder",
			Tooltip:      "Open project folder (⌘O)",
			TooltipRight: true,
		}).Clicked() && cb.OnBrowseProject != nil {
			cb.OnBrowseProject()
		}

		// Compact Space quick-jump avatars (Herdr rail style)
		rows := buildProjectRows(snap)
		shown := 0
		if len(rows) > 0 {
			ui.Box(c).Width(24).Height(1).Margin(3, 0).Background(p.BorderSubtle)
		}
		for _, r := range rows {
			if r.isHeader || r.isNestedWT || r.worktree.ID == "" {
				continue
			}
			if shown >= 7 {
				break
			}
			shown++
			wt := r.worktree
			title := wt.Name
			if r.project.Name != "" {
				title = r.project.Name
			} else if title == "" && wt.Path != "" {
				title = filepath.Base(wt.Path)
			}
			c.Key("rail-wt:" + wt.ID)
			btn := ui.ButtonBase(c).Size(32, 30).Radius(theme.RadiusSM).
				AlignItems(ui.Center).Justify(ui.Center).
				Label(title).Description(title).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
			ui.TooltipBase(c, btn, func(tipEl ui.Element) {
				tipEl.AttachTo(btn, ui.AnchorEnd, ui.AnchorStart).MarginStart(6).
					Padding(4, 8).Radius(theme.RadiusSM).
					Background(p.BgElevated).TextColor(p.TextPrimary)
				p.Elevate(tipEl, theme.ElevationTooltip)
				tipEl.Children(func() {
					ui.Text(c, title).FontSize(theme.FontXS + 0.5).TextColor(p.TextPrimary).SingleLine()
				})
			})
			if wt.Active {
				btn.Background(p.BgActive)
			} else if btn.Hovered() || btn.Focused() {
				btn.Background(p.BgHover)
			}
			btn.Children(func() {
				uikit.SpaceAvatar(c, title, r.colorIdx, 18)
				switch {
				case wt.RolledUrgency == state.UrgencyBlocked, wt.RolledUrgency == state.UrgencyWorking:
					ui.Box(c).Absolute().Top(3).Right(3).Size(6, 6).
						Radius(theme.RadiusPill).Background(p.UrgencyColor(wt.RolledUrgency))
				case wt.RolledUnread:
					ui.Box(c).Absolute().Top(3).Right(3).Size(6, 6).
						Radius(theme.RadiusPill).Background(p.Warning)
				}
			})
			if btn.Clicked() && cb.OnSelectWorktree != nil {
				cb.OnSelectWorktree(wt.ID)
			}
		}

		ui.Box(c).FillHeight()

		if uikit.ActionIcon(c, icons.QrCode, p, uikit.ActionIconProps{
			BoxSize:      30,
			GlyphSize:    15,
			Title:        "Pair Orca Mobile",
			BadgeCount:   snap.Runtime.PairedMobiles,
			TooltipRight: true,
		}).Clicked() && cb.OnOpenPairing != nil {
			cb.OnOpenPairing()
		}
		if uikit.ActionIcon(c, icons.Gear, p, uikit.ActionIconProps{
			BoxSize:      30,
			GlyphSize:    15,
			Title:        "Open Settings",
			Tooltip:      "Settings (⌘,)",
			TooltipRight: true,
		}).Clicked() && cb.OnOpenSettings != nil {
			cb.OnOpenSettings()
		}
	})
}

func machineFilterAvailable(m MachineCatalog) bool {
	return m.ID == "" || m.Active || m.Status == ""
}

// trailingCheck draws a menu item's label with its check mark after it, at
// the row's end. Checked would reserve a mark column before every item's
// icon, crowding the start of each row.
func trailingCheck(label string, on bool) func(ui.MenuItemContent) {
	return func(x ui.MenuItemContent) {
		ui.Row(x.Context).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(x.Context, label).SingleLine().Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
			if on {
				ui.Icon(x.Context, icons.Check).Size(14, 14).TextColor(x.Text).Shrink(0)
			}
		})
	}
}

func machineMenuIcon(svg *ui.SVG) ui.MenuIcon {
	icon, err := mygo.NewMenuIconSVG(svg, true)
	if err != nil {
		panic(err)
	}
	return icon
}

var (
	menuAllMachines    = machineMenuIcon(icons.Layers)
	menuThisMachine    = machineMenuIcon(icons.Desktop)
	menuRemoteMachine  = machineMenuIcon(icons.Server)
	menuAddMachine     = machineMenuIcon(icons.Plus)
	menuManageMachines = machineMenuIcon(icons.Gear)
)

func renderSidebarFooter(c *ui.Context, s *State, snap state.Snapshot, p theme.Palette, cb Callbacks) {
	hostLabel := "All machines"
	var selected MachineCatalog
	for _, machine := range cb.Machines {
		if machine.key() == s.machineFilter && machineFilterAvailable(machine) {
			hostLabel = machine.Name
			selected = machine
			break
		}
	}
	hasMenu := len(cb.Machines) > 0 || cb.OnOpenMachines != nil
	ui.Row(c).FillWidth().Height(theme.FooterH).PaddingX(8).Gap(4).
		AlignItems(ui.Center).Shrink(0).Background(p.BgSidebar).Children(func() {
		dotCol := p.Danger
		hostIcon := icons.Desktop
		if snap.Runtime.Connected {
			dotCol = p.Success
			if selected.ID != "" {
				hostIcon = icons.Server
			}
		}

		hostBtn := ui.ButtonBase(c).Height(28).PaddingX(8).Radius(theme.RadiusSM).
			Grow(1).Shrink(1).MinWidth(0).
			AlignItems(ui.Center).Label("Filter spaces by machine: " + hostLabel).Tooltip("Filter spaces by machine").
			Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
		if hostBtn.Hovered() || hostBtn.Focused() {
			hostBtn.Background(p.BgHover)
		}
		hostBtn.Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Shrink(0).Background(dotCol)
				ui.Icon(c, hostIcon).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
				// The label takes the room left so the caret sits at the button's end.
				ui.Text(c, hostLabel).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).
					TextColor(p.TextSecondary).SingleLine().Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
				if hasMenu {
					ui.Icon(c, icons.ChevronDown).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
				}
			})
		})
		if hasMenu {
			hostBtn.PopoverMenuButton(func(m *ui.Menu) {
				if m.Item("All machines").Icon(menuAllMachines).Content(trailingCheck("All machines", selected.Name == "")).Chosen() {
					s.machineFilter = ""
				}
				for _, machine := range cb.Machines {
					if !machineFilterAvailable(machine) {
						continue
					}
					icon := menuThisMachine
					if machine.ID != "" {
						icon = menuRemoteMachine
					}
					if m.Item(machine.Name).ID(machine.key()).Icon(icon).Content(trailingCheck(machine.Name, machine.key() == s.machineFilter)).Chosen() {
						s.machineFilter = machine.key()
					}
				}
				if cb.OnOpenMachines != nil {
					m.Separator()
					if m.Item("Add machine").Icon(menuAddMachine).Chosen() {
						cb.OnOpenMachines(true)
					}
					if m.Item("Manage machines").Icon(menuManageMachines).Chosen() {
						cb.OnOpenMachines(false)
					}
				}
			})
		} else if !snap.Runtime.Connected && hostBtn.Clicked() && cb.OnOpenSettings != nil {
			cb.OnOpenSettings()
		}

		if uikit.ActionIcon(c, icons.QrCode, p, uikit.ActionIconProps{
			BoxSize:    28,
			GlyphSize:  14,
			Title:      "Pair Orca Mobile",
			BadgeCount: snap.Runtime.PairedMobiles,
		}).Clicked() && cb.OnOpenPairing != nil {
			cb.OnOpenPairing()
		}

		if uikit.ActionIcon(c, icons.Gear, p, uikit.ActionIconProps{
			BoxSize:   28,
			GlyphSize: 14,
			Title:     "Open Settings",
			Tooltip:   "Settings (⌘,)",
		}).Clicked() && cb.OnOpenSettings != nil {
			cb.OnOpenSettings()
		}
	})
}
