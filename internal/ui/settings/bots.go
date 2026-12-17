package settings

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

var botsDefaultPermissions = []string{"default", "acceptEdits", "plan", "fullAccess"}

// botsPage is Settings -> Bots: enable/disable bots, the follow-up queue toggle, defaults for new
// bots (permission, Look around, tidy-up, host MCP), shared links (the bots package's exported
// renderer), and links into each bot's own Settings tab.
func botsPage(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Bots", "Turning bots off hides them and stops messages, automations and events; their files, memory and chats stay.", p, func() {
		enabled := s.BotsEnabled
		uikit.SettingRow(c, "Enable bots", "Show bots and let them receive messages and run automations.", nil, p, func() {
			if uikit.Switch(c.Key("settings-bots-enabled"), &enabled, p, uikit.SwitchProps{Label: "Toggle enable bots"}) && cb.OnSetBotsEnabled != nil {
				cb.OnSetBotsEnabled(enabled)
			}
		})
		queue := s.BotsFollowUps
		uikit.SettingRow(c, "Queue follow-ups while a bot works", "Wait until the bot finishes. When off, it reads follow-ups at its next step.", nil, p, func() {
			if uikit.Switch(c.Key("settings-bots-followups"), &queue, p, uikit.SwitchProps{Label: "Toggle queue follow-ups"}) && cb.OnSetBotsFollowUps != nil {
				cb.OnSetBotsFollowUps(queue)
			}
		})
	})
	uikit.SectionGroup(c, "Defaults for new bots", "", p, func() {
		mode := s.BotsDefaultPermission
		if mode == "" {
			mode = "default"
		}
		idx := 0
		for i, m := range botsDefaultPermissions {
			if m == mode {
				idx = i
			}
		}
		picked := idx
		uikit.SettingRow(c, "Permission mode", "The starting permission mode for a new bot's chats.", nil, p, func() {
			uikit.Segmented(c.Key("settings-bots-default-perm"), &picked, botsDefaultPermissions, p, uikit.SegmentedProps{Size: theme.SizeSM})
		})
		if picked != idx && picked >= 0 && picked < len(botsDefaultPermissions) && cb.OnSetBotsDefaultPermission != nil {
			cb.OnSetBotsDefaultPermission(botsDefaultPermissions[picked])
		}
		look := s.BotsDefaultLookAround
		uikit.SettingRow(c, "Look around", "Have new bots look around (read-only) for next steps by default.", nil, p, func() {
			if uikit.Switch(c.Key("settings-bots-default-look"), &look, p, uikit.SwitchProps{Label: "Toggle default Look around"}) && cb.OnSetBotsDefaultLookAround != nil {
				cb.OnSetBotsDefaultLookAround(look)
			}
		})
		tidy := s.BotsDefaultTidyUp
		uikit.SettingRow(c, "Tidy up memory", "Have new bots tidy MEMORY.md overnight by default.", nil, p, func() {
			if uikit.Switch(c.Key("settings-bots-default-tidy"), &tidy, p, uikit.SwitchProps{Label: "Toggle default tidy-up"}) && cb.OnSetBotsDefaultTidyUp != nil {
				cb.OnSetBotsDefaultTidyUp(tidy)
			}
		})
		hostMcp := s.BotsHostMcp
		uikit.SettingRow(c, "Host MCP servers", "Let new bots use the MCP servers in your own agent setup by default.", nil, p, func() {
			if uikit.Switch(c.Key("settings-bots-host-mcp"), &hostMcp, p, uikit.SwitchProps{Label: "Toggle default host MCP servers"}) && cb.OnSetBotsHostMcp != nil {
				cb.OnSetBotsHostMcp(hostMcp)
			}
		})
	})
	botComputersAndAccessSections(c, s, p, cb)
	if cb.RenderSharedLinks != nil {
		cb.RenderSharedLinks(c, p)
	}
	uikit.SectionGroup(c, "Bot settings", "Open one bot's own Settings tab for its agent, memory, tools, skills, connectors and Look around.", p, func() {
		if len(s.Bots) == 0 {
			uikit.SettingRow(c, "No bots yet", "Create a bot in the Bots area to configure it.", nil, p, nil)
			return
		}
		for _, b := range s.Bots {
			b := b
			detail := b.Agent
			if b.Paused {
				detail += " · paused"
			}
			uikit.SettingRow(c, b.Name, detail, nil, p, func() {
				if uikit.Button(c.Key("settings-open-bot-"+b.ID), "Open bot settings", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnOpenBotSettings != nil {
					cb.OnOpenBotSettings(b.ID)
				}
			})
		}
	})
}
