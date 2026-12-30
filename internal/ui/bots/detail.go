package bots

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// DetailPanel belongs to Bots. Changing its split or tab leaves Projects alone.
type DetailPanel struct {
	// member is the bot whose details a group's panel shows, "" for the group's own.
	member                 string
	people                 peopleDraft
	activity               *itemActivity
	walk                   *itemWalk
	returnItem             int
	returnWalk             *itemWalk
	history                *historySearch
	prefs                  botPreferences
	Hidden                 bool
	split                  *ui.Signal[float32] // percent of the room the panel takes
	owner, search          string
	itemSearch             string
	itemSearchOpen         bool
	tab, item              int
	settings, needsOnly    bool
	focusHome              bool
	folded                 map[string]bool
	groupRows              map[string]int
	descOpen               map[int]bool
	commentOpen            map[int64]bool
	otherDrafts            map[string]string
	checkedDrafts          map[string]uint16
	hideReplyMark          map[int]bool
	strip                  *tabstrip.State
	open, files            []string
	automation, suggestion string
	// itemBot has the item a link opened, which a group's panel shows as its own.
	itemBot string
	// linked is that item while the bot's list lacks it (a closed item) or has it older.
	linked *Item
}

func newDetailPanel() DetailPanel {
	return DetailPanel{split: ui.NewSignal[float32](33.5), strip: tabstrip.NewState()}
}

// own makes the panel owner's: a bot's id, or "group:" and a group's. Another owner starts afresh.
func (d *DetailPanel) own(owner string) {
	if d.owner != owner {
		d.prefs.generator.stop()
		*d = DetailPanel{owner: owner, Hidden: d.Hidden, split: d.split, strip: tabstrip.NewState()}
	}
}

func (s *State) HasDetail() bool {
	if s.Page != "" || s.Unavailable != "" {
		return false
	}
	if s.GroupID != "" {
		return true
	}
	b := s.Selected()
	return b != nil && b.Status != "imported" && b.Status != "home_missing"
}

// page is one bot's page: its tabs, what the open one shows, and the bot's panel.
func (v *view) page() {
	s, p := v.s, v.p
	s.Panel.own(v.botID)
	rawProblem := v.read(func() string { return cmp.Or(strings.TrimSpace(s.ActionError), strings.TrimSpace(s.Err)) })
	notice := rx.Derive(func() ActionNotice {
		raw := rawProblem()
		if raw == "" {
			return ActionNotice{}
		}
		b := v.bot()
		return FormatActionProblem(&b, "", raw)
	}, &s.Rev)
	v.split(v.tabs, func() {
		ui.DynamicOn(func() uikit.Tone {
			if rawProblem() == "" {
				return -1
			}
			return notice.Get().Tone
		}, func(tone uikit.Tone) {
			if tone < 0 {
				return
			}
			var onDismiss func()
			if strings.TrimSpace(s.ActionError) != "" {
				onDismiss = func() {
					v.change(func() { s.ActionError = "" })
				}
			}
			uikit.Alert(
				func() string { return notice.Get().Title },
				p,
				uikit.AlertProps{
					Tone:        tone,
					Flush:       true,
					Description: func() string { return notice.Get().Description },
					OnDismiss:   onDismiss,
				},
			)
		})
		v.tabBody()
	}, v.rightPanel)
}

// split is a bot's or a group's place in the window: its tabs over its page, and its right panel
// beside them.
func (v *view) split(tabs, page, panel func()) {
	d, p := &v.s.Panel, v.p
	hidden := v.read(func() bool { return d.Hidden })
	p.PaneSplit(ui.SplitPercent, d.split, func() {
		ui.Column().Style(fill, style.Height(style.Fill), style.MinWidth(0), style.Background(p.BgBase)).Children(func() {
			tabs()
			ui.Column().Style(fill, style.Height(style.Fill), style.MinHeight(0), style.MinWidth(0), style.Background(p.BgPanel), style.Overflow(style.Clip), style.Radius(theme.RadiusSheet, 0, 0, 0)).Children(page)
		})
	}, func() {
		// A hidden panel follows nothing and takes no keys.
		ui.Show(rx.Not(hidden), panel)
	}).Second().Collapsed(hidden).Limits(ui.SplitLimits{FirstMin: 280, SecondMin: 280, SecondMax: 520}).Style(style.MinWidth(0))
}

// chatTarget is the chat a page shows: another one mounts another chat.
type chatTarget struct{ session, agent, workspace string }

// tabTarget is what the open tab shows.
type tabTarget struct {
	tab  int
	file string
	chat chatTarget
}

func (v *view) tabTarget() tabTarget {
	s, b := v.s, v.bot()
	s.Rev.Track()
	switch {
	case s.Tab != TabChat:
		return tabTarget{tab: s.Tab}
	case s.Editing != "" && v.cb.RenderEditor != nil:
		return tabTarget{file: s.Editing}
	}
	chat := chatTarget{b.ChatSessionID, b.Agent, b.WorkspaceID}
	if s.ChatID != "" {
		chat.session = s.ChatID
		for _, ch := range s.Detail(b.ID).Chats {
			if ch.ID == s.ChatID && ch.Agent != "" {
				chat.agent = ch.Agent
			}
		}
		for _, w := range s.Detail(b.ID).Work {
			if w.SessionID == s.ChatID {
				if w.Agent != "" {
					chat.agent = w.Agent
				}
				if w.WorktreeID != "" {
					chat.workspace = w.WorktreeID
				}
				break
			}
		}
	}
	return tabTarget{chat: chat}
}

func (v *view) tabBody() {
	ui.Column().Style(fill, style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.DynamicOn(ui.NewMemo(v.tabTarget).Get, func(at tabTarget) {
			b := ui.Untrack(v.bot)
			switch {
			case at.tab == TabItems:
				v.items()
			case at.tab == TabSchedules:
				v.schedules()
			case at.file != "":
				v.editorBar(at.file)
				v.cb.RenderEditor(b, at.file)
			case at.tab == TabChat && v.cb.RenderChat != nil:
				b.ChatSessionID, b.Agent, b.WorkspaceID = at.chat.session, at.chat.agent, at.chat.workspace
				v.cb.RenderChat(b)
			}
		})
	})
}

func (v *view) editorBar(file string) {
	p := v.p
	ui.Row().Style(fill, style.Padding(6, 12), style.Gap(8), style.Align(style.Center), style.NoShrink(true), style.Background(p.BgChrome)).Children(func() {
		ui.Text(func() string { return v.bot().Name + " · " + file }).Style(v.small(p.TextSecondary))
		if file == "MEMORY.md" {
			ui.Text("Saving records each change in the bot's memory history (you can undo it).").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), oneLine, style.Shrink(1), style.MinWidth(0))
		}
		ui.Box().Style(style.Grow(1))
		uikit.Button("Back to chat", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.ChevronLeft}).
			Key("close-editor").OnClick(func() {
			if v.cb.OnCloseFile != nil {
				v.change(v.cb.OnCloseFile)
			}
		})
	})
	theme.HDivider(p.BorderSubtle)
}

const pageTab = "bot-page" // the tab of Items or Automations

func (v *view) homeTab() string { return "home-" + v.botID }

// leaf is the page's tabs: the Home Chat, the open chats and files, then the page shown.
func (v *view) leaf() splittree.Node {
	s, d, b := v.s, &v.s.Panel, v.bot()
	s.Rev.Track()
	leaf := splittree.Node{PaneID: "bot-" + b.ID, Tabs: []splittree.Tab{{ID: v.homeTab(), Kind: splittree.TabChat, Title: "Home", SessionID: b.ChatSessionID, Agent: b.Agent}}}
	for _, ch := range v.chatTabs() {
		if ch.ID == s.ChatID {
			leaf.ActiveTab = len(leaf.Tabs)
		}
		leaf.Tabs = append(leaf.Tabs, splittree.Tab{ID: ch.ID, Kind: splittree.TabChat, SessionID: ch.ID, Title: chatLabel(b, ch), Agent: ch.Agent})
	}
	for _, file := range d.files {
		if file == s.Editing {
			leaf.ActiveTab = len(leaf.Tabs)
		}
		dirty := v.cb.FileDirty != nil && v.cb.FileDirty(b, file)
		leaf.Tabs = append(leaf.Tabs, splittree.Tab{ID: "file-" + file, Kind: splittree.TabEditor, Title: path.Base(file), FilePath: file, Dirty: dirty})
	}
	if s.Tab != TabChat {
		leaf.ActiveTab = len(leaf.Tabs)
		leaf.Tabs = append(leaf.Tabs, splittree.Tab{ID: pageTab, Kind: splittree.TabEditor, Title: TabNames[s.Tab]})
	}
	return leaf
}

// chatTabs are the bot's chats that have a tab after Home: every chat it lists, oldest first so
// a tab keeps its place while chats come and go, then a chat just opened that the list does not
// hold yet. A chat whose tab was closed here has none until it shows again.
func (v *view) chatTabs() []Chat {
	s, d, b := v.s, &v.s.Panel, v.bot()
	var tabs []Chat
	for _, ch := range s.Detail(b.ID).Chats {
		if !ch.Home && ch.listed() {
			tabs = append(tabs, ch)
		}
	}
	slices.SortStableFunc(tabs, func(a, b Chat) int {
		if a.CreatedAt != b.CreatedAt {
			return cmp.Compare(a.CreatedAt, b.CreatedAt)
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, id := range d.open {
		if !slices.ContainsFunc(tabs, func(ch Chat) bool { return ch.ID == id }) {
			ch := Chat{ID: id, Agent: b.Agent}
			for _, w := range s.Detail(b.ID).Work {
				if w.SessionID == id {
					wTitle := w.Title
					if wTitle == "" {
						wTitle = w.TaskID
					}
					if wTitle == "" {
						wTitle = w.DispatchID
					}
					ch.Title = "Worker · " + wTitle
					if w.Agent != "" {
						ch.Agent = w.Agent
					}
					break
				}
			}
			tabs = append(tabs, ch)
		}
	}
	return slices.DeleteFunc(tabs, func(ch Chat) bool { return s.closedTabs[ch.ID] && ch.ID != s.ChatID })
}

// ForgetChat drops a chat that is gone for good: its tab, and the page if it shows the chat.
func (s *State) ForgetChat(botID, chatID string) {
	s.Panel.open = slices.DeleteFunc(s.Panel.open, func(id string) bool { return id == chatID })
	delete(s.closedTabs, chatID)
	if d := s.Details[botID]; d != nil {
		d.Chats = slices.DeleteFunc(slices.Clone(d.Chats), func(ch Chat) bool { return ch.ID == chatID })
	}
	if s.SelectedID == botID && s.ChatID == chatID {
		s.ChatID = ""
	}
	s.Rev.Touch()
}

// keepOpen gives what shows a tab, which stays after another one shows.
func (v *view) keepOpen(tabs *[]string, shown func() string) {
	ui.Watch(v.read(shown), func(id, _ string) {
		if id != "" && !slices.Contains(*tabs, id) {
			v.change(func() { *tabs = append(*tabs, id) })
		}
	})
}

func (v *view) tabs() {
	s, d, cb := v.s, &v.s.Panel, v.cb
	v.keepOpen(&d.open, func() string { return s.ChatID })
	// A chat that shows again has its tab again.
	ui.Watch(v.read(func() string { return s.ChatID }), func(id, _ string) { delete(s.closedTabs, id) })
	v.keepOpen(&d.files, func() string { return s.Editing })
	at := func(i int) splittree.Tab {
		if tabs := ui.Untrack(v.leaf).Tabs; i >= 0 && i < len(tabs) {
			return tabs[i]
		}
		return splittree.Tab{}
	}
	selectChat := func(id string) {
		if cb.OnCloseFile != nil {
			cb.OnCloseFile()
		}
		s.Tab, s.ChatID, s.Editing = TabChat, id, ""
		s.ClearKeys()
	}
	tabstrip.Render(v.leaf, d.strip, tabstrip.Callbacks{
		Palette:  v.p,
		CanClose: func(t splittree.Tab) bool { return t.ID != v.homeTab() },
		OnSelect: func(_ string, i int) {
			v.change(func() {
				switch tab := at(i); {
				case tab.ID == v.homeTab():
					selectChat("")
				case tab.FilePath != "":
					if cb.OnOpenFile != nil {
						cb.OnOpenFile(v.bot(), tab.FilePath)
					}
				case tab.Kind == splittree.TabChat:
					selectChat(tab.ID)
				}
			})
		},
		OnClose: func(_ string, i int) {
			v.change(func() {
				switch tab := at(i); {
				case tab.ID == pageTab:
					s.Tab = TabChat
				case tab.FilePath != "":
					d.files = slices.DeleteFunc(d.files, func(file string) bool { return file == tab.FilePath })
					if s.Editing == tab.FilePath && cb.OnCloseFile != nil {
						cb.OnCloseFile()
					}
				case tab.Kind == splittree.TabChat && tab.ID != v.homeTab():
					d.open = slices.DeleteFunc(d.open, func(id string) bool { return id == tab.ID })
					if s.closedTabs == nil {
						s.closedTabs = map[string]bool{}
					}
					s.closedTabs[tab.ID] = true
					if s.ChatID == tab.ID {
						s.ChatID = ""
					}
				}
			})
		},
		NewTab: func() tabstrip.Launcher {
			show := func(tab int) func() { return func() { v.change(func() { cb.OnTab(tab) }) } }
			return tabstrip.Launcher{Create: []tabstrip.LauncherAction{
				{ID: "chat", Label: "New chat", Icon: icons.MessageSquare, Run: func() {
					if !s.Busy["new-chat"] && cb.OnNewChat != nil {
						v.change(func() { cb.OnNewChat(v.bot()) })
					}
				}},
				{ID: "items", Label: "All items", Icon: icons.CircleCheck, Run: show(TabItems)},
				{ID: "automations", Label: "Automations", Icon: icons.CalendarClock, Run: show(TabSchedules)},
				{ID: "back", Label: "Back to workspace", Icon: icons.ArrowLeft, Run: cb.OnBack},
				{ID: "refresh", Label: "Refresh", Icon: icons.Refresh, Run: cb.OnRefresh},
			}}
		},
		Trailing: func() {
			ui.Show(rx.Not(cb.Embedded), func() { v.panelIcon("New bot", icons.Bot, s.StartNewBot) })
			ui.Show(v.read(func() bool { return d.Hidden }), v.panelToggle)
		},
	})
}

func (v *view) panelToggle() {
	v.panelIcon("Toggle right sidebar", icons.SidebarRight, func() { v.s.Panel.Hidden = !v.s.Panel.Hidden })
}
