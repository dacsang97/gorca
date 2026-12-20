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
	LocalActions
	Palette                  theme.Palette
	RailVisible              bool
	Embedded                 bool
	OnOpen, OnEnable, OnBack func()

	OtherAgents                []string
	ScanningAgents, ScanFailed bool
	OnRescan                   func()
	OnRefresh                  func()
	OnSelect                   func(botID string)
	OnTab                      func(tab int)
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
			case s.Page != "":
				renderGroupForm(c, s, p, cb)
				return
			case len(s.Bots) == 0 && s.Loading:
				uikit.EmptyState(c, icons.LoaderCircle, "Loading bots…", "", "", p, nil)
				return
			case len(s.Bots) == 0:
				uikit.EmptyState(c, icons.Bot, "Create your first bot", "Start a chat with a local agent that remembers its work and can run tasks on a schedule.", "New bot", p, func() { s.StartNewBot() })
				return
			}
			if !cb.Embedded {
				ui.Scroll(c).Width(listWidth).FillHeight().Shrink(0).Children(func() { renderList(c, s, p, cb, true) })
				theme.VDivider(c, p.BorderSubtle)
			}
			ui.Column(c).Grow(1).FillHeight().MinWidth(0).Children(func() {
				if s.GroupID != "" {
					renderRoom(c, s, p, cb)
					return
				}
				if b := s.Selected(); b != nil {
					if b.Status == "home_missing" {
						uikit.EmptyState(c, icons.Bot, "Home folder missing", "Restore the local folder before continuing.", "Restore home", p, func() {
							if cb.OnRestore != nil && !s.Busy["restore"] {
								cb.OnRestore(*b)
							}
						})
						return
					}
					if b.Status == "imported" {
						uikit.EmptyState(c, icons.Bot, "Import "+b.Name, "Copy this bot into a local home before starting a chat. The original folder stays untouched.", "Import bot", p, func() {
							if cb.OnRestore != nil && !s.Busy["restore"] {
								cb.OnRestore(*b)
							}
						})
						return
					}
					renderBotPage(c, s, *b, p, cb)
				}
			})
		})
	})
}

func renderTopBar(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	leftPad := float32(16)
	if runtime.GOOS == "darwin" && !cb.Embedded {
		leftPad = 76
		if cb.RailVisible {
			leftPad = 36
		}
	}
	ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(leftPad).PaddingRight(16).Gap(8).
		AlignItems(ui.Center).Shrink(0).DragWindow().Background(p.BgChrome).Children(func() {
		if cb.OnBack != nil && uikit.ActionIcon(c.Key("back-workspace"), icons.ArrowLeft, p, uikit.ActionIconProps{Title: "Back to workspace", BoxSize: theme.ControlSM, GlyphSize: 16}).Clicked() {
			cb.OnBack()
		}
		ui.Text(c, "Bots").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
		if s.ActionError != "" {
			ui.Text(c, s.ActionError).FontSize(theme.FontXS).TextColor(p.Danger).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
		}
		if s.Err != "" {
			ui.Text(c, s.Err).FontSize(theme.FontXS).TextColor(p.Danger).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
		}
		ui.Box(c).Grow(1)
		if s.Page == "" && s.Unavailable == "" {
			if action(c, "import", "Import", p, false) && cb.OnImport != nil {
				s.StartNewBot()
				s.NewBot.Panel = "import"
				cb.OnImport()
			}
			if len(s.Bots) >= 2 && action(c, "group", "New group", p, false) {
				s.openPage("group")
			}
			if len(s.Bots) > 0 && uikit.Button(c.Key("add-bot"), "New bot", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Icon: icons.Plus}).Clicked() {
				s.StartNewBot()
			}
		}
		if uikit.Button(c.Key("bots-refresh"), "Refresh", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Loading: s.Loading}).Clicked() && cb.OnRefresh != nil {
			cb.OnRefresh()
		}
	})
}

func renderList(c *ui.Context, s *State, p theme.Palette, cb Callbacks, active bool) {
	ui.Column(c).FillWidth().Padding(8).Gap(2).Children(func() {
		if !cb.Embedded || s.SearchOpen {
			uikit.Input(c.Key("bot-search"), &s.Search, p, uikit.InputProps{Label: "Search bots and chats", Placeholder: "Search bots and chats", Clearable: true, Variant: uikit.FieldSidebarSearch})
		}
		query := strings.ToLower(strings.TrimSpace(s.Search))
		matches := 0
		for _, g := range s.Groups {
			if !strings.Contains(strings.ToLower(g.Name), query) {
				continue
			}
			matches++
			if action(c, "room-"+g.ID, g.Name+" · Group", p, false) && cb.OnRoom != nil {
				s.Page = ""
				cb.OnRoom(g.ID, "", 0)
				if cb.OnOpen != nil {
					cb.OnOpen()
				}
			}
		}
		for _, b := range s.Bots {
			match := strings.Contains(strings.ToLower(b.Name+" "+b.Agent+" "+b.Specialty), query)
			if !match {
				for _, ch := range s.Detail(b.ID).Chats {
					if strings.Contains(strings.ToLower(ch.Title+" "+ch.LastAsk), query) {
						match = true
						break
					}
				}
			}
			if !match {
				continue
			}
			matches++
			b := b
			row := ui.ButtonBase(c.Key("bot-row-"+b.ID)).FillWidth().Padding(8, 10).Radius(theme.RadiusSM).
				Label(b.Name).Cursor(ui.CursorPointer)
			if active && s.Page == "" && b.ID == s.SelectedID && s.GroupID == "" {
				row.Background(p.BgActive)
			} else if row.Hovered() {
				row.Background(p.FillTertiary)
			}
			row.Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					bg := p.FillTertiary
					if slices.Contains(botTints, b.AvatarColor) {
						bg = theme.Mix(p.BgSidebar, ui.Hex(b.AvatarColor), .28)
					}
					ui.Row(c).Size(28, 28).Radius(theme.RadiusSM).Shrink(0).Background(bg).
						Border(1, p.BorderSubtle).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						if pic := Picture(b.Avatar); pic != nil {
							ui.Image(c, pic).Size(26, 26)
						} else {
							icons.RenderAgentWithOpacity(c, b.Agent, 15, p.TextSecondary, 1)
						}
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, b.Name).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).
							SingleLine().MinWidth(0).Ellipsis("…")
						sub := b.Agent
						if b.Paused {
							sub += " · paused"
						}
						ui.Text(c, sub).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
					})
					if n := s.NeedsYou(b.ID) + s.PendingTools(b.ID); n > 0 {
						uikit.Tag(c, fmt.Sprint(n), p, uikit.TagProps{Tone: uikit.ToneWarning, Round: true, Tabular: true})
					}
				})
			})
			if row.Clicked() && cb.OnSelect != nil {
				s.Page = ""
				cb.OnSelect(b.ID)
				if cb.OnOpen != nil {
					cb.OnOpen()
				}
			}
			if active && s.Page == "" && b.ID == s.SelectedID && s.GroupID == "" && b.Status != "imported" {
				renderChats(c, s, b, p, cb)
			}
		}
		if matches == 0 {
			ui.Text(c, "No matches").FontSize(theme.FontSM).TextColor(p.TextMuted)
		}
	})
}

func renderBotPage(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	ui.Row(c).FillWidth().Padding(12, 16).Gap(12).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, b.Name).FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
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
			if cb.RenderChat != nil {
				if s.ChatID != "" {
					b.ChatSessionID = s.ChatID
					for _, ch := range s.Detail(b.ID).Chats {
						if ch.ID == s.ChatID && ch.Agent != "" {
							b.Agent = ch.Agent
						}
					}
				}
				cb.RenderChat(c, b)
			}
		case TabItems:
			renderItems(c, s, b, p, cb)
		case TabApprovals:
			renderApprovals(c, s, b, p, cb)
		case TabSchedules:
			renderSchedules(c, s, b, p, cb)
		case TabSettings:
			renderSettings(c, s, b, p, cb)
		}
	})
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
	if len(items) == 0 && len(s.Detail(b.ID).Suggestions) == 0 && len(s.Detail(b.ID).Work) == 0 {
		uikit.EmptyState(c, icons.CircleCheck, "No open items", "What "+b.Name+" is doing for you, and what it needs from you, shows here.", "", p, nil)
		return
	}
	page(c, func() {
		for _, x := range s.Detail(b.ID).Suggestions {
			uikit.SettingRow(c, x.Title, x.Why, nil, p, func() {
				for _, act := range []string{"Start", "Dismiss"} {
					if action(c, act+x.ID, act, p, s.Busy[x.ID]) && cb.OnSuggestion != nil {
						cb.OnSuggestion(b, x.ID, strings.ToLower(act))
					}
				}
			})
		}
		for _, w := range s.Detail(b.ID).Work {
			title := w.TaskID
			if title == "" {
				title = w.DispatchID
			}
			uikit.SettingRow(c, title, w.WorkerStatus+" "+w.PR, nil, p, func() {
				if action(c, "work-"+w.DispatchID, "Open chat", p, w.ChatID == "") {
					s.ChatID = w.ChatID
					s.Tab = TabChat
				}
			})
		}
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
				key := fmt.Sprintf("item-%d", it.Number)
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					text := s.Drafts[key]
					submit := uikit.Input(c.Key(key), &text, p, uikit.InputProps{Label: "Reply to item", Placeholder: "Leave a comment", Grow: true}).Submitted()
					s.Drafts[key] = text
					busy := s.Busy[key]
					if (action(c, key+"-comment", "Reply", p, busy || strings.TrimSpace(text) == "") || submit) && !busy && strings.TrimSpace(text) != "" {
						cb.OnItemChange(b, it, key, text)
					}
					if action(c, key+"-done", "Mark done", p, busy) {
						cb.OnItemChange(b, it, key, "")
					}
				})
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
			if s.ToolFor != b.ID {
				s.ToolFor = b.ID
				s.ToolSource = ""
			}
			if b.Agent != "omp" {
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					uikit.Input(c.Key("tool-source"), &s.ToolSource, p, uikit.InputProps{Label: "Tool command or URL", Placeholder: "MCP command or URL", Grow: true})
					if action(c, "add-tool", "Add tool", p, s.Busy["add-tool"] || strings.TrimSpace(s.ToolSource) == "") {
						cb.OnToolAdd(b, strings.TrimSpace(s.ToolSource))
					}
				})
			}
			if len(d.Tools) == 0 {
				uikit.SettingRow(c, "No tools of its own", d.HostMcpNote, nil, p, nil)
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
			if b.LookAroundOn && action(c, "look-now", "Look now", p, s.Busy["look-now"]) && cb.OnLookNow != nil {
				cb.OnLookNow(b)
			}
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

var (
	agents    = []string{"claude", "codex", "omp"}
	permModes = []string{"default", "acceptEdits", "plan"}
	staleDays = []string{"3", "7", "14", "30", "never"}
)

func indexOf(list []string, v string) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return 0
}

func renderSettings(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	page(c, func() {
		uikit.SectionGroup(c, "Bot", "", p, func() {
			picturePicker(c, p, b.Avatar, func(avatar string) {
				if cb.OnPicture != nil {
					cb.OnPicture(b, avatar)
				}
			})
			uikit.SettingRow(c, "Name", "", nil, p, func() {
				ui.Box(c).Width(220).Children(func() {
					uikit.Input(c.Key("bot-name"), &s.NameDraft, p, uikit.InputProps{Label: "Bot name"})
				})
				if uikit.Button(c.Key("bot-rename"), "Rename", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: strings.TrimSpace(s.NameDraft) == "" || s.NameDraft == b.Name}).Clicked() && cb.OnRename != nil {
					cb.OnRename(b, strings.TrimSpace(s.NameDraft))
				}
			})
			agent := indexOf(agents, b.Agent)
			uikit.SettingRow(c, "Agent", "The agent "+b.Name+" runs on. Its chats start again with the new one.", nil, p, func() {
				uikit.Segmented(c.Key("bot-agent"), &agent, agents, p, uikit.SegmentedProps{Size: theme.SizeSM})
			})
			if agents[agent] != b.Agent && indexOf(agents, b.Agent) != agent && cb.OnSetAgent != nil {
				cb.OnSetAgent(b, agents[agent])
			}
			mode := indexOf(permModes, b.PermissionMode)
			uikit.SettingRow(c, "Permission mode", "How much it may do without asking you. Never bypass.", nil, p, func() {
				uikit.Segmented(c.Key("bot-perm"), &mode, permModes, p, uikit.SegmentedProps{Size: theme.SizeSM})
			})
			if permModes[mode] != b.PermissionMode && indexOf(permModes, b.PermissionMode) != mode && cb.OnSetPermMode != nil {
				cb.OnSetPermMode(b, permModes[mode])
			}
			paused := b.Paused
			uikit.SettingRow(c, "Paused", "A paused bot takes no mail, automation or event.", nil, p, func() {
				if uikit.Switch(c.Key("bot-paused"), &paused, p, uikit.SwitchProps{Label: "Paused"}) && cb.OnPause != nil {
					cb.OnPause(b, paused)
				}
			})
		})
		uikit.SectionGroup(c, "Items", "", p, func() {
			stale := indexOf(staleDays, b.ItemsStale)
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
		if rows := s.Detail(b.ID).Memory; len(rows) > 0 {
			uikit.SectionGroup(c, "Memory history", "", p, func() {
				for _, r := range rows {
					var lines []string
					for _, l := range r.Change.Added {
						lines = append(lines, "+ "+l.Line)
					}
					for _, l := range r.Change.Removed {
						lines = append(lines, "− "+l.Line)
					}
					uikit.SettingRow(c, strings.Join(lines, "\n"), "", nil, p, func() {
						if r.Undoable && action(c, "undo-"+r.ID, "Undo", p, s.Busy[r.ID]) && cb.OnUndo != nil {
							cb.OnUndo(b, r.ID)
						}
					})
				}
			})
		}
		uikit.SectionGroup(c, "Tools", "", p, func() {
			host := b.HostMcp
			uikit.SettingRow(c, "Your own MCP servers", "Whether the MCP servers in your own agent setup reach "+b.Name+" too.", nil, p, func() {
				if uikit.Switch(c.Key("hostmcp-"+b.ID), &host, p, uikit.SwitchProps{Label: "Your own MCP servers"}) && cb.OnHostMcp != nil {
					cb.OnHostMcp(b, host)
				}
			})
		})
		uikit.SectionGroup(c, "Remove bot", "Removing this bot keeps its folder on disk.", p, func() {
			if s.Confirm == b.ID {
				if action(c, "cancel-remove", "Cancel", p, false) {
					s.Confirm = ""
				}
				if action(c, "remove", "Confirm removal of "+b.Name, p, s.Busy["remove"]) && cb.OnDelete != nil {
					cb.OnDelete(b)
				}
			} else if action(c, "ask-remove", "Remove bot…", p, false) {
				s.Confirm = b.ID
			}
		})
	})
}
