package bots

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// Callbacks are what the Bots area asks the shell (and so orcad) to do.
type Callbacks struct {
	Palette     theme.Palette
	RailVisible bool

	OnRefresh func()
	OnSelect  func(botID string)
	OnTab     func(tab int)
	// RenderChat draws the bot's Home Chat (the shell's chat pane), opening it when needed.
	RenderChat func(c *ui.Context, bot Bot)
	// RenderEditor draws the open SOUL.md or MEMORY.md editor.
	RenderEditor func(c *ui.Context, bot Bot, file string)

	OnAnswer       func(bot Bot, item Item, ask int, option string)
	OnApproveTool  func(bot Bot, tool Tool)
	OnRemoveTool   func(bot Bot, tool Tool)
	OnRevealKey    func(bot Bot, hook Hook)
	OnNewKey       func(bot Bot, hook Hook)
	OnSetListener  func(bind string)
	OnSetPrecheck  func(bot Bot, auto Automation, command string)
	OnLookAround   func(bot Bot, on bool)
	OnRename       func(bot Bot, name string)
	OnSetAgent     func(bot Bot, agent string)
	OnSetPermMode  func(bot Bot, mode string)
	OnNotification func(bot Bot, key string, on bool)
	OnTidyUp       func(bot Bot, on bool)
	OnHostMcp      func(bot Bot, on bool)
	OnPause        func(bot Bot, paused bool)
	OnItemsStale   func(bot Bot, days string)
	OnOpenFile     func(bot Bot, file string)
	OnCloseFile    func()

	// Phase 2: New bot, templates, avatar, import wizard, delete confirm and home actions.
	OnNewBot           func()
	OnCreateBot        func(draft NewBotDraft)
	OnPickNewBotAvatar func()
	OnListTemplates    func()
	OnSuggestTemplate  func(query string)
	OnImport           func()
	OnImportSources    func()
	OnConfirmImport    func(pick ImportPick, name string)
	OnDeleteBot        func(bot Bot, deleteFolder bool)
	OnRestoreHome      func(bot Bot)
	OnRevealHome       func(bot Bot)
	OnOpenHome         func(bot Bot)
	OnUploadAvatar     func(bot Bot)
	OnSetPurpose       func(bot Bot, purpose string)

	// Connectors tab callbacks (phase 3). Writes fire only from clicks, never on render.
	OnConnectorAddOpen func(bot Bot, open bool)
	OnConnectorCall    func(bot Bot, method string, params map[string]any)
	OnConnectorToggle  func(bot Bot, kind string, on bool)
	OnConnectorRemove  func(bot Bot, kind string)

	// Phase 4: who can ask, access requests, local share links and offer cards.
	OnAddMember           func(bot Bot, member BotMember)
	OnRemoveMember        func(bot Bot, member BotMember)
	OnKeepOnlyMe          func(bot Bot)
	OnDecideAccessRequest func(req AccessRequest, decision string)
	OnPrepareShare        func(bot Bot)
	OnPublishShare        func(bot Bot, candidateID, setupNote string)
	OnUpdateShare         func(bot Bot, share OwnedShare)
	OnStopShare           func(bot Bot, shareID string)
	OnAcceptOffer         func(bot Bot, offer BotOffer)
	OnDismissOffer        func(bot Bot, offer BotOffer)

	// Phase 6: sidebar/tree, chats, home retry, workers/activity, groups, hand-to-bot.
	OnNewGroup         func()
	OnOpenBotChat      func(bot Bot, chat ChatTreeChat)
	OnNewChat          func(bot Bot)
	OnOpenWorker       func(bot Bot, chat ChatTreeChat, worker ChatTreeWorker)
	OnCycleBot         func(delta int)
	OnOpenGroup        func(group BotGroup, threadID string)
	OnKickoffRetry     func(bot Bot)
	OnSendRunAgain     func(bot Bot, chat ChatTreeChat, runID string)
	OnSearchChats      func(bot Bot, query, person string)
	OnMarkChatSeen     func(bot Bot, chatIDs []string)
	OnRenameChat       func(bot Bot, chat ChatTreeChat, title string)
	OnDeleteChat       func(bot Bot, chat ChatTreeChat)
	OnStopChat         func(bot Bot, chat ChatTreeChat)
	OnSteerChat        func(bot Bot, chat ChatTreeChat, text string)
	OnResetChat        func(bot Bot)
	OnOpenWorktree     func(worktreeID string)
	OnLoadGroups       func()
	OnReadGroup        func(groupID, threadID string)
	OnCreateGroup      func(draft GroupDraft)
	OnSelectGroup      func(groupID, threadID string)
	OnSendGroupPost    func(groupID, threadID, text string)
	OnStopGroup        func(groupID, threadID, botID string)
	OnNewThread        func(groupID string)
	OnRenameThread     func(groupID, threadID, title string)
	OnReorderGroup     func(groupID string, sidebarOrder int)
	OnUpdateReplyMode  func(groupID string, revision int, mode BotGroupReplyMode)
	OnDeleteGroup      func(group BotGroup)
	OnSaveGroupMembers func(group BotGroup, name string, botIDs []string)
	OnGroupTurnRows    func(groupID, threadID, operationID string)
	OnLoadGroupItems   func(groupID string)
	OnLoadActivity     func(bot Bot)
	OnOpenURL          func(url string)
	OnHandToBot        func(bot Bot, goal string, newChat bool, source string)
	OnHandToBotOpen    func(bot Bot, source string)
}

const listWidth = float32(248)

// Render draws the Bots area: the list on the left, the selected bot's page on the right.
func Render(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).Grow(1).FillHeight().MinWidth(0).Background(p.BgChrome).Children(func() {
		renderTopBar(c, s, p, cb)
		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Background(p.BgPanel).Radius(theme.RadiusSheet, 0, 0, 0).Clip().Children(func() {
			switch {
			case s.Unavailable != "":
				uikit.EmptyState(c, icons.Bot, "Bots aren't available here", s.Unavailable, "", p, nil)
				return
			case len(s.Bots) == 0 && s.Loading:
				uikit.EmptyState(c, icons.LoaderCircle, "Loading bots…", "", "", p, nil)
				return
			case len(s.Bots) == 0:
				var makeOne func()
				if cb.OnNewBot != nil {
					makeOne = cb.OnNewBot
				}
				uikit.EmptyState(c, icons.Bot, "No bots yet", "Create a bot and tell it what it is for, or bring one over from another app.", "New bot", p, makeOne)
				return
			}
			renderList(c, s, p, cb)
			theme.VDivider(c, p.BorderSubtle)
			ui.Column(c).Grow(1).FillHeight().MinWidth(0).Children(func() {
				if p6 := s.Phase6(); p6.GroupOpen && s.SelectedGroup() != nil {
					renderGroupPage(c, s, *s.SelectedGroup(), p, cb)
					return
				}
				if b := s.Selected(); b != nil {
					renderBotPage(c, s, *b, p, cb)
				}
			})
		})
	})
	renderNewBotModal(c, s, p, cb)
	renderTemplatesModal(c, s, p, cb)
	renderImportModal(c, s, p, cb)
	renderDeleteConfirmModal(c, s, p, cb)
	RenderAccessRequestModal(c, s, p, cb)
	RenderGroupModals(c, s, p, cb)
	RenderHandToBotModal(c, s, p, cb)
}

func renderTopBar(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	leftPad := float32(16)
	if runtime.GOOS == "darwin" {
		leftPad = 76
		if cb.RailVisible {
			leftPad = 36
		}
	}
	ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(leftPad).PaddingRight(16).Gap(8).
		AlignItems(ui.Center).Shrink(0).DragWindow().Background(p.BgChrome).Children(func() {
		ui.Text(c, "Bots").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
		if s.Err != "" {
			ui.Text(c, s.Err).FontSize(theme.FontXS).TextColor(p.Danger).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
		}
		ui.Box(c).Grow(1)
		if s.Unavailable == "" {
			if uikit.Button(c.Key("bots-import"), "Import", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnImport != nil {
				cb.OnImport()
			}
			if uikit.Button(c.Key("bots-new-group"), "New group", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				s.OpenGroupCreate()
			}
			if uikit.Button(c.Key("bots-hand-to-bot"), "Hand to bot…", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnHandToBotOpen != nil && len(s.Bots) > 0 {
				b := s.Bots[0]
				if sel := s.Selected(); sel != nil {
					b = *sel
				}
				cb.OnHandToBotOpen(b, "")
			}
			if uikit.Button(c.Key("bots-new"), "New bot", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() && cb.OnNewBot != nil {
				cb.OnNewBot()
			}
		}
		if uikit.Button(c.Key("bots-refresh"), "Refresh", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Loading: s.Loading}).Clicked() && cb.OnRefresh != nil {
			cb.OnRefresh()
		}
	})
}

func renderList(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	renderBotsTreeList(c, s, p, cb, listWidth, false)
}

func renderBotPage(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	ui.Row(c).FillWidth().Padding(12, 16).Gap(12).AlignItems(ui.Center).Shrink(0).Children(func() {
		renderBotAvatar(c, s, b, 24, p)
		ui.Text(c, b.Name).FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
		if b.Paused {
			uikit.StatusBadge(c, "Paused", uikit.ToneWarning, p)
		}
		ui.Box(c).Grow(1)
		tab := s.Tab
		labels := make([]string, len(TabNames))
		copy(labels, TabNames)
		if n := s.NeedsYou(b.ID); n > 0 {
			labels[TabItems] = fmt.Sprintf("Items (%d)", n)
		}
		if n := s.PendingTools(b.ID); n > 0 {
			labels[TabApprovals] = fmt.Sprintf("Approvals (%d)", n)
		}
		uikit.Segmented(c.Key("bot-tabs"), &tab, labels, p, uikit.SegmentedProps{Size: theme.SizeSM})
		if tab != s.Tab && cb.OnTab != nil {
			cb.OnTab(tab)
		}
	})
	theme.HDivider(c, p.BorderSubtle)
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		switch s.Tab {
		case TabChat:
			if s.Editing != "" && cb.RenderEditor != nil {
				renderEditorBar(c, s, b, p, cb)
				cb.RenderEditor(c, b, s.Editing)
				return
			}
			if len(s.Detail(b.ID).Offers) > 0 {
				ui.Column(c).FillWidth().Shrink(0).Padding(10, 16).Children(func() {
					RenderOfferCards(c, s, b, p, cb)
				})
			}
			renderBotHome(c, s, b, p, cb)
		case TabChats:
			renderChatsTab(c, s, b, p, cb)
		case TabItems:
			renderItems(c, s, b, p, cb)
		case TabAutomations:
			renderPlaceholder(c, "Automations", "Automations that run for "+b.Name+" will show here.", p)
		case TabConnectors:
			renderConnectorsTab(c, s, b, p, cb)
		case TabApprovals:
			renderApprovals(c, s, b, p, cb)
		case TabSettings:
			renderSettings(c, s, b, p, cb)
		}
	})
}

func renderPlaceholder(c *ui.Context, title, note string, p theme.Palette) {
	uikit.EmptyState(c, icons.Bot, title, note, "", p, nil)
}

func renderEditorBar(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	ui.Row(c).FillWidth().Padding(6, 12).Gap(8).AlignItems(ui.Center).Shrink(0).Background(p.BgChrome).Children(func() {
		ui.Text(c, b.Name+" · "+s.Editing).FontSize(theme.FontSM).TextColor(p.TextSecondary)
		if s.Editing == "MEMORY.md" {
			ui.Text(c, "Saving records each change in the bot's memory history (you can undo it).").FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
		}
		ui.Box(c).Grow(1)
		if uikit.Button(c.Key("close-editor"), "Back to chat", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.ChevronLeft}).Clicked() && cb.OnCloseFile != nil {
			cb.OnCloseFile()
		}
	})
	theme.HDivider(c, p.BorderSubtle)
}

func page(c *ui.Context, body func()) {
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(16, 20).Gap(18).MaxWidth(860).Children(body)
	})
}

// ---------- items ----------

func statusTone(st string) uikit.Tone {
	switch st {
	case "needs_you":
		return uikit.ToneWarning
	case "done":
		return uikit.ToneSuccess
	case "waiting":
		return uikit.ToneInfo
	case "canceled":
		return uikit.ToneNeutral
	}
	return uikit.ToneAccent
}

func renderItems(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	items := s.Detail(b.ID).Items
	if len(items) == 0 {
		uikit.EmptyState(c, icons.CircleCheck, "No open items", "What "+b.Name+" is doing for you, and what it needs from you, shows here.", "", p, nil)
		return
	}
	page(c, func() {
		for _, it := range items {
			it := it
			ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Radius(theme.RadiusMD).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf("#%d", it.Number)).FontSize(theme.FontSM).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, it.Title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Wrap().Grow(1).MinWidth(0)
					uikit.StatusBadge(c, strings.ReplaceAll(it.Status, "_", " "), statusTone(it.Status), p)
				})
				if it.DoneMeans != "" {
					ui.Text(c, "Done means: "+it.DoneMeans).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
				}
				if it.Status != "needs_you" {
					return
				}
				for qi, q := range it.Questions {
					qi, q := qi, q
					ui.Text(c, q.Text).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
					ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
						for oi, opt := range q.Options {
							label := opt
							variant := uikit.BtnDefault
							if q.Recommended == oi+1 {
								label += " (recommended)"
								variant = uikit.BtnPrimary
							}
							key := fmt.Sprintf("answer-%s-%d-%d-%d", b.ID, it.Number, qi, oi)
							if uikit.Button(c.Key(key), label, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Loading: s.Busy[key]}).Clicked() && cb.OnAnswer != nil {
								s.Busy[key] = true
								cb.OnAnswer(b, it, qi, opt)
							}
						}
					})
				}
			})
		}
	})
}

// ---------- approvals ----------

func renderApprovals(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	noDesktop := !s.IsDesktop // orcad does not know this GOrca as the owner's app: it would refuse each of these
	page(c, func() {
		if noDesktop {
			uikit.SectionGroup(c, "Use your paired phone", NoDesktopNote, p, func() {})
		}
		uikit.SectionGroup(c, "Tools", "A command's tool the bot proposed, or one added from a terminal, runs only once you approve it here. On macOS, Orca asks you to confirm the command it will run.", p, func() {
			if len(d.Tools) == 0 {
				uikit.SettingRow(c, "No tools of its own", "Add one with `orca bot tools add <url|command> --bot "+b.Name+"`.", nil, p, nil)
			}
			for _, t := range d.Tools {
				t := t
				detail := t.Detail
				if len(t.Env) > 0 {
					detail += " · env: " + strings.Join(t.Env, ", ")
				}
				if t.Remote && t.SignIn && !t.SignedIn {
					detail += " · needs sign-in"
				}
				uikit.SettingRow(c, t.Name, detail, icons.Sparkles, p, func() {
					if t.Pending {
						key := "approve-" + b.ID + "-" + t.Name
						if uikit.Button(c.Key(key), "Approve", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Loading: s.Busy[key], Disabled: noDesktop}).Clicked() && cb.OnApproveTool != nil {
							s.Busy[key] = true
							cb.OnApproveTool(b, t)
						}
					} else {
						uikit.Tag(c, "on", p, uikit.TagProps{Tone: uikit.ToneSuccess})
					}
					if uikit.Button(c.Key("remove-"+b.ID+"-"+t.Name), "Remove", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnRemoveTool != nil {
						cb.OnRemoveTool(b, t)
					}
				})
			}
			if d.HostMcpNote != "" {
				uikit.SettingRow(c, "Your own MCP servers", d.HostMcpNote, nil, p, nil)
			}
		})

		uikit.SectionGroup(c, "Prechecks", "A precheck is a shell command that runs as you before an automation starts, outside any agent's permission mode. Orca asks you to confirm it.", p, func() {
			if len(d.Automations) == 0 {
				uikit.SettingRow(c, "No automations", "", nil, p, nil)
			}
			for _, a := range d.Automations {
				a := a
				draft, ok := s.PrecheckDrafts[a.ID]
				if !ok {
					draft = a.Precheck
				}
				uikit.SettingRow(c, a.Name, "", nil, p, func() {
					ui.Box(c).Width(280).Children(func() {
						uikit.Input(c.Key("precheck-"+a.ID), &draft, p, uikit.InputProps{Placeholder: "No precheck", Label: "Precheck for " + a.Name})
					})
					s.PrecheckDrafts[a.ID] = draft
					key := "precheck-set-" + a.ID
					if uikit.Button(c.Key(key), "Set", p, uikit.ButtonProps{Size: theme.SizeSM, Loading: s.Busy[key], Disabled: draft == a.Precheck || noDesktop}).Clicked() && cb.OnSetPrecheck != nil {
						s.Busy[key] = true
						cb.OnSetPrecheck(b, a, draft)
					}
				})
			}
		})

		uikit.SectionGroup(c, "Webhooks", "A webhook's key is shown once, on your click; Orca asks you to confirm first.", p, func() {
			if len(d.Hooks) == 0 {
				uikit.SettingRow(c, "No webhooks", "", nil, p, nil)
			}
			for _, h := range d.Hooks {
				h := h
				title := h.AutomationName
				if title == "" {
					title = h.HookID
				}
				detail := h.HookID + " · " + h.State
				if k := s.Revealed[h.HookID]; k != "" {
					detail += " · key: " + k
				}
				if k := s.NewKeys[h.HookID]; k != "" {
					detail += " · new key: " + k
				}
				uikit.SettingRow(c, title, detail, nil, p, func() {
					if uikit.Button(c.Key("reveal-"+h.HookID), "Show key", p, uikit.ButtonProps{Size: theme.SizeSM, Loading: s.Busy["reveal-"+h.HookID], Disabled: noDesktop}).Clicked() && cb.OnRevealKey != nil {
						s.Busy["reveal-"+h.HookID] = true
						cb.OnRevealKey(b, h)
					}
					if uikit.Button(c.Key("newkey-"+h.HookID), "New key", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Loading: s.Busy["newkey-"+h.HookID], Disabled: noDesktop}).Clicked() && cb.OnNewKey != nil {
						s.Busy["newkey-"+h.HookID] = true
						cb.OnNewKey(b, h)
					}
				})
			}
			l := d.Listener
			if s.ListenerDraft == "" {
				s.ListenerDraft = l.Bind
			}
			detail := "Where webhook calls arrive. Off loopback, Orca asks you to confirm."
			if l.Error != "" {
				detail += " · " + l.Error
			}
			uikit.SettingRow(c, "Listener", detail, nil, p, func() {
				ui.Box(c).Width(200).Children(func() {
					uikit.Input(c.Key("listener-bind"), &s.ListenerDraft, p, uikit.InputProps{Placeholder: "127.0.0.1:8787", Label: "Listener address"})
				})
				if uikit.Button(c.Key("listener-set"), "Move", p, uikit.ButtonProps{Size: theme.SizeSM, Loading: s.Busy["listener"], Disabled: s.ListenerDraft == l.Bind || noDesktop}).Clicked() && cb.OnSetListener != nil {
					s.Busy["listener"] = true
					cb.OnSetListener(s.ListenerDraft)
				}
			})
		})

		uikit.SectionGroup(c, "Look around", "A few times a day, "+b.Name+" looks around (reading only) and lists next steps for you. It uses your agent's usage.", p, func() {
			on := b.LookAroundOn
			uikit.SettingRow(c, "Look around", lookAroundDetail(b), nil, p, func() {
				if uikit.Switch(c.Key("lookaround-"+b.ID), &on, p, uikit.SwitchProps{Label: "Look around"}) && cb.OnLookAround != nil {
					cb.OnLookAround(b, on)
				}
			})
		})
	})
}

func lookAroundDetail(b Bot) string {
	if !b.LookAroundOn {
		return "Off"
	}
	if b.LookAroundAt == "" {
		return "Every 4 hours on weekdays"
	}
	return strings.ReplaceAll(b.LookAroundAt, "-", " ")
}

// ---------- settings ----------

var staleDays = []string{"3", "7", "14", "30", "never"}

func renderSettings(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	page(c, func() {
		uikit.SectionGroup(c, "Bot", "", p, func() {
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
			uikit.SettingRow(c, "Picture", "Upload a PNG, JPEG or WebP picture (up to 2 MB); GOrca crops it square.", nil, p, func() {
				renderBotAvatar(c, s, b, 32, p)
				if uikit.Button(c.Key("bot-avatar-upload"), "Upload picture", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnUploadAvatar != nil {
					cb.OnUploadAvatar(b)
				}
			})
			// Choices come from bots.agentChoices in state. A stored value the choices do not
			// offer stays selected read-only; only a click on another option writes it.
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
			paused := b.Paused
			uikit.SettingRow(c, "Paused", "A paused bot takes no mail, automation or event.", nil, p, func() {
				if uikit.Switch(c.Key("bot-paused"), &paused, p, uikit.SwitchProps{Label: "Paused"}) && cb.OnPause != nil {
					cb.OnPause(b, paused)
				}
			})
		})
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
		uikit.SectionGroup(c, "Notifications", "", p, func() {
			for _, n := range []struct{ key, title string }{
				{"needsPermission", "When it needs your permission"},
				{"taskComplete", "When it finishes"},
				{"couldNotFinish", "When it could not finish"},
			} {
				n := n
				on := b.Notifications[n.key]
				uikit.SettingRow(c, n.title, "", nil, p, func() {
					if uikit.Switch(c.Key("notif-"+n.key), &on, p, uikit.SwitchProps{Label: n.title}) && cb.OnNotification != nil {
						cb.OnNotification(b, n.key, on)
					}
				})
			}
		})
		uikit.SectionGroup(c, "Memory", "SOUL.md is who it is; MEMORY.md what it keeps. Saving MEMORY.md records each line you add or remove in its history.", p, func() {
			tidy := b.TidyUpOn
			uikit.SettingRow(c, "Nightly tidy-up", "Moves old or detailed lines out of MEMORY.md (you can undo it).", nil, p, func() {
				if uikit.Switch(c.Key("tidyup-"+b.ID), &tidy, p, uikit.SwitchProps{Label: "Nightly tidy-up"}) && cb.OnTidyUp != nil {
					cb.OnTidyUp(b, tidy)
				}
			})
			uikit.SettingRow(c, "Soul and memory", "", nil, p, func() {
				for _, f := range []string{"SOUL.md", "MEMORY.md"} {
					f := f
					if uikit.Button(c.Key("open-"+f), "Open "+f, p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnOpenFile != nil {
						cb.OnOpenFile(b, f)
					}
				}
			})
		})
		uikit.SectionGroup(c, "Tools", "", p, func() {
			host := b.HostMcp
			uikit.SettingRow(c, "Your own MCP servers", "Whether the MCP servers in your own agent setup reach "+b.Name+" too.", nil, p, func() {
				if uikit.Switch(c.Key("hostmcp-"+b.ID), &host, p, uikit.SwitchProps{Label: "Your own MCP servers"}) && cb.OnHostMcp != nil {
					cb.OnHostMcp(b, host)
				}
			})
		})
		RenderWhoCanAskSection(c, s, b, p, cb)
		RenderSharedLinksSection(c, s, b, p, cb)
		renderBotHomeActions(c, s, b, p, cb)
	})
}
