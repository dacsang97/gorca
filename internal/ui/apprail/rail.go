package apprail

import (
	"fmt"
	"runtime"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	RailWidth          = float32(40)
	SectionWorkspaces  = "workspaces"
	SectionAutomations = "automations"
	SectionBots        = "bots"
	SectionSettings    = "settings"
)

// Props configures the rail. It follows the function fields that say what to show; nil is false, or none.
type Props struct {
	ActiveSection                     func() string
	ActivityActive, ActivityAttention func() bool
	OnSelectActivity                  func()
	SidebarCollapsed                  func() bool
	AutomationsAttention              func() bool
	PairedMobiles                     func() int
	Palette                           theme.Palette
	OnSelectWorkspaces                func()
	OnSelectAutomations               func()
	OnOpenPairing                     func()
	OnOpenSettings                    func()
	ShowBots, BotsAttention           func() bool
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
func Render(props Props) {
	p := props.Palette
	on := func(section string) func() bool {
		return func() bool {
			active := props.ActiveSection()
			return active == section || active == "" && section == SectionWorkspaces
		}
	}
	workspaces := on(SectionWorkspaces)
	projects := func() bool { return workspaces() && !rx.On(props.ActivityActive) }
	paired := func() int {
		if props.PairedMobiles == nil {
			return 0
		}
		return props.PairedMobiles()
	}

	ui.Column().Style(s.Width(RailWidth), s.Height(s.Fill), s.NoShrink(true), s.Background(p.BgSidebar)).Children(func() {
		if runtime.GOOS == "darwin" {
			ui.Box().Style(s.Width(s.Fill), s.Height(theme.HeaderH), s.NoShrink(true)).DragWindow()
		}

		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Height(s.Fill), s.Padding(0, 0, 8, 0), s.Align(s.Center)).Children(func() {
				if runtime.GOOS != "darwin" {
					ui.Box().Style(s.Width(s.Fill), s.Height(8), s.NoShrink(true)).DragWindow()
				}

				ui.Column().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					// The brand mark heads the rail, the one strip every page shows.
					if logo := icons.BrandLogo(); logo != nil {
						// As large as the highlight of the buttons below it.
						ui.Image(func() ui.ImageSource { return logo }).Style(s.Width(theme.ControlMD), s.Height(theme.ControlMD), s.NoShrink(true)).Label("GOrca").DragWindow()
					}
					railButton(p, icons.RailLayers, button{title: "Workspaces", active: projects, onClick: props.OnSelectWorkspaces, tooltip: func() string {
						switch {
						case !projects():
							return "Workspaces"
						case rx.On(props.SidebarCollapsed):
							return "Workspaces · Expand sidebar (⌘B)"
						default:
							return "Workspaces · Fold sidebar (⌘B)"
						}
					}})
					railButton(p, icons.RailBell, button{
						title: "Activity", onClick: props.OnSelectActivity,
						active: func() bool { return workspaces() && rx.On(props.ActivityActive) },
						dot:    props.ActivityAttention, dotColor: p.Warning,
						tooltip: either(props.ActivityAttention, "Activity · Needs attention", "Activity"),
					})
					railButton(p, icons.RailCalendarClock, button{
						title: "Automations", onClick: props.OnSelectAutomations,
						active: on(SectionAutomations), dot: props.AutomationsAttention, dotColor: p.Warning,
						tooltip: either(props.AutomationsAttention, "Scheduled Automations · Run needs attention", "Scheduled Automations"),
					})
					ui.Show(func() bool { return rx.On(props.ShowBots) }, func() {
						railButton(p, icons.Bot, button{
							title: "Bots", box: theme.ControlMD, onClick: props.OnSelectBots,
							active: on(SectionBots), dot: props.BotsAttention, dotColor: p.Warning,
							tooltip: either(props.BotsAttention, "Bots · A bot needs you", "Bots"),
						})
					})
				})

				ui.Box().Style(s.Grow(1), s.Width(s.Fill))

				ui.Column().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					railButton(p, icons.RailSmartphone, button{
						title: "Pair Orca Mobile", onClick: props.OnOpenPairing,
						dot: func() bool { return paired() > 0 }, dotColor: p.Success, tooltip: func() string {
							if n := paired(); n > 0 {
								return fmt.Sprintf("Pair Orca Mobile App (QR) · %d paired", n)
							}
							return "Pair Orca Mobile App (QR)"
						},
					})
					railButton(p, icons.RailGear, button{
						title: "Open Settings", onClick: props.OnOpenSettings,
						active: on(SectionSettings), tooltip: rx.Const("Settings (⌘,)"),
					})
				})
			})
			ui.Show(workspaces, func() { theme.VDivider(p.BorderSubtle) })
		})
	})
}

// button is one icon of the rail. Its functions are followed.
type button struct {
	title    string
	tooltip  func() string
	box      float32 // theme.ControlSM when 0
	active   func() bool
	dot      func() bool
	dotColor s.Color
	onClick  func()
}

func railButton(p theme.Palette, icon *ui.SVG, b button) {
	if b.box == 0 {
		b.box = theme.ControlSM
	}
	el := uikit.ActionIcon(icon, p, uikit.ActionIconProps{
		BoxSize: b.box, GlyphSize: 15, Title: b.title, TooltipRight: true, Active: b.active,
		Dot: func() s.Color {
			if rx.On(b.dot) {
				return b.dotColor
			}
			return s.Color{}
		},
	}).Tooltip(b.tooltip)
	if b.onClick != nil {
		el.OnClick(b.onClick)
	}
}

func either(cond func() bool, yes, no string) func() string {
	return func() string {
		if rx.On(cond) {
			return yes
		}
		return no
	}
}
