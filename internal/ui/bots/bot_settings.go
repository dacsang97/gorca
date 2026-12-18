package bots

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

var staleDays = []string{"3", "7", "14", "30", "never"}

// renderSettings draws one bot's Settings tab: General (name, purpose, picture, agent, model,
// paused), Notifications, Permissions, Memory (SOUL/MEMORY editors and previews, history/undo,
// tidy-up, file-changed notice, auto-unfold), Tools, Skills, Connectors, Look around, who can ask,
// shared links and home actions. Every write is an explicit click or Save; a stored agent or
// permission mode the choices do not offer stays visible read-only and is never written on render.
func renderSettings(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	page(c, func() {
		// Header card: mascot/uploaded picture, name, purpose and share action.
		ui.Column(c).FillWidth().Padding(12, 14).Radius(theme.RadiusMD).Background(p.FillTertiary).
			Border(1, p.BorderSubtle).Children(func() {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				renderBotAvatar(c, s, b, 36, p)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, b.Name).FontSize(theme.FontBase + 1).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).
						SingleLine().Ellipsis("…")
					if b.Specialty != "" {
						ui.Text(c, b.Specialty).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
					}
				})
				if cb.OnPrepareShare != nil {
					if uikit.ActionIcon(c.Key("settings-share-"+b.ID), icons.Share2, p, uikit.ActionIconProps{
						BoxSize: 28, GlyphSize: 14, Title: "Share", Tooltip: "Share",
					}).Clicked() {
						cb.OnPrepareShare(b)
					}
				} else {
					uikit.Button(c.Key("settings-share-"+b.ID), "Share", p, uikit.ButtonProps{
						Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.Share2,
					})
				}
			})
		})
		uikit.SectionGroup(c, "General", "", p, func() {
			uikit.SettingRow(c, "Name", "", nil, p, func() {
				ui.Box(c).Width(220).Children(func() {
					uikit.Input(c.Key("bot-name"), &s.NameDraft, p, uikit.InputProps{Label: "Bot name"})
				})
				if uikit.Button(c.Key("bot-rename"), "Rename", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: strings.TrimSpace(s.NameDraft) == "" || s.NameDraft == b.Name}).Clicked() && cb.OnRename != nil {
					cb.OnRename(b, strings.TrimSpace(s.NameDraft))
				}
			})
			uikit.SettingRow(c, "Purpose", b.Specialty, nil, p, func() {
				ui.Box(c).Width(280).Children(func() {
					uikit.Input(c.Key("bot-purpose"), &s.PurposeDraft, p, uikit.InputProps{Label: "Purpose", Placeholder: "Who it is and what it does"})
				})
				if uikit.Button(c.Key("bot-purpose-save"), "Save purpose", p, uikit.ButtonProps{
					Size: theme.SizeSM, Disabled: strings.TrimSpace(s.PurposeDraft) == b.Specialty,
				}).Clicked() && cb.OnSetPurpose != nil {
					cb.OnSetPurpose(b, strings.TrimSpace(s.PurposeDraft))
				}
			})
			uikit.SettingRow(c, "Picture", "Pick a mascot, or upload a PNG, JPEG or WebP picture (up to 2 MB); GOrca crops it square.", nil, p, func() {
				renderBotAvatar(c, s, b, 32, p)
				mascotLabel := "Mascots"
				if s.SettingsMascotOpen {
					mascotLabel = "Cancel"
				}
				if uikit.Button(c.Key("bot-avatar-mascots"), mascotLabel, p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
					s.SettingsMascotOpen = !s.SettingsMascotOpen
				}
				if uikit.Button(c.Key("bot-avatar-upload"), "Upload picture", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnUploadAvatar != nil {
					cb.OnUploadAvatar(b)
				}
			})
			if s.SettingsMascotOpen {
				ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Padding(4, 0).Children(func() {
					for _, id := range PickableMascotIDs {
						id := id
						selected := b.Avatar == "mascot:"+id
						btn := ui.ButtonBase(c.Key("bot-mascot-"+id)).Size(36, 36).Radius(8).
							Label("Mascot " + id).Cursor(ui.CursorPointer)
						if selected {
							btn.Border(2, p.Accent).Padding(2)
						}
						btn.Children(func() {
							if !renderMascotTile(c, id, 32, 7, p) {
								ui.Icon(c, icons.Bot).Size(18, 18).TextColor(p.TextMuted)
							}
						})
						if btn.Clicked() {
							s.SettingsMascotOpen = false
							if !selected && cb.OnSetAvatar != nil {
								cb.OnSetAvatar(b, "mascot:"+id)
							}
						}
					}
				})
			}
		})
		renderAgentSection(c, s, b, p, cb)
		renderPermissionsSection(c, s, b, p, cb)
		renderComputerSection(c, s, b, p, cb)
		renderNotificationsSection(c, s, b, p, cb)
		renderItemsSection(c, s, b, p, cb)
		renderSettingsTail(c, s, b, p, cb)
	})
}

// renderAgentSection is the Agent group: agent choice and model (also the panel's Agent view).
func renderAgentSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Agent", "", p, func() {
		// Agent choices come from bots.agentChoices. A stored value the choices do not offer
		// stays selected read-only; only a click on another option writes it.
		agentOpts := s.AgentOptions(b)
		agentValues := append([]string(nil), agentOpts...)
		agentLabels := append([]string(nil), agentOpts...)
		agentIdx := slices.Index(agentValues, b.Agent)
		if agentIdx < 0 {
			label := b.Agent
			if label == "" {
				label = "(none)"
			}
			agentLabels = append(agentLabels, label+" (not offered)")
			agentValues = append(agentValues, b.Agent)
			agentIdx = len(agentValues) - 1
		}
		if len(agentValues) > 0 {
			pickedAgent := agentIdx
			uikit.SettingRow(c, "Agent", "The agent "+b.Name+" runs on. Its chats start again with the new one.", nil, p, func() {
				uikit.Segmented(c.Key("bot-agent"), &pickedAgent, agentLabels, p, uikit.SegmentedProps{Size: theme.SizeSM})
			})
			if pickedAgent != agentIdx && pickedAgent >= 0 && pickedAgent < len(agentValues) && cb.OnSetAgent != nil {
				cb.OnSetAgent(b, agentValues[pickedAgent])
			}
		}
		// Model and effort: typed explicitly, saved only on click; an unknown stored value is
		// shown as-is and never rewritten while rendering.
		if s.ModelDraftFor != b.ID {
			s.ModelDraft, s.ModelDraftFor = b.Model, b.ID
		}
		modelDetail := "The model " + b.Name + " runs on; leave empty for the agent's default."
		if b.Model != "" {
			modelDetail = "Stored model: " + b.Model + ". Leave empty for the agent's default."
		}
		uikit.SettingRow(c, "Model", modelDetail, nil, p, func() {
			ui.Box(c).Width(220).Children(func() {
				uikit.Input(c.Key("bot-model"), &s.ModelDraft, p, uikit.InputProps{Label: "Model", Placeholder: "Default model"})
			})
			if uikit.Button(c.Key("bot-model-save"), "Save model", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: strings.TrimSpace(s.ModelDraft) == b.Model}).Clicked() && cb.OnSetModel != nil {
				cb.OnSetModel(b, strings.TrimSpace(s.ModelDraft), b.Effort)
			}
		})
	})
}

// renderPermissionsSection is the Permissions group: permission mode and the Active switch.
func renderPermissionsSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Permissions", "", p, func() {
		modeOpts := s.PermissionModesFor(b.Agent)
		modeValues := append([]string(nil), modeOpts...)
		modeLabels := append([]string(nil), modeOpts...)
		storedMode := b.PermissionMode
		if storedMode == "" {
			storedMode = "default"
		}
		modeIdx := slices.Index(modeValues, storedMode)
		if modeIdx < 0 {
			modeLabels = append(modeLabels, storedMode+" (not offered)")
			modeValues = append(modeValues, storedMode)
			modeIdx = len(modeValues) - 1
		}
		pickedMode := modeIdx
		uikit.SettingRow(c, "Permission mode", "How much it may do without asking you. Default asks before every tool call.", nil, p, func() {
			uikit.Segmented(c.Key("bot-perm"), &pickedMode, modeLabels, p, uikit.SegmentedProps{Size: theme.SizeSM})
		})
		if pickedMode != modeIdx && pickedMode >= 0 && pickedMode < len(modeValues) && cb.OnSetPermMode != nil {
			cb.OnSetPermMode(b, modeValues[pickedMode])
		}
			active := !b.Paused
			uikit.SettingRow(c, "Active", "Paused bots take no mail, automation or event.", nil, p, func() {
				if uikit.Switch(c.Key("bot-paused"), &active, p, uikit.SwitchProps{Label: "Toggle paused"}) && cb.OnPause != nil {
					cb.OnPause(b, !active)
				}
		})
	})
}

// renderComputerSection is the Computer group.
func renderComputerSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Computer", "", p, func() {
		hostLabel := "This computer"
		if b.HostID != "" && b.HostID != "local" {
			hostLabel = b.HostID
		}
		detail := "The computer this bot's home folder and agents run on."
		if b.HostID == "" || b.HostID == "local" {
			detail = "This computer. Its home folder and agents run here."
		}
		uikit.SettingRow(c, "Computer", detail, icons.Laptop, p, func() {
			uikit.Tag(c, hostLabel, p, uikit.TagProps{Tone: uikit.ToneNeutral})
		})
	})
}

// renderItemsSection is the Items group (stale-after days).
func renderItemsSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Items", "", p, func() {
		stale := slices.Index(staleDays, b.ItemsStale)
		if stale < 0 {
			stale = 0
		}
		uikit.SettingRow(c, "Stale after (days)", "A planned item nobody touched for this long is marked stale.", nil, p, func() {
			uikit.Segmented(c.Key("items-stale"), &stale, staleDays, p, uikit.SegmentedProps{Size: theme.SizeSM})
		})
		if slices.Contains(staleDays, b.ItemsStale) && staleDays[stale] != b.ItemsStale && cb.OnItemsStale != nil {
			cb.OnItemsStale(b, staleDays[stale])
		}
	})
}

// renderSettingsTail is the rest of the Settings tab: memory, tools, skills, connectors, look
// around, who can ask, shared links and home actions.
func renderSettingsTail(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	renderSoulMemorySections(c, s, b, p, cb)
	renderToolsSection(c, s, b, p, cb)
	renderSkillsSection(c, s, b, p, cb)
	renderSettingsConnectorsSection(c, s, b, p, cb)
	renderLookAroundSection(c, s, b, p, cb)
	RenderWhoCanAskSection(c, s, b, p, cb)
	RenderSharedLinksSection(c, s, b, p, cb)
	renderBotHomeActions(c, s, b, p, cb)
}

// renderSettingsConnectorsSection reuses the Phase 3 connector card renderer inside Settings so a
// bot's connectors can be reviewed (and toggled/tried) without leaving the Settings tab.
func renderSettingsConnectorsSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	uikit.SectionGroup(c, "Connectors", "Places people can reach "+b.Name+", and events that start it.", p, func() {
		if len(d.Connectors) == 0 {
			uikit.SettingRow(c, "No connectors yet", "Open the Connectors tab to add Telegram, Slack, Discord, GitHub, Linear, Google, webhooks or Composio.", nil, p, func() {
				if uikit.Button(c.Key("settings-connectors-open-"+b.ID), "Connectors", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnTab != nil {
					cb.OnTab(TabConnectors)
				}
			})
			return
		}
		for _, e := range d.Connectors {
			e := e
			renderConnectorCard(c, s, b, e, p, cb)
		}
	})
}

var _ = icons.Sparkles
