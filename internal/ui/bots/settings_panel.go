package bots

import (
	"fmt"
	"path/filepath"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// The persistent Settings panel on a bot's page (Orca's right-hand panel): a header card, then
// compact rows grouped like Orca. A row shows the current value on the right; a row with a
// chevron drills the panel into that section, reusing the same renderers as the Settings tab, so
// every write still goes through the one existing callback. Toggles in the panel (Active and the
// notifications) are explicit clicks, and nothing is written while rendering.

const (
	settingsPanelWidth = float32(320)
	// settingsPanelMinWindow is the narrowest window that shows the panel beside the chat; below
	// it the header button opens the full Settings tab instead.
	settingsPanelMinWindow = float32(1180)
)

// SettingsPanelVisible reports whether the panel is drawn for the window width and tab. The
// Settings tab is already the full view, so it never doubles up with the panel.
func (s *State) SettingsPanelVisible(winW float32) bool {
	return !s.SettingsPanelClosed && winW >= settingsPanelMinWindow && s.Tab != TabSettings
}

// SettingsDrawerVisible reports whether the narrow-window drawer is open: below the docked
// panel's minimum width the same panel slides over the page from the right instead.
func (s *State) SettingsDrawerVisible(winW float32) bool {
	return s.PanelDrawerOpen && winW < settingsPanelMinWindow && s.Tab != TabSettings
}

// settingsPanelWidthFor is the panel's width: the full 320 beside the chat, and in the drawer
// never wider than the window leaves room for.
func settingsPanelWidthFor(winW float32, drawer bool) float32 {
	if !drawer {
		return settingsPanelWidth
	}
	return min(settingsPanelWidth, max(240, winW-48))
}

// panelSections names each drill-in view and the renderer it reuses.
var panelSections = map[string]struct {
	Title string
	Draw  func(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks)
}{
	"agent":        {"Agent", renderAgentSection},
	"permissions":  {"Permissions", renderPermissionsSection},
	"computer":     {"Computer", renderComputerSection},
	"project":      {"Home", renderBotHomeActions},
	"boundproject": {"Bound project", renderBoundProjectSection},
	"upkeep":       {"Memory upkeep", renderTidyUpSection},
	"lookaround":   {"Look around", renderLookAroundSection},
	"soul": {"Soul", func(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
		renderHomeFilePanel(c, s, b, "SOUL.md", "SOUL", "Who "+b.Name+" is. Saving records the change in its home.", p, cb)
	}},
	"memory": {"Memory", func(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
		renderMemoryPanel(c, s, b, p, cb)
		renderMemoryHistorySettings(c, b, p, cb)
	}},
	"connectors": {"Connectors", renderSettingsConnectorsSection},
	"whocanask":  {"Who can ask", RenderWhoCanAskSection},
	"tools":      {"Tools", renderToolsSection},
	"skills":     {"Skills", renderSkillsSection},
	"sharing":    {"Sharing", RenderSharedLinksSection},
}

// renderSettingsPanel draws the panel for the selected bot, full height with its own scroll.
func renderSettingsPanel(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks, width float32) {
	ui.Column(c).Width(width).Shrink(0).FillHeight().MinHeight(0).Background(p.BgPanel).Children(func() {
		if sec, ok := panelSections[s.PanelSection]; ok {
			renderPanelDetail(c, s, b, sec.Title, sec.Draw, p, cb)
			return
		}
		s.PanelSection = ""
		ui.Scroll(c.Key("settings-panel-scroll")).Fill().Children(func() {
			ui.Column(c).FillWidth().Padding(12).Gap(10).Children(func() {
				renderPanelHeader(c, s, b, p, cb)
				renderPanelGroups(c, s, b, p, cb)
			})
		})
	})
}

func renderPanelHeader(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	ui.Row(c).FillWidth().Padding(10, 12).Gap(10).AlignItems(ui.Center).Radius(theme.RadiusMD).
		Background(p.FillTertiary).Border(1, p.BorderSubtle).Children(func() {
		renderBotAvatar(c, s, b, 36, p)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, b.Name).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).
				SingleLine().Ellipsis("…")
			if b.Specialty != "" {
				ui.Text(c, b.Specialty).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			}
		})
		if cb.OnPrepareShare != nil {
			if uikit.ActionIcon(c.Key("panel-share-"+b.ID), icons.Share2, p, uikit.ActionIconProps{
				BoxSize: 28, GlyphSize: 14, Title: "Share", Tooltip: "Share",
			}).Clicked() {
				cb.OnPrepareShare(b)
			}
		}
		if winW, _ := c.Size(); s.SettingsDrawerVisible(winW) {
			if uikit.ActionIcon(c.Key("panel-drawer-close"), icons.Close, p, uikit.ActionIconProps{
				BoxSize: 28, GlyphSize: 14, Title: "Close drawer", Tooltip: "Close drawer",
			}).Clicked() {
				s.PanelDrawerOpen = false
			}
		}
	})
}

// renderPanelDetail is a drilled-in section: a back row, then the section's own renderer.
func renderPanelDetail(c *ui.Context, s *State, b Bot, title string, draw func(*ui.Context, *State, Bot, theme.Palette, Callbacks), p theme.Palette, cb Callbacks) {
	back := ui.ButtonBase(c.Key("panel-back")).FillWidth().Shrink(0).Padding(10, 12).Label("Back to settings").Cursor(ui.CursorPointer)
	if back.Hovered() {
		back.Background(p.FillTertiary)
	}
	back.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ChevronLeft).Size(14, 14).TextColor(p.TextSecondary).Shrink(0)
			ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
		})
	})
	if back.Clicked() {
		s.PanelSection = ""
	}
	theme.HDivider(c, p.BorderSubtle)
	ui.Scroll(c.Key("settings-panel-detail")).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(10).Gap(10).Children(func() {
			draw(c, s, b, p, cb)
		})
	})
}

func renderPanelGroups(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)

	panelGroup(c, "Agent", p, func() {
		agent := b.Agent
		if agent == "" {
			agent = "none"
		}
		if b.Model != "" {
			agent += " · " + b.Model
		}
		panelRow(c, s, "agent", icons.Bot, "Agent", agent, p)
	})

	panelGroup(c, "Permissions", p, func() {
		mode := b.PermissionMode
		if mode == "" {
			mode = "default"
		}
		panelRow(c, s, "permissions", icons.Shield, "Permission mode", mode, p)
		active := !b.Paused
		panelToggleRow(c, "panel-active", "Active", &active, p, func(on bool) {
			if cb.OnPause != nil {
				cb.OnPause(b, !on)
			}
		})
	})

	panelGroup(c, "Computer", p, func() {
		host := "This computer"
		if b.HostID != "" && b.HostID != "local" {
			host = b.HostID
		}
		panelRow(c, s, "computer", icons.Laptop, "Computer", host, p)
		home := "Not available"
		if b.HomePath != "" {
			home = filepath.Base(b.HomePath)
		}
		panelRow(c, s, "project", icons.FolderOpen, "Home folder", home, p)
		panelRow(c, s, "boundproject", icons.Folder, "Bound project", boundProjectLabel(b, d.Skills), p)
	})

	panelGroup(c, "Schedule", p, func() {
		every, at := tidyUpSchedule(b)
		upkeep := "Off"
		switch {
		case b.Agent != "claude":
			upkeep = "Requires Claude"
		case d.TidyUp != nil && d.TidyUp.Running:
			upkeep = "Running"
		case d.TidyUp != nil && d.TidyUp.TurnedOff != "":
			upkeep = "Stopped"
		case b.TidyUpOn && every == "week":
			upkeep = "Weekly"
		case b.TidyUpOn:
			upkeep = "Nightly"
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(0, 12, 0, 0).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				panelRow(c, s, "upkeep", icons.Moon, "Memory upkeep", upkeep, p)
			})
			if b.Agent == "claude" && cb.OnSetTidyUp != nil {
				on := b.TidyUpOn
				if uikit.Switch(c.Key("panel-upkeep"), &on, p, uikit.SwitchProps{Label: "Toggle memory upkeep", Size: theme.SizeSM}) {
					cb.OnSetTidyUp(b, on, every, at)
				}
			}
		})
		look := "Off"
		if b.LookAroundOn {
			look = "On"
		}
		panelRow(c, s, "lookaround", icons.Eye, "Look around", look, p)
		ui.Row(c).FillWidth().Padding(4, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ListTodo).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
			ui.Text(c, "Items stale after").FontSize(theme.FontSM).TextColor(p.TextPrimary).Grow(1)
			renderItemsStaleSelect(c.Key("compact"), s, b, p, cb)
		})
	})

	panelGroup(c, "Soul and memory", p, func() {
		soul := "SOUL.md"
		if f := d.HomeFiles["SOUL.md"]; f != nil && f.Err != "" {
			soul = "Unavailable"
		}
		memory := ""
		if d.MemoryTopics != nil {
			switch n := len(d.MemoryTopics.Files); n {
			case 1:
				memory = "1 topic file"
			default:
				memory = fmt.Sprintf("%d topic files", n)
			}
		}
		panelRow(c, s, "soul", icons.Smile, "Soul", soul, p)
		panelRow(c, s, "memory", icons.Brain, "Memory", memory, p)
	})

	panelGroup(c, "Access", p, func() {
		panelRow(c, s, "connectors", icons.Plug, "Connectors", connectorsCountLabel(d), p)
		who := "Only you"
		if n := len(b.Members); n > 0 {
			who = countLabel(n, "")
		}
		panelRow(c, s, "whocanask", icons.Users, "Who can ask", who, p)
		panelRow(c, s, "tools", icons.Wrench, "Tools", toolsCountLabel(d), p)
		panelRow(c, s, "skills", icons.BookOpen, "Skills", skillSourcesLabel(d.Skills), p)
		panelRow(c, s, "sharing", icons.Share2, "Sharing", sharingLabel(d.Shares), p)
	})

	panelGroup(c, "Notifications", p, func() {
		for _, n := range notificationToggles {
			n := n
			on := b.Notifications[n.Key]
			panelToggleRow(c, "panel-notif-"+n.Key, n.Title, &on, p, func(v bool) {
				if cb.OnNotification != nil {
					cb.OnNotification(b, n.Key, v)
				}
			})
		}
	})
}

// skillSourcesLabel counts sources, not individual skills, as in Orca's Access overview.
func skillSourcesLabel(scan *SkillScan) string {
	if scan == nil || scan.Own == nil {
		return ""
	}
	count := 0
	if len(scan.Own.Skills)+len(scan.Own.AgentOnly) > 0 {
		count++
	}
	for _, project := range scan.Projects {
		if project.Status == "local" && project.ReviewStatus == "approved" {
			count++
		}
	}
	return countLabel(count, "None")
}

// A nil slice means the shares have not been loaded; an empty slice means sharing is off.
func sharingLabel(shares []OwnedShare) string {
	if shares == nil {
		return ""
	}
	if len(shares) == 0 {
		return "Off"
	}
	return "On"
}

func countLabel(n int, none string) string {
	if n == 0 {
		return none
	}
	return fmt.Sprintf("%d", n)
}

func panelGroup(c *ui.Context, title string, p theme.Palette, rows func()) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, title).FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).Padding(0, 4)
		ui.Column(c).FillWidth().Radius(theme.RadiusMD).Background(p.BgSurface).Border(1, p.BorderSubtle).Clip().Children(rows)
	})
}

// panelRow is a drill-in row: icon, label, current value, chevron.
func panelRow(c *ui.Context, s *State, section string, icon *ui.SVG, label, value string, p theme.Palette) {
	row := ui.ButtonBase(c.Key("panel-row-"+section)).FillWidth().Padding(9, 12).Label(label + " settings").Cursor(ui.CursorPointer)
	if row.Hovered() || row.Focused() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
			ui.Text(c, label).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Shrink(0)
			ui.Box(c).Grow(1)
			if value != "" {
				ui.Text(c, value).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
			}
			ui.Icon(c, icons.ChevronRight).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
		})
	})
	if row.Clicked() {
		s.PanelSection = section
	}
}

// panelToggleRow is a label with a switch; set runs only when the switch is clicked.
func panelToggleRow(c *ui.Context, key, label string, on *bool, p theme.Palette, set func(bool)) {
	ui.Row(c).FillWidth().Padding(9, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(theme.FontSM).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if uikit.Switch(c.Key(key), on, p, uikit.SwitchProps{Label: "Toggle " + label, Size: theme.SizeSM}) {
			set(*on)
		}
	})
}

// connectorsCountLabel counts the bot's connectors; blank until the list has been read, so a
// slow load never shows "none".
func connectorsCountLabel(d *Detail) string {
	if !d.TabLoaded(TabConnectors) {
		return ""
	}
	return countLabel(len(d.Connectors), "none")
}

// toolsCountLabel counts the bot's own tools plus the ones it inherits from its agent.
func toolsCountLabel(d *Detail) string {
	return countLabel(len(d.Tools)+len(d.InheritedTools), "none")
}

// boundProjectLabel names the bound project from the registered projects, or says it is gone.
func boundProjectLabel(b Bot, scan *SkillScan) string {
	if b.ProjectID == "" {
		return "None"
	}
	if scan != nil {
		for _, pr := range scan.Available {
			if pr.RepoID == b.ProjectID {
				return pr.Name
			}
		}
		return "Unavailable"
	}
	return ""
}

// renderBoundProjectSection lists the projects registered on this computer. Picking one binds
// the bot to it, and the server clears the bot's project secret grants whenever the project
// changes; nothing is written until a row is clicked.
func renderBoundProjectSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	uikit.SectionGroup(c, "Bound project", "The project this bot works in. Changing it clears the secrets granted to the bot.", p, func() {
		pick := func(id, name, detail string) {
			on := b.ProjectID == id
			uikit.SettingRow(c, name, detail, nil, p, func() {
				label := "Use"
				if on {
					label = "Bound"
				}
				if uikit.Button(c.Key("bind-"+b.ID+"-"+id), label, p, uikit.ButtonProps{Size: theme.SizeSM, Variant: btnVariant(on), Disabled: on || cb.OnBindProject == nil, Label: label + " " + name}).Clicked() && cb.OnBindProject != nil {
					cb.OnBindProject(b, id)
				}
			})
		}
		pick("", "None", "No project; the bot works only in its own folder.")
		if d.Skills != nil {
			for _, pr := range d.Skills.Available {
				pick(pr.RepoID, pr.Name, "")
			}
			if len(d.Skills.Available) == 0 {
				ui.Text(c, "No projects are registered on this computer yet. Add one from Projects in the sidebar.").FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			}
		}
		if b.ProjectID != "" && boundProjectLabel(b, d.Skills) == "Unavailable" {
			ui.Text(c, "The bound project is no longer registered on this computer.").FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
		}
		if n := b.ProjectGrantCount; n > 0 {
			ui.Text(c, fmt.Sprintf("%d secret grant(s) active", n)).FontSize(theme.FontXS).TextColor(p.TextMuted)
		}
	})
}
