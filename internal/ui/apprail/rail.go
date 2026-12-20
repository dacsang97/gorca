package apprail

import (
	"fmt"
	"runtime"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

const (
	RailWidth          = float32(40)
	SectionWorkspaces  = "workspaces"
	SectionAutomations = "automations"
	SectionBots        = "bots"
	SectionSettings    = "settings"
)

type Props struct {
	ActiveSection                     string
	ActivityActive, ActivityAttention bool
	OnSelectActivity                  func()
	SidebarCollapsed                  bool
	AutomationsAttention              bool
	PairedMobiles                     int
	Palette                           theme.Palette
	OnSelectWorkspaces                func()
	OnSelectAutomations               func()
	OnOpenPairing                     func()
	OnOpenSettings                    func()
	ShowBots, BotsAttention           bool
	OnSelectBots                      func()
}

// HandleWorkspacesClick computes the next section and `SidebarCollapsed` state when the user clicks
// the Workspaces rail icon:
// - If already on `workspaces`, clicking toggles `SidebarCollapsed`.
// - If returning from `automations` (or another page), clicking switches to `workspaces` while preserving `SidebarCollapsed`.
func HandleWorkspacesClick(activeSection string, sidebarCollapsed bool) (nextSection string, nextSidebarCollapsed bool) {
	if activeSection == "" || activeSection == SectionWorkspaces {
		return SectionWorkspaces, !sidebarCollapsed
	}
	return SectionWorkspaces, sidebarCollapsed
}

// HandleAutomationsClick switches to `automations` without mutating the user's saved `SidebarCollapsed` state.
func HandleAutomationsClick(sidebarCollapsed bool) (nextSection string, nextSidebarCollapsed bool) {
	return SectionAutomations, sidebarCollapsed
}

// Render builds Orca's 40px Left App Rail at x = 0:
//   - On macOS (`darwin`), spans a borderless `theme.HeaderH` window-drag band across the top so the
//     Workspaces' 1px right rail divider starts below the traffic-light buttons.
//   - Top section: `Workspaces` and `Automations` (with attention status dot on failed/blocked runs).
//   - Bottom section: `Pair Orca Mobile` QR and `Open Settings`.
func Render(c *ui.Context, props Props) {
	p := props.Palette
	active := props.ActiveSection
	if active == "" {
		active = SectionWorkspaces
	}

	ui.Column(c).Width(RailWidth).FillHeight().Shrink(0).Background(p.BgSidebar).Children(func() {
		if runtime.GOOS == "darwin" {
			ui.Box(c).FillWidth().Height(theme.HeaderH).Shrink(0).DragWindow()
		}

		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Grow(1).FillHeight().PaddingBottom(8).AlignItems(ui.Center).Children(func() {
				if runtime.GOOS != "darwin" {
					ui.Box(c).FillWidth().Height(8).Shrink(0).DragWindow()
				}

				ui.Column(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					// The brand mark heads the rail, the one strip every page shows.
					if logo := icons.BrandLogo(); logo != nil {
						// As large as the highlight of the buttons below it.
						ui.Image(c, logo).Size(theme.ControlMD, theme.ControlMD).Shrink(0).Label("GOrca").DragWindow()
					}
					wsTip := "Workspaces"
					if active == SectionWorkspaces && !props.ActivityActive {
						if props.SidebarCollapsed {
							wsTip = "Workspaces · Expand sidebar (⌘B)"
						} else {
							wsTip = "Workspaces · Fold sidebar (⌘B)"
						}
					}
					if uikit.ActionIcon(c.Key("rail-workspaces"), icons.RailLayers, p, uikit.ActionIconProps{
						BoxSize:      theme.ControlSM,
						GlyphSize:    15,
						Title:        "Workspaces",
						Tooltip:      wsTip,
						TooltipRight: true,
						Active:       active == SectionWorkspaces && !props.ActivityActive,
					}).Clicked() && props.OnSelectWorkspaces != nil {
						props.OnSelectWorkspaces()
					}

					activity := uikit.ActionIconProps{BoxSize: theme.ControlSM, GlyphSize: 15, Title: "Activity", TooltipRight: true, Active: props.ActivityActive && active == SectionWorkspaces}
					if props.ActivityAttention {
						activity.Dot = p.Warning
						activity.Tooltip = "Activity · Needs attention"
					}
					if uikit.ActionIcon(c.Key("rail-activity"), icons.RailBell, p, activity).Clicked() && props.OnSelectActivity != nil {
						props.OnSelectActivity()
					}
					autoProps := uikit.ActionIconProps{
						BoxSize:      theme.ControlSM,
						GlyphSize:    15,
						Title:        "Automations",
						Tooltip:      "Scheduled Automations",
						TooltipRight: true,
						Active:       active == SectionAutomations,
					}
					if props.AutomationsAttention {
						autoProps.Dot = p.Warning
						autoProps.Tooltip = "Scheduled Automations · Run needs attention"
					}
					if uikit.ActionIcon(c.Key("rail-automations"), icons.RailCalendarClock, p, autoProps).Clicked() && props.OnSelectAutomations != nil {
						props.OnSelectAutomations()
					}

					if props.ShowBots {
						botProps := uikit.ActionIconProps{
							BoxSize:      theme.ControlMD,
							GlyphSize:    15,
							Title:        "Bots",
							Tooltip:      "Bots",
							TooltipRight: true,
							Active:       active == SectionBots,
						}
						if props.BotsAttention {
							botProps.Dot = p.Warning
							botProps.Tooltip = "Bots · A bot needs you"
						}
						if uikit.ActionIcon(c.Key("rail-bots"), icons.Bot, p, botProps).Clicked() && props.OnSelectBots != nil {
							props.OnSelectBots()
						}
					}
				})

				ui.Box(c).Grow(1).FillWidth()

				ui.Column(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					pairProps := uikit.ActionIconProps{
						BoxSize:      theme.ControlSM,
						GlyphSize:    15,
						Title:        "Pair Orca Mobile",
						Tooltip:      "Pair Orca Mobile App (QR)",
						TooltipRight: true,
					}
					if props.PairedMobiles > 0 {
						pairProps.Dot = p.Success
						pairProps.Tooltip = fmt.Sprintf("Pair Orca Mobile App (QR) · %d paired", props.PairedMobiles)
					}
					if uikit.ActionIcon(c.Key("rail-pairing"), icons.RailSmartphone, p, pairProps).Clicked() && props.OnOpenPairing != nil {
						props.OnOpenPairing()
					}
					if uikit.ActionIcon(c.Key("rail-settings"), icons.RailGear, p, uikit.ActionIconProps{
						BoxSize:      theme.ControlSM,
						GlyphSize:    15,
						Title:        "Open Settings",
						Active:       active == SectionSettings,
						Tooltip:      "Settings (⌘,)",
						TooltipRight: true,
					}).Clicked() && props.OnOpenSettings != nil {
						props.OnOpenSettings()
					}
				})
			})
			if active == SectionWorkspaces {
				theme.VDivider(c, p.BorderSubtle)
			}
		})
	})
}
