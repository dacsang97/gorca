package bots

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// Callbacks are what the Bots area asks the shell (and so orcad) to do.
type Callbacks struct {
	LoadItemEvents     func(Bot, Item, func([]ItemEvent, bool, error))
	SearchChats        func(Bot, string, func([]string, int, error))
	RenderCloudWebhook func(*ui.Context, string)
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
	LiveChat                   func(Chat) Chat
	OnTab                      func(tab int)
	RenderFiles                func(*ui.Context, Bot)
	RenderChat                 func(c *ui.Context, bot Bot)
	RenderEditor               func(c *ui.Context, bot Bot, file string)

	OnAnswer       func(bot Bot, item Item, ask int, option, busyKey string)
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
	OnTidyUp       func(bot Bot, on bool, every, at string)
	OnLookOptions  func(bot Bot, updates map[string]any)
	OnUpkeepNow    func(bot Bot)
	SettingsAgents func() map[string]bool
	FolderPath     func(Bot) string
	LoadConnectors func(Bot, bool, func(ConnectorStatus, error))
	OnAddConnector func(Bot, string, string, string, func())
	LoadSkills     func(Bot, func([]string, error))
	LoadSkillScan  func(Bot, func(SkillScan, error))
	OnBindProject  func(Bot, string)
	// OnSidebarLayout keeps the Bots sidebar's folds, sort and order for the next run.
	OnSidebarLayout func(SidebarLayout)
	// OnDiscord calls bots.discord.<method> for the bot; OnMembers replaces who can ask it; OpenURL
	// opens a page in the system browser.
	OnDiscord func(Bot, string, map[string]any, func(map[string]any, error))
	OnMembers func(Bot, []Member)
	OpenURL   func(string)
	// OnReviewSkillProject reads what a project's skills say; OnChangeSkillProject links the
	// project with the digest the owner approved, or unlinks it when the digest is empty.
	OnReviewSkillProject func(Bot, string, func(*SkillProjectReview, error))
	OnChangeSkillProject func(Bot, string, string, func(error))
	LoadTopics           func(Bot, func([]string, error))
	RevealFolder         func(string)
	FileDirty            func(Bot, string) bool
	OnHostMcp            func(bot Bot, on bool)
	OnPause              func(bot Bot, paused bool)
	OnItemsStale         func(bot Bot, days string)
	// RenderRoom draws the open group's chat.
	RenderRoom  func(c *ui.Context, group Group)
	OnOpenFile  func(bot Bot, file string)
	OnCloseFile func()
}

const listWidth = float32(248)

// Render draws the Bots area: the list on the left, the selected bot's page on the right.
func Render(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).Grow(1).FillHeight().MinWidth(0).Background(p.BgChrome).Children(func() {
		if s.HasDetail() {
			if s.GroupID != "" {
				renderGroupDetail(c, s, cb)
				return
			}
			renderDetail(c, s, *s.Selected(), cb)
			return
		}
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
				startImport(s, cb)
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

func renderBotPage(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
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
		case TabSchedules:
			renderSchedules(c, s, b, p, cb)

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
			renderItem(c, s, b, it, cb)
		}
	})
}

func renderItem(c *ui.Context, s *State, b Bot, it Item, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().Padding(12, 10).Gap(8).Radius(theme.RadiusMD).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("#%d", it.Number)).FontSize(theme.FontSM).TextColor(p.TextMuted).Shrink(0)
			ui.Text(c, it.Title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Wrap().Grow(1).MinWidth(0)
			uikit.StatusBadge(c, strings.ReplaceAll(it.Status, "_", " "), statusTone(it.Status), p)
		})
		if it.Description != "" {
			ui.Text(c, it.Description).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap().Selectable()
		}
		if it.WaitingOn != "" {
			ui.Text(c, "Waiting on "+it.WaitingOn).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
		}
		if it.Stale {
			uikit.Tag(c, "Stale", p, uikit.TagProps{Tone: uikit.ToneWarning})
		}
		if it.DoneMeans != "" {
			ui.Text(c, "Done means: "+it.DoneMeans).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		}
		key := fmt.Sprintf("item-%s-%d", b.ID, it.Number)
		text := s.Drafts[key]
		submit := uikit.Input(c.Key(key), &text, p, uikit.InputProps{Label: "Reply to item", Placeholder: "Leave a comment"}).Submitted()
		s.Drafts[key] = text
		busy := s.Busy[key]
		ui.Row(c).FillWidth().Gap(theme.Space2).Wrap().Children(func() {
			if (action(c, key+"-comment", "Reply", p, busy || strings.TrimSpace(text) == "") || submit) && !busy && strings.TrimSpace(text) != "" {
				cb.OnItemChange(b, it, key, text)
			}
			if it.Status != "done" && it.Status != "canceled" && action(c, key+"-done", "Mark done", p, busy) {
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
					key := fmt.Sprintf("answer-%s-%d-%d", b.ID, it.Number, qi)
					if uikit.Button(c.Key(fmt.Sprintf("%s-%d", key, oi)), label, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Disabled: s.Busy[key]}).Clicked() && cb.OnAnswer != nil {
						s.Busy[key] = true
						cb.OnAnswer(b, it, qi, opt, key)
					}
				}
			})
		}
	})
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

func startImport(s *State, cb Callbacks) {
	s.StartNewBot()
	if s.NewBot != nil {
		s.NewBot.Panel = "import"
		if cb.OnImport != nil {
			cb.OnImport()
		}
	}
}
