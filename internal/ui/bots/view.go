package bots

import (
	"runtime"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Callbacks are what the Bots area shows besides its State, and what it asks the
// shell (and so orcad) to do. The functions returning a value are followed; the
// Render ones run once for each thing they show.
type Callbacks struct {
	LoadItemEvents            func(Bot, Item, func([]ItemEvent, bool, error))
	LoadClosedItems           func(Bot, string, func([]Item, string, error))
	SearchChats               func(Bot, string, func([]string, int, error))
	RenderCloudWebhooksNotice func()
	RenderCloudWebhook        func(string)
	LoadWebhookCalls          func(Bot, string, func([]HookCall, error))
	CheckWebhook              func(Bot, string, bool, func(string, error))
	CopyWebhookValue          func(Bot, string, string, bool, func() bool, func())
	// Mentions is who "@" offers in an item's comment box: every bot but botID; nil when bots
	// are off.
	Mentions func(botID string) []uikit.MentionCandidate
	LocalActions
	Palette                  theme.Palette
	RailVisible              func() bool
	Embedded                 func() bool
	OnOpen, OnEnable, OnBack func()

	OtherAgents                func() []string
	ScanningAgents, ScanFailed func() bool
	OnRescan                   func()
	OnRefresh                  func()
	OnSelect                   func(botID string)
	LiveChat                   func(Chat) Chat
	HostUnavailable            func(machineID string) string
	OnRevealAsk                func(Bot, Chat) // brings the open prompt of a chat being opened into view
	OnTab                      func(tab int)
	RenderFiles                func(Bot)
	RenderChat                 func(bot Bot)
	RenderEditor               func(bot Bot, file string)

	OnAnswer      func(bot Bot, item Item, ask int, option, busyKey string)
	OnApproveTool func(bot Bot, tool Tool)
	OnRemoveTool  func(bot Bot, tool Tool)
	OnSetPrecheck func(bot Bot, auto Automation, command string)
	OnLookAround  func(bot Bot, on bool)
	OnRename      func(bot Bot, name string)
	OnSetAgent    func(bot Bot, agent string)
	OnSetBotSetup func(bot Bot, agent string, launch *BotLaunch)
	ItemKeys      *ItemKeys

	// SkipAgentSwitchConfirm: the owner turned off the question before a bot's agent is switched.
	SkipAgentSwitchConfirm func() bool
	OnSetPermMode          func(bot Bot, mode string)
	OnOpenAgentSettings    func()
	AgentModels            func(machineID, agent string) tabstrip.LauncherModels
	HostPermissions        func(machineID string) (orcarpc.AgentPermissions, bool)
	OnNotification         func(bot Bot, key string, on bool)
	OnTidyUp               func(bot Bot, on bool, every, at string)
	OnLookOptions          func(bot Bot, updates map[string]any)
	OnUpkeepNow            func(bot Bot)
	SettingsAgents         func() map[string]bool
	FolderPath             func(Bot) string
	LoadConnectors         func(Bot, bool, func(ConnectorStatus, error))
	OnAddConnector         func(Bot, string, string, string, func())
	LoadSkills             func(Bot, func([]string, error))
	LoadSkillScan          func(Bot, func(SkillScan, error))
	OnBindProject          func(Bot, string)
	// OnSidebarLayout keeps the Bots sidebar's folds, sort and order for the next run.
	OnSidebarLayout func(SidebarLayout)
	// OnDiscord calls bots.discord.<method> for the bot; OnMembers replaces who can ask it; OpenURL
	// opens a page in the system browser.
	OnDiscord func(Bot, string, map[string]any, func(map[string]any, error))
	OnMembers func(Bot, []Member)
	OpenURL   func(string)
	// OnLink opens a link in the text of one of the bot's items.
	OnLink func(Bot, string)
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
	// RenderRoom makes the open group's chat; it is made anew for another group.
	RenderRoom  func(group Group)
	OnOpenFile  func(bot Bot, file string)
	OnCloseFile func()
}

const listWidth = float32(248)

// What the area shows while no bot's page does.
const (
	showNothing = iota
	showUnavailable
	showGroupForm
	showLoading
	showNone
	showBotMissing
	showBotImported
)

// overviewPage is what the area is about: another page is made anew.
type overviewPage struct {
	kind int
	id   string
}

// browsing pages sit beside the list of bots.
func (o overviewPage) browsing() bool { return o.kind == showNothing || o.kind >= showBotMissing }

func (s *State) overviewPage() overviewPage {
	switch {
	case s.Unavailable != "":
		return overviewPage{kind: showUnavailable}
	case s.Page != "":
		return overviewPage{showGroupForm, s.EditGroup.ID}
	case len(s.Bots) == 0 && s.Loading:
		return overviewPage{kind: showLoading}
	case len(s.Bots) == 0:
		return overviewPage{kind: showNone}
	}
	if b := s.Selected(); b != nil {
		switch b.Status {
		case "home_missing":
			return overviewPage{showBotMissing, b.ID}
		case "imported":
			return overviewPage{showBotImported, b.ID}
		}
	}
	return overviewPage{}
}

// Render draws the Bots area: the list on the left, the selected bot's page on the right.
func Render(s *State, cb Callbacks) {
	v := newView(s, cb)
	type target struct {
		id    string
		group bool
	}
	open := rx.Derive(func() target {
		switch {
		case !s.HasDetail():
			return target{}
		case s.GroupID != "":
			return target{s.GroupID, true}
		}
		return target{id: s.SelectedID}
	}, &s.Rev)
	ui.Column().Style(style.Grow(1), style.Height(style.Fill), style.MinWidth(0), style.Background(v.p.BgChrome)).Children(func() {
		ui.DynamicOn(open.Get, func(at target) {
			switch {
			case at.group:
				v.groupDetail()
			case at.id == "":
				v.overview()
			default:
				v.aboutID(at.id).page()
			}
		})
	})
}

// aboutID is about for a bot of the list. A bot leaving the list keeps its last
// look until its page goes.
func (v *view) aboutID(id string) *view {
	last := Bot{ID: id}
	return v.about(func() Bot {
		if b := v.s.byID(id); b != nil {
			last = *b
		}
		return last
	})
}

func (v *view) overview() {
	s, p := v.s, v.p
	v.topBar()
	page := rx.Derive(s.overviewPage, &s.Rev)
	ui.Row().Style(fill, style.Grow(1), style.MinHeight(0), style.Background(p.BgPanel), style.Overflow(style.Clip), style.Radius(theme.RadiusSheet, 0, 0, 0)).Children(func() {
		ui.Show(func() bool { return page.Get().browsing() }, func() {
			ui.Show(rx.Not(v.cb.Embedded), func() {
				ui.ScrollView().Style(style.Width(listWidth), style.Height(style.Fill), style.NoShrink(true)).Children(func() { v.list(uikit.Yes) })
				theme.VDivider(p.BorderSubtle)
			})
			ui.Column().Style(style.Grow(1), style.Height(style.Fill), style.MinWidth(0)).Children(func() { ui.DynamicOn(page.Get, v.overviewBody) })
		}, func() { ui.DynamicOn(page.Get, v.overviewBody) })
	})
}

func (v *view) overviewBody(at overviewPage) {
	s, p := v.s, v.p
	restore := func() {
		if b := s.byID(at.id); b != nil && v.cb.OnRestore != nil && !s.Busy["restore"] {
			v.change(func() { v.cb.OnRestore(*b) })
		}
	}
	switch at.kind {
	case showUnavailable:
		uikit.EmptyState(icons.Bot, "Bots aren't available here", v.read(func() string { return s.Unavailable }), "", p, nil)
	case showGroupForm:
		v.groupForm()
	case showLoading:
		uikit.EmptyState(icons.LoaderCircle, "Loading bots…", "", "", p, nil)
	case showNone:
		uikit.EmptyState(icons.Bot, "Create your first bot", "Start a chat with a local agent that remembers its work and can run tasks on a schedule.", "New bot", p, func() { v.change(s.StartNewBot) })
	case showBotMissing:
		uikit.EmptyState(icons.Bot, "Home folder missing", "Restore the local folder before continuing.", "Restore home", p, restore)
	case showBotImported:
		bot := v.aboutID(at.id).bot
		uikit.EmptyState(icons.Bot, func() string { return "Import " + bot().Name }, "Copy this bot into a local home before starting a chat. The original folder stays untouched.", "Import bot", p, restore)
	}
}

func (v *view) topBar() {
	s, p, cb := v.s, v.p, v.cb
	leftPad := func() float32 {
		if runtime.GOOS != "darwin" || rx.On(cb.Embedded) {
			return 16
		}
		return choose[float32](rx.On(cb.RailVisible), 36, 76)
	}
	problem := func(get func() string) {
		text := v.read(get)
		ui.Show(func() bool { return text() != "" }, func() {
			ui.Text(text).Style(style.FontSize(theme.FontXS), style.TextColor(p.Danger), oneLine, style.Shrink(1), style.MinWidth(0))
		})
	}
	ui.Row().Style(fill, style.Height(theme.HeaderH), style.Padding(0, 16, 0, 0), style.PaddingLeft(leftPad), style.Gap(8), style.Align(style.Center), style.NoShrink(true), style.Background(p.BgChrome)).DragWindow().Children(func() {
		if cb.OnBack != nil {
			uikit.ActionIcon(icons.ArrowLeft, p, uikit.ActionIconProps{Title: "Back to workspace", BoxSize: theme.ControlSM, GlyphSize: 16}).
				Key("back-workspace").OnClick(cb.OnBack)
		}
		ui.Text("Bots").Style(style.FontSize(theme.FontBase), semibold, style.TextColor(p.TextPrimary))
		// Page and group sheets already show a structured dismissible banner for ActionError/Err.
		problem(func() string {
			if s.HasDetail() || s.NewBot != nil {
				return ""
			}
			return FormatActionProblem(s.Selected(), "", s.ActionError).Short()
		})
		problem(func() string {
			if s.HasDetail() {
				return ""
			}
			return FormatActionProblem(s.Selected(), "", s.Err).Short()
		})
		ui.Box().Style(style.Grow(1))
		ui.Show(v.read(func() bool { return s.Page == "" && s.Unavailable == "" }), func() {
			v.action("import", "Import", nil, func() {
				if cb.OnImport != nil {
					v.startImport()
				}
			})
			ui.Show(v.read(func() bool { return len(s.Bots) >= 2 }), func() {
				v.action("group", "New group", nil, func() { s.openPage("group") })
			})
			ui.Show(v.read(func() bool { return len(s.Bots) > 0 }), func() {
				uikit.Button("New bot", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Icon: icons.Plus}).
					Key("add-bot").OnClick(func() { v.change(s.StartNewBot) })
			})
		})
		uikit.Button("Refresh", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Loading: v.read(func() bool { return s.Loading })}).
			Key("bots-refresh").OnClick(func() {
			if cb.OnRefresh != nil {
				cb.OnRefresh()
			}
		})
	})
}

// startImport opens the new bot's dialog on the bots found on this computer.
func (v *view) startImport() {
	v.s.StartNewBot()
	if d := v.s.NewBot; d != nil {
		d.Panel = "import"
		if v.cb.OnImport != nil {
			v.cb.OnImport()
		}
	}
}

// scrollPage lays out a page of sections, one under the other.
func scrollPage(body func()) {
	ui.ScrollView().Style(fill, style.Height(style.Fill)).Children(func() {
		ui.Column().Style(fill, style.Padding(16, 20), style.Gap(18), style.MaxWidth(860)).Children(body)
	})
}

var (
	agents    = []string{"claude", "codex", "antigravity", "pi", "omp"}
	staleDays = []string{"3", "7", "14", "30", "never"}
)
