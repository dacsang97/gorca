package settings

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	settingsColumnWidth  = 784
	settingsHeaderHeight = 48
)

// ResetNavigation dismisses transient confirmations when the page is left.
// Keep the selected category and drafts for the next visit.
func (s *State) ResetNavigation() {
	s.BotWorkTarget = ""
	s.search.Set("")
	s.ConfirmForcePID.Set(0)
	s.ConfirmTailnetSignOut.Set(false)
	s.removeRemote.open.Set(false)
	s.removeSSH.open.Set(false)
	s.revokeInbound.open.Set(false)
	s.machineRename.Open.Set(false)
	s.focusMachineInput.Set(false)
}

type page struct {
	title, description, topics string
	icon                       *ui.SVG
}

var pages = [...]page{
	TabAppearance:   {"Appearance", "Choose how GOrca looks and how large text appears.", "theme color mode system light dark typography font size terminal editor diff", icons.Paintbrush},
	TabIntegrations: {"Integrations", "Connect coding agents on this computer to GOrca.", "orchestrator orchestration skill workers coordinator agent hooks activity titles codex claude code opencode gemini pi omp oh my pi approval repair", icons.Sparkles},
	TabHosts:        {"Machines", "Manage saved connections and who can access this computer.", "remote hosts add machine orca link share this machine copy pair revoke access remove ssh wsl retry", icons.Desktop},
	TabKeybindings:  {"Shortcuts", "Customize bot item keys and see workspace and terminal shortcuts.", "keyboard keybindings hotkeys command palette quick open find search split close save bots items back previous next", icons.Keyboard},
	TabRuntime:      {"Runtime", "Check the Orca connection and configure networking.", "server process diagnostics profile path tailscale tailnet network lan loopback bind listening hostname permissions accessibility screen recording tcc macos privacy", icons.Server},
	TabProfiles:     {"Profiles", "Sign in to Orca Cloud, switch profiles or preview an import from Orca.", "account cloud login sign out workspace credentials migration re-import", icons.Layers},
	TabDeveloper:    {"Developer", "Debugging tools for GOrca and the coding agents that fix it.", "developer mode debug debugging gorca-debug skill orca debug logs log agent claude codex remote paired", icons.Hammer},
	TabUpdates:      {"Updates", "Updates on this computer keep your terminal sessions open.", "check for updates upgrade release version app desktop software orcad core orca web shell runtime helpers install download repair restart", icons.Refresh},
	TabExperimental: {"Experimental", "Opt in to features that are still being tested.", "unified sidebar threads workspaces projects archive history osc 7577 program resume terminal recovery restart pi", icons.Sparkles},
	TabAgents:       {"Agents", "Choose how agents open, and see which agent CLIs this computer has.", "agent cli detect detected installed install available refresh path default open as chat terminal surface claude code codex antigravity agy pi omp oh my pi opencode gemini copilot cursor aider amp docs", icons.Bot},
	TabBots:         {"Bots", "Your AI teammates with a name, memory and automations.", "bot bots enable disable teammate switch agent confirm ask automatic cleanup delete finished workspaces worktree idle connectors discord github webhooks", icons.Bot},
}

var navGroups = [...]struct {
	title string
	tabs  []Tab
}{
	{"Connections", []Tab{TabRuntime, TabHosts}},
	{"Workspace", []Tab{TabAppearance, TabKeybindings}},
	{"Setup", []Tab{TabAgents, TabBots, TabIntegrations, TabProfiles, TabUpdates, TabExperimental}},
	{"Advanced", []Tab{TabDeveloper}},
}

// Render draws the grouped Settings sidebar and scrollable page body. It runs
// once per mount and follows s.Rev, the signals of s, rt and the functions of
// cb; rt is read again whenever s.Rev is touched.
func Render(s *State, rt func() state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	v := newView(s, rt, p, cb)
	c := ui.Current()
	size, titleBar := c.Size(), c.TitleBar()
	dragArea := func() {
		ui.Box().Style(style.Height(func() float32 { return max(titleBar.Get().Height, theme.Space3) }), style.Width(style.Fill), style.NoShrink(true)).DragWindow()
	}
	tab := rx.Derive(func() Tab { return s.ActiveTab }, &s.Rev)
	ui.Watch(tab.Get, func(now, _ Tab) {
		if now != TabUpdates {
			s.ConfirmForcePID.Set(0)
		}
	})
	if cb.OnBack != nil {
		// Made before the pages, so the confirmation of a forced restart,
		// which listens to Escape too, takes it first.
		ui.Shortcut(0, ui.KeyEscape, func() {
			if s.search.Peek() != "" {
				s.search.Set("")
				return
			}
			cb.OnBack()
		})
	}
	ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Stretch)).Children(func() {
		ui.Column().Style(style.Width(func() float32 { return min(256, max(190, size.Get().Width/4)) }),
			style.NoShrink(true), style.Height(style.Fill), style.Background(p.BgSidebar)).Children(func() {
			dragArea()
			v.nav(tab)
		})
		theme.VDivider(p.Border)
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.Background(p.BgPanel)).Children(func() {
			if cb.OnBack != nil {
				dragArea()
				ui.Row().Style(style.Width(style.Fill), style.Height(settingsHeaderHeight), style.NoShrink(true), style.PaddingX(theme.Space4), style.Gap(theme.Space2), style.Align(style.Center)).Children(func() {
					ui.Text("Settings").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted))
					ui.Icon(icons.ChevronRight).Style(style.Width(14), style.Height(14), style.TextColor(p.TextMuted))
					ui.Text(func() string { return pages[tab.Get()].title }).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.SingleLine(true))
					ui.Box().Style(style.Grow(1), style.Height(style.Fill)).DragWindow()
					uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Close settings"}).OnClick(cb.OnBack)
				})
			}
			ui.DynamicOn(tab.Get, v.page)
		})
	})
}

func (v *view) page(tab Tab) {
	p, cb, pg := v.p, v.cb, pages[tab]
	ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MaxWidth(settingsColumnWidth), style.AlignSelf(style.Center), style.Padding(theme.Space6, theme.Space6, theme.Space7, theme.Space6), style.Gap(theme.Space5)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Space1)).Children(func() {
				if cb.OnBack == nil {
					ui.Text(pg.title).Style(style.FontSize(theme.FontXL), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary))
				}
				ui.Text(pg.description).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextSecondary))
			})
			ui.Show(func() bool { return v.rt.Get().SafeStorageWarn }, func() {
				uikit.Alert("Sign in again to restore saved tokens", p, uikit.AlertProps{
					Tone: uikit.ToneWarning, Description: rx.Const("GOrca cannot read some tokens sealed by Electron Orca."), OnDismiss: cb.OnDismissSafeStg,
				})
			})
			switch tab {
			case TabAppearance:
				v.appearancePage()
			case TabAgents:
				v.agentsPage()
			case TabBots:
				v.botsPage()
			case TabIntegrations:
				v.integrationsPage()
			case TabHosts:
				v.machinesPage()
				v.inboundAccess()
			case TabKeybindings:
				v.keyboardPage()
			case TabRuntime:
				v.runtimePage()
			case TabProfiles:
				v.profilesPage()
			case TabUpdates:
				v.updatesPage()
			case TabDeveloper:
				v.developerPage()
			case TabExperimental:
				v.experimentalPage()
			}
		})
	})
}

func (v *view) nav(active *ui.Memo[Tab]) {
	s, p, onBack := v.s, v.p, v.cb.OnBack
	selectPage := func(tab Tab) {
		s.ActiveTab = tab
		s.search.Set("")
		s.Rev.Touch()
	}
	words := func() []string { return strings.Fields(strings.ToLower(s.search.Get())) }
	matches := ui.NewMemoFunc(func() []Tab {
		var out []Tab
		if words := words(); len(words) > 0 {
			for _, group := range navGroups {
				for _, tab := range group.tabs {
					pg := pages[tab]
					if tab == TabRuntime && v.cb.OnChangeLaunchAtLogin != nil {
						pg.topics += " startup start at login autostart launch"
					}
					if matchesPage(pg, words) {
						out = append(out, tab)
					}
				}
			}
		}
		return out
	}, slices.Equal[[]Tab])
	item := func(tab Tab) {
		v.navItem(tab, func() bool { return active.Get() == tab }).OnClick(func() { selectPage(tab) })
	}

	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0), style.Padding(theme.Space2, theme.Space3), style.Gap(theme.Space3)).Children(func() {
		if onBack != nil {
			uikit.Button("Back to app", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Icon: icons.ArrowLeft, AlignStart: true, Block: true}).OnClick(onBack)
		} else {
			ui.Text("Settings").Style(style.FontSize(theme.FontLG), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary))
		}
		search := uikit.Input(s.search, p, uikit.InputProps{
			Variant: uikit.FieldSidebarSearch,
			Label:   "Search Settings", Placeholder: "Search Settings", Prefix: icons.Search,
			Clearable: true, ClearLabel: "Clear search",
			AutoFocus: onBack != nil && !s.focusMachineInput.Peek() && !s.focusHelperAction,
		})
		search.OnSubmit(func() {
			if found := matches.Peek(); len(found) > 0 {
				selectPage(found[0])
			}
		})
		if onBack == nil {
			search.OnShortcut(0, ui.KeyEscape, func() { s.search.Set("") })
		}
		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Space3)).Children(func() {
				ui.Show(func() bool { return len(words()) == 0 }, func() {
					for _, group := range navGroups {
						ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Space1)).Children(func() {
							ui.Text(group.title).Style(style.PaddingX(theme.Space2), style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextSecondary))
							for _, tab := range group.tabs {
								item(tab)
							}
						})
					}
				}, func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Space1)).Children(func() {
						ui.For(matches, func(tab Tab) Tab { return tab }, item)
					})
					ui.Show(func() bool { return len(matches.Get()) == 0 }, func() {
						ui.Text("No matching settings").Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary))
						ui.Text("Try a topic such as font, SSH, or Tailscale.").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
					})
				})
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

// navMark is the dot after a category's name, and what it says to assistive technology.
type navMark struct {
	description string
	tone        uikit.Tone
	size        float32
}

func (v *view) navMark(tab Tab) navMark {
	s, helpers := v.s, v.s.Helpers
	switch {
	case tab == TabUpdates && (helpers.RestartFailed || helpers.Error != ""):
		return navMark{"Local update needs attention", uikit.ToneDanger, theme.Space2}
	case tab == TabUpdates && s.DesktopRelease != "":
		return navMark{"Desktop update available", uikit.ToneAccent, theme.Space2}
	case tab == TabUpdates && helpers.RestartRequired:
		return navMark{"Local runtime restart required", uikit.ToneAccent, 7}
	case tab == TabUpdates && helpers.UpdateAvailable():
		return navMark{"Runtime helper update available", uikit.ToneAccent, 7}
	case tab == TabDeveloper && s.Developer != nil && s.Developer.DeveloperMode:
		return navMark{"Developer Mode on", uikit.ToneSuccess, 7}
	case tab == TabRuntime && v.connected():
		return navMark{"Connected", uikit.ToneSuccess, 7}
	}
	return navMark{}
}

func (v *view) navItem(tab Tab, active func() bool) ui.Element {
	p, pg := v.p, pages[tab]
	button := ui.ButtonBase().Group().Label(pg.title).Checked(active).Style(
		style.Width(style.Fill), style.Height(theme.Space7), style.PaddingX(theme.Space3), style.Gap(theme.Space2),
		style.Justify(style.Start), style.Align(style.Center), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer),
		style.Hover(style.Background(p.BgSidebarActive.Alpha(.7))),
		style.Focused(style.BorderWidth(1), style.BorderColor(p.BorderFocus)),
		style.Checked(style.Background(p.BgSidebarActive)))
	ink := func(rest style.Color) style.Attr {
		return style.Of(style.TextColor(rest), style.GroupHover(style.TextColor(p.TextPrimary)),
			style.When(active, style.TextColor(p.SecondaryText), style.GroupHover(style.TextColor(p.SecondaryText))))
	}
	button.Children(func() {
		ui.Icon(pg.icon).Style(style.Width(15), style.Height(15), style.NoShrink(true), ink(p.TextMuted))
		ui.Text(pg.title).Style(style.Grow(1), style.MinWidth(0), style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.SingleLine(true), ink(p.TextSecondary))
		if tab != TabUpdates && tab != TabDeveloper && tab != TabRuntime {
			return
		}
		mark := rx.Derive(func() navMark { return v.navMark(tab) }, &v.s.Rev)
		button.Description(func() string { return mark.Get().description })
		ui.Show(func() bool { return mark.Get() != navMark{} }, func() {
			size := func() float32 { return mark.Get().size }
			ui.Box().Style(style.Width(size), style.Height(size), style.Radius(theme.RadiusPill), style.NoShrink(true), style.Background(func() style.Color {
				switch mark.Get().tone {
				case uikit.ToneDanger:
					return p.Danger
				case uikit.ToneSuccess:
					return p.Success
				}
				return p.Accent
			}))
		})
	})
	return button
}
