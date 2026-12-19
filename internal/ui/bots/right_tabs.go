package bots

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// RightTab is one of the bot tabs the workbench's right sidebar shows while a bot's home is the
// active workspace (Files is the sidebar's own Files tab).
type RightTab int

const (
	RightHome RightTab = iota
	RightConnectors
	RightChats
	RightPeople
)

// RightTabLabels names the bot tabs for the sidebar's icon strip, in display order.
var RightTabLabels = [...]string{RightHome: "Home", RightConnectors: "Connectors", RightChats: "Chats", RightPeople: "People"}

// BotByWorkspace finds the bot whose home folder workspace id is workspaceID.
func (s *State) BotByWorkspace(workspaceID string) *Bot {
	if workspaceID == "" {
		return nil
	}
	for i := range s.Bots {
		if s.Bots[i].WorkspaceID == workspaceID {
			return &s.Bots[i]
		}
	}
	return nil
}

// RenderRightTab draws one bot tab in the right sidebar. Every tab reads the same loaded data
// as the Bots page and writes only through the page's callbacks.
func RenderRightTab(c *ui.Context, s *State, b Bot, tab RightTab, p theme.Palette, cb Callbacks) {
	ui.Column(c).Fill().MinWidth(0).MinHeight(0).Children(func() {
		switch tab {
		case RightConnectors:
			renderConnectorsTab(c, s, b, p, cb)
		case RightChats:
			renderChatsTab(c, s, b, p, cb)
		case RightPeople:
			ui.Scroll(c.Key("right-people")).Fill().Children(func() {
				ui.Column(c).FillWidth().Padding(10).Gap(10).Children(func() {
					RenderWhoCanAskSection(c, s, b, p, cb)
				})
			})
		default:
			renderRightHome(c, s, b, p, cb)
		}
	})
}

// renderRightHome is the bot's activity summary: what needs the owner, what it suggests next, its
// recent chats and its automations. Nothing here writes while rendering. Until a section's data has
// been read it says it is loading: an empty answer and a missing one must not look the same.
func renderRightHome(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	itemsLoaded := d.TabLoaded(TabItems)
	chatsLoaded := d.TabLoaded(TabChats) || len(d.ChatTree.Chats) > 0
	ui.Scroll(c.Key("right-home")).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(10).Gap(10).Children(func() {
			uikit.SectionGroup(c, "Needs you", "", p, func() {
				items, tools, unread := s.NeedsYou(b.ID), s.PendingTools(b.ID), s.ChatUnseenCount(b.ID)
				if !itemsLoaded && items+tools+unread == 0 {
					uikit.SettingRow(c, "Loading…", "", nil, p, nil)
				} else if items+tools+unread == 0 {
					uikit.SettingRow(c, "Nothing waiting", b.Name+" has nothing for you right now.", nil, p, nil)
				}
				if items > 0 {
					uikit.SettingRow(c, fmt.Sprintf("%d item(s) need you", items), "", icons.ListTodo, p, func() {
						if uikit.Button(c.Key("right-open-items"), "Open", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
							selectThenTab(b, TabItems, cb)
						}
					})
				}
				if tools > 0 {
					uikit.SettingRow(c, fmt.Sprintf("%d tool(s) await approval", tools), "", icons.Wrench, p, func() {
						if uikit.Button(c.Key("right-open-approvals"), "Review", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
							selectThenTab(b, TabApprovals, cb)
						}
					})
				}
				if unread > 0 {
					uikit.SettingRow(c, fmt.Sprintf("%d unread chat(s)", unread), "", icons.MessageSquare, p, nil)
				}
			})
			if d.UpNext != nil && len(d.UpNext.Items) > 0 {
				uikit.SectionGroup(c, "Up next", "", p, func() {
					for _, it := range d.UpNext.Items {
						uikit.SettingRow(c, it.Title, it.Why, nil, p, nil)
					}
				})
			}
			uikit.SectionGroup(c, "Recent chats", "", p, func() {
				// The same chats the sidebar lists under the bot, in its order, closed ones included.
				if !chatsLoaded {
					uikit.SettingRow(c, "Loading…", "", nil, p, nil)
					return
				}
				chats := d.ChatTree.Chats
				if len(chats) == 0 {
					uikit.SettingRow(c, "No chats yet", "", nil, p, nil)
					return
				}
				for i, ch := range chats {
					if i == 5 {
						uikit.SettingRow(c, fmt.Sprintf("%d more in Chats", len(chats)-5), "", nil, p, nil)
						break
					}
					title := ch.Title
					if title == "" || title == b.Name {
						title = ChatOriginLabel(ch)
					}
					detail := joinChatRowText(ChatLiveLabel(ch), shortTimeAgo(ch.LastActiveAt))
					if ch.Closed {
						detail = joinChatRowText(detail, "closed")
					}
					uikit.SettingRow(c, title, detail, nil, p, nil)
				}
			})
			uikit.SectionGroup(c, "Automations", "", p, func() {
				if len(d.Automations) == 0 {
					uikit.SettingRow(c, "None", "", nil, p, nil)
				}
				for _, a := range d.Automations {
					state := "Off"
					if a.Enabled {
						state = "On"
					}
					uikit.SettingRow(c, a.Name, state, nil, p, nil)
				}
			})
		})
	})
}

// selectThenTab opens the bot's page on a tab; the shell's OnTab brings the Bots screen forward.
func selectThenTab(b Bot, tab int, cb Callbacks) {
	if cb.OnSelect != nil {
		cb.OnSelect(b.ID)
	}
	if cb.OnTab != nil {
		cb.OnTab(tab)
	}
}
