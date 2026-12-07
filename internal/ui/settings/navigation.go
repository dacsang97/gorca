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
	TabAppearance:  {"Appearance", "Choose how GOrca looks and how large text appears.", "theme color mode system light dark typography font size terminal editor diff", icons.Paintbrush},
	TabAgentHooks:  {"Agent Hooks", "Set up activity and conversation titles for coding agents on this computer.", "integrations codex claude code pi omp oh my pi approval repair", icons.Sparkles},
	TabHosts:       {"Machines", "Manage saved connections and who can access this computer.", "remote hosts add machine orca link share this machine copy pair revoke access remove ssh wsl retry", icons.Desktop},
	TabKeybindings: {"Shortcuts", "See the keys for common workspace and terminal actions.", "keyboard keybindings hotkeys command palette quick open find search split close save", icons.Keyboard},
	TabRuntime:     {"Runtime", "Check the Orca connection, update helpers, and configure networking.", "server process diagnostics profile path install repair restart update tailscale tailnet network lan loopback bind listening hostname permissions accessibility screen recording tcc macos privacy", icons.Server},
	TabProfiles:    {"Profiles", "Switch GOrca profiles or preview an import from Orca.", "account workspace credentials migration re-import", icons.Layers},
	TabUpdates:     {"Updates", "Check for a new version of the GOrca desktop app.", "check for updates upgrade release version app software", icons.Refresh},
}

var navGroups = [...]struct {
	title string
	tabs  []Tab
}{
	{"Connections", []Tab{TabRuntime, TabHosts}},
	{"Workspace", []Tab{TabAppearance, TabKeybindings}},
	{"Setup", []Tab{TabAgentHooks, TabProfiles, TabUpdates}},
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
						appearancePage(c, s, p, cb.OnChangeTheme, cb.OnChangeFontSize)
					case TabAgentHooks:
						agentHooksPage(c, s, rt, p, cb)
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
						uikit.SectionGroup(c, "GOrca desktop", "", p, func() {
							uikit.SettingRow(c, "App updates", "Runtime helpers are updated separately under Runtime.", nil, p, func() {
								if uikit.Button(c, "Check for Updates…", p, uikit.ButtonProps{
									Icon: icons.Refresh, Disabled: cb.OnCheckAppUpdates == nil,
								}).Clicked() {
									cb.OnCheckAppUpdates()
								}
							})
						})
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
					if settingsNavItem(c, pages[tab], tab == s.ActiveTab, tab == TabRuntime, rt, s.Helpers, p).Clicked() {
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

func settingsNavItem(c *ui.Context, pg page, active, runtime bool, rt state.RuntimeStatus, helpers HelperStatus, p theme.Palette) ui.Element {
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
		if runtime {
			if helpers.Installed != "" && helpers.Available != "" && helpers.Available != helpers.Installed {
				button.Description("Runtime helper update available")
				ui.Box(c).Size(7, 7).Radius(theme.RadiusPill).Shrink(0).Background(p.Accent)
			} else if rt.Connected {
				button.Description("Connected")
				ui.Box(c).Size(7, 7).Radius(theme.RadiusPill).Shrink(0).Background(p.Success)
			}
		}
	})
	return button
}
