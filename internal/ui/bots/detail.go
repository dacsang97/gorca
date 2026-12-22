package bots

import (
	"path"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// DetailPanel belongs to Bots. Changing its split or tab leaves Projects alone.
type DetailPanel struct {
	// member is the bot whose details a group's panel shows, "" for the group's own.
	member                 string
	activity               *itemActivity
	history                *historySearch
	prefs                  botPreferences
	Hidden                 bool
	split                  float32
	owner, search          string
	tab, item              int
	settings, needsOnly    bool
	folded                 map[string]bool
	strip                  tabstrip.State
	open, files            []string
	automation, suggestion string
	people                 peopleDraft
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

func renderDetail(c *ui.Context, s *State, b Bot, cb Callbacks) {
	d := &s.Panel
	if d.owner != b.ID {
		d.prefs.generator.stop()
		*d = DetailPanel{owner: b.ID, Hidden: d.Hidden, split: d.split}
	}
	p := cb.Palette
	renderSplit(c, d, p, func() {
		renderDetailTabs(c, s, b, cb)
	}, func() {
		if err := strings.TrimSpace(s.ActionError + " " + s.Err); err != "" {
			uikit.Alert(c, err, p, uikit.AlertProps{Tone: uikit.ToneDanger})
		}
		renderBotPage(c, s, b, p, cb)
	}, func() { renderRightPanel(c, s, b, cb) })
}

// renderSplit is a bot's or a group's place in the window: its tabs over its page, and its
// right panel beside them.
func renderSplit(c *ui.Context, d *DetailPanel, p theme.Palette, tabs, page, panel func()) {
	if d.split == 0 {
		d.split = 68
	}
	center := func() {
		ui.Column(c).Fill().MinWidth(0).Background(p.BgBase).Children(func() {
			tabs()
			ui.Column(c).Fill().MinHeight(0).MinWidth(0).Background(p.BgPanel).Radius(theme.RadiusSheet, 0, 0, 0).Clip().Children(page)
		})
	}
	if d.Hidden {
		center()
		return
	}
	c.Key("bot-right-split")
	p.PaneSplit(c, ui.SplitPercent, &d.split, center, panel).SplitLimits(ui.SplitLimits{FirstMin: 280, SecondMin: 280, SecondMax: 520}).Fill().MinWidth(0)
}

func renderDetailTabs(c *ui.Context, s *State, b Bot, cb Callbacks) {
	d := &s.Panel
	p := cb.Palette
	if s.ChatID != "" && !slices.Contains(d.open, s.ChatID) {
		d.open = append(d.open, s.ChatID)
	}
	leaf := splittree.Node{PaneID: "bot-" + b.ID, Tabs: []splittree.Tab{{ID: "home-" + b.ID, Kind: splittree.TabChat, Title: "Home", SessionID: b.ChatSessionID, Agent: b.Agent}}}
	for _, id := range d.open {
		ch := Chat{ID: id, Agent: b.Agent}
		for _, row := range s.Detail(b.ID).Chats {
			if row.ID == id {
				ch = row
				break
			}
		}
		if id == s.ChatID {
			leaf.ActiveTab = len(leaf.Tabs)
		}
		leaf.Tabs = append(leaf.Tabs, splittree.Tab{ID: id, Kind: splittree.TabChat, SessionID: id, Title: chatLabel(b, ch), Agent: ch.Agent})
	}
	if s.Editing != "" && !slices.Contains(d.files, s.Editing) {
		d.files = append(d.files, s.Editing)
	}
	for _, file := range d.files {
		if file == s.Editing {
			leaf.ActiveTab = len(leaf.Tabs)
		}
		dirty := cb.FileDirty != nil && cb.FileDirty(b, file)
		leaf.Tabs = append(leaf.Tabs, splittree.Tab{ID: "file-" + file, Kind: splittree.TabEditor, Title: path.Base(file), FilePath: file, Dirty: dirty})
	}
	if s.Tab != TabChat {
		leaf.ActiveTab = len(leaf.Tabs)
		leaf.Tabs = append(leaf.Tabs, splittree.Tab{ID: "bot-page", Kind: splittree.TabEditor, Title: TabNames[s.Tab]})
	}
	selectChat := func(id string) {
		if cb.OnCloseFile != nil {
			cb.OnCloseFile()
		}
		s.Tab, s.ChatID, s.Editing = TabChat, id, ""
		s.ClearKeys()
	}
	tabstrip.Render(c, &leaf, &d.strip, tabstrip.Callbacks{
		Palette:  p,
		CanClose: func(t splittree.Tab) bool { return t.ID != leaf.Tabs[0].ID },
		OnSelect: func(_ string, i int) {
			if i == 0 {
				selectChat("")
			} else if i <= len(d.open) {
				selectChat(d.open[i-1])
			} else if file := leaf.Tabs[i].FilePath; file != "" && cb.OnOpenFile != nil {
				cb.OnOpenFile(b, file)
			}
		},
		OnClose: func(_ string, i int) {
			if file := leaf.Tabs[i].FilePath; file != "" {
				d.files = slices.Delete(d.files, i-len(d.open)-1, i-len(d.open))
				if s.Editing == file && cb.OnCloseFile != nil {
					cb.OnCloseFile()
				}
				return
			}
			if i > len(d.open) {
				s.Tab = TabChat
				return
			}
			if i > 0 {
				id := d.open[i-1]
				d.open = slices.Delete(d.open, i-1, i)
				if s.ChatID == id {
					s.ChatID = ""
				}
			}
		},
		NewTab: func() tabstrip.Launcher {
			return tabstrip.Launcher{Create: []tabstrip.LauncherAction{
				{ID: "chat", Label: "New chat", Icon: icons.MessageSquare, Run: func() {
					if !s.Busy["new-chat"] && cb.OnNewChat != nil {
						cb.OnNewChat(b)
					}
				}},
				{ID: "items", Label: "All items", Icon: icons.CircleCheck, Run: func() { cb.OnTab(TabItems) }},
				{ID: "automations", Label: "Automations", Icon: icons.CalendarClock, Run: func() { cb.OnTab(TabSchedules) }},
				{ID: "back", Label: "Back to workspace", Icon: icons.ArrowLeft, Run: cb.OnBack},
				{ID: "refresh", Label: "Refresh", Icon: icons.Refresh, Run: cb.OnRefresh},
			}}
		},
		Trailing: func() {
			if !cb.Embedded && panelIcon(c, "New bot", icons.Bot, p) {
				s.StartNewBot()
			}
			if d.Hidden {
				panelToggle(c, d, p)
			}
		},
	})
}

func panelIcon(c *ui.Context, label string, icon *ui.SVG, p theme.Palette) bool {
	return uikit.ActionIcon(c.Key(label), icon, p, uikit.ActionIconProps{Title: label, Tooltip: label, BoxSize: theme.ControlSM, GlyphSize: 15}).Clicked()
}

func panelToggle(c *ui.Context, d *DetailPanel, p theme.Palette) {
	if panelIcon(c, "Toggle right sidebar", icons.SidebarRight, p) {
		d.Hidden = !d.Hidden
	}
}
