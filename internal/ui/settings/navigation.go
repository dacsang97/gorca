package settings

import (
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

const settingsColumnWidth = 680

type page struct {
	title, description, topics string
	icon                       *ui.SVG
}

var pages = [...]page{
	TabAppearance:   {"Appearance", "Choose how GOrca looks and how large text appears.", "theme color mode system light dark typography font size terminal editor diff", icons.Paintbrush},
	TabIntegrations: {"Integrations", "Connect coding agents on this computer to GOrca.", "orchestrator orchestration skill workers coordinator agent hooks activity titles codex claude code opencode gemini pi omp oh my pi approval repair", icons.Sparkles},
	TabHosts:        {"Machines", "Manage saved connections and who can access this computer.", "remote hosts add machine orca link share this machine copy pair revoke access remove ssh wsl retry", icons.Desktop},
	TabKeybindings:  {"Shortcuts", "See the keys for common workspace and terminal actions.", "keyboard keybindings hotkeys command palette quick open find search split close save", icons.Keyboard},
	TabRuntime:      {"Runtime", "Check the Orca connection and configure networking.", "server process diagnostics profile path tailscale tailnet network lan loopback bind listening hostname permissions accessibility screen recording tcc macos privacy", icons.Server},
	TabProfiles:     {"Profiles", "Switch GOrca profiles or preview an import from Orca.", "account workspace credentials migration re-import", icons.Layers},
	TabDeveloper:    {"Developer", "Debugging tools for GOrca and the coding agents that fix it.", "developer mode debug debugging gorca-debug skill orca debug logs log agent claude codex remote paired", icons.Hammer},
	TabUpdates:      {"Updates", "Updates on this computer keep your terminal sessions open.", "check for updates upgrade release version app desktop software orcad core orca web shell runtime helpers install download repair restart", icons.Refresh},
	TabExperimental: {"Experimental", "Opt in to features that are still being tested.", "threads sidebar history osc 7577 program resume terminal recovery restart pi", icons.Sparkles},
	TabAgents:       {"Agents", "Choose how agents open, and see which agent CLIs this computer has.", "agent cli detect detected installed install available refresh path default open as chat terminal surface claude code codex antigravity agy pi omp oh my pi opencode gemini copilot cursor aider amp docs", icons.Bot},
}

var navGroups = [...]struct {
	title string
	tabs  []Tab
}{
	{"Connections", []Tab{TabRuntime, TabHosts}},
	{"Workspace", []Tab{TabAppearance, TabKeybindings}},
	{"Setup", []Tab{TabAgents, TabIntegrations, TabProfiles, TabUpdates, TabExperimental}},
	{"Advanced", []Tab{TabDeveloper}},
}

// Render draws the grouped Settings sidebar and scrollable page body.
func Render(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	titleBarH := c.TitleBar().Height
	ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
		nav := ui.Column(c).Width(190).Shrink(0).FillHeight()
		if !c.Vibrancy() {
			nav.Background(p.BgChrome)
		}
		nav.Children(func() {
			ui.Box(c).Height(max(titleBarH, theme.Space3)).FillWidth().Shrink(0).DragWindow()
			settingsNav(c, s, rt, p)
		})
		theme.VDivider(c, p.Border)
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Background(p.BgPanel).Children(func() {
			if titleBarH > 0 {
				ui.Box(c).Height(max(titleBarH-theme.Space4, theme.Space4)).FillWidth().Shrink(0).DragWindow()
			}
			pg := pages[s.ActiveTab]
			if s.ActiveTab != TabUpdates {
				s.ConfirmForcePID = 0
			}
			ui.Scroll(c.Key(pg.title)).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().MaxWidth(settingsColumnWidth).Padding(theme.Space5, theme.Space6, theme.Space7, theme.Space6).Gap(theme.Space5).Children(func() {
					ui.Column(c).FillWidth().Gap(theme.Space1).Children(func() {
						ui.Text(c, pg.title).FontSize(theme.FontXL).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
						ui.Text(c, pg.description).FontSize(theme.FontBase).TextColor(p.TextSecondary).Wrap()
					})
					if rt.SafeStorageWarn {
						uikit.Alert(c, "Sign in again to restore saved tokens", p, uikit.AlertProps{
							Tone: uikit.ToneWarning, Description: "GOrca cannot read some tokens sealed by Electron Orca.", OnDismiss: cb.OnDismissSafeStg,
						})
					}
					switch s.ActiveTab {
					case TabAppearance:
						appearancePage(c, s, p, cb.OnChangeTheme, cb.OnChangeFontSize, cb.OnChangeShowAppRail)
					case TabAgents:
						agentsPage(c, s, rt, p, cb)
					case TabIntegrations:
						integrationsPage(c, s, rt, p, cb)
					case TabHosts:
						machinesPage(c, s, rt, p, cb)
						inboundAccess(c, s, p, cb.OnInboundAccess)
					case TabKeybindings:
						keyboardPage(c, p)
					case TabRuntime:
						runtimePage(c, s, rt, p, cb)
					case TabProfiles:
						profilesPage(c, p, cb)
					case TabUpdates:
						updatesPage(c, s, rt, p, cb)
					case TabDeveloper:
						developerPage(c, s, rt, p, cb)
					case TabExperimental:
						experimentalPage(c, s, rt, p, cb.OnChangeExperimentalThreads)
					}
				})
			})
		})
	})
}

func settingsNav(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette) {
	ui.Column(c).Fill().MinHeight(0).Padding(theme.Space2, theme.Space3).Gap(theme.Space3).Children(func() {
		ui.Text(c, "Settings").FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
		search := uikit.Input(c.Key("settings-search"), &s.search, p, uikit.InputProps{
			Label: "Search Settings", Placeholder: "Search Settings", Prefix: icons.Search, Clearable: true,
		})
		if search.Shortcut(0, ui.KeyEscape) && s.search != "" {
			s.search = ""
		}
		words := strings.Fields(strings.ToLower(s.search))
		selectPage := func(tab Tab) {
			s.ActiveTab, s.search = tab, ""
			c.Invalidate()
		}
		ui.Scroll(c.Key("settings-nav")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(theme.Space3).Children(func() {
				renderItem := func(tab Tab) {
					if settingsNavItem(c, pages[tab], tab == s.ActiveTab, tab, rt, s, p).Clicked() {
						selectPage(tab)
					}
				}
				if len(words) == 0 {
					for _, group := range navGroups {
						ui.Column(c.Key(group.title)).FillWidth().Gap(theme.Space1).Children(func() {
							ui.Text(c, group.title).PaddingX(theme.Space2).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
							for _, tab := range group.tabs {
								renderItem(tab)
							}
						})
					}
					return
				}
				matched := false
				ui.Column(c.Key("search-results")).FillWidth().Gap(theme.Space1).Children(func() {
					for _, group := range navGroups {
						for _, tab := range group.tabs {
							if !matchesPage(pages[tab], words) {
								continue
							}
							if !matched && search.Submitted() {
								selectPage(tab)
							}
							matched = true
							renderItem(tab)
						}
					}
				})
				if !matched {
					ui.Text(c, "No matching settings").FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Wrap()
					ui.Text(c, "Try a topic such as font, SSH, or Tailscale.").FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
				}
			})
		})
	})
}

func matchesPage(pg page, words []string) bool {
	if len(words) != 0 {
		text := strings.ToLower(pg.title + " " + pg.description + " " + pg.topics)
		for _, word := range words {
			if !strings.Contains(text, word) {
				return false
			}
		}
	}
	return true
}

func settingsNavItem(c *ui.Context, pg page, active bool, tab Tab, rt state.RuntimeStatus, s *State, p theme.Palette) ui.Element {
	helpers := s.Helpers
	button := ui.ButtonBase(c.Key(pg.title)).FillWidth().Height(theme.ControlMD).PaddingX(theme.Space2).Gap(theme.Space2).
		Justify(ui.Start).AlignItems(ui.Center).Radius(theme.RadiusMD).
		Label(pg.title).Selected(active).Cursor(ui.CursorPointer)
	iconColor, textColor := p.TextMuted, p.TextSecondary
	if active {
		button.Background(p.AccentSoft)
		iconColor, textColor = p.Accent, p.TextPrimary
	}
	if button.Focused() {
		button.Border(1, p.Accent)
	} else if !active && button.Hovered() {
		button.Background(p.BgHover)
	}
	button.Children(func() {
		ui.Icon(c, pg.icon).Size(15, 15).Shrink(0).TextColor(iconColor)
		ui.Text(c, pg.title).Grow(1).MinWidth(0).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(textColor).SingleLine()
		switch {
		case tab == TabUpdates && (helpers.RestartFailed || helpers.Error != ""):
			button.Description("Local update needs attention")
			ui.Box(c).Size(theme.Space2, theme.Space2).Radius(theme.RadiusPill).Shrink(0).Background(p.Danger)
		case tab == TabUpdates && s.DesktopRelease != "":
			button.Description("Desktop update available")
			ui.Box(c).Size(theme.Space2, theme.Space2).Radius(theme.RadiusPill).Shrink(0).Background(p.Accent)
		case tab == TabUpdates && helpers.RestartRequired:
			button.Description("Local runtime restart required")
			ui.Box(c).Size(7, 7).Radius(theme.RadiusPill).Shrink(0).Background(p.Accent)
		case tab == TabUpdates && helperUpdateAvailable(helpers):
			button.Description("Runtime helper update available")
			ui.Box(c).Size(7, 7).Radius(theme.RadiusPill).Shrink(0).Background(p.Accent)
		case tab == TabDeveloper && s.Developer != nil && s.Developer.DeveloperMode:
			button.Description("Developer Mode on")
			ui.Box(c).Size(7, 7).Radius(theme.RadiusPill).Shrink(0).Background(p.Success)
		case tab == TabRuntime && rt.Connected:
			button.Description("Connected")
			ui.Box(c).Size(7, 7).Radius(theme.RadiusPill).Shrink(0).Background(p.Success)
		}
	})
	return button
}
