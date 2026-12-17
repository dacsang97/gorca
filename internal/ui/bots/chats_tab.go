package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderChatsTab is a bot's Chats tab: search + person filter + unseen toggle on top, then the
// chats list/tree with row controls (stop/steer, rename, delete, origin, reset).
func renderChatsTab(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Shrink(0).Padding(10, 16, 6, 16).Gap(6).Children(func() {
			// Search field + button (never searches on render: the button fires the RPC).
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.End).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					uikit.Input(c.Key("chats-search"), &p6.ChatsQuery, p, uikit.InputProps{
						Label: "Search chats and workers", Placeholder: "Search chats and workers",
					})
				})
				if uikit.Button(c.Key("chats-search-go"), "Search", p, uikit.ButtonProps{Size: theme.SizeSM, Loading: p6.SearchLoading}).Clicked() {
					p6.SearchDone = false
					p6.SearchErr = ""
					if strings.TrimSpace(p6.ChatsQuery) == "" {
						p6.SearchDone = true
						p6.SearchChats = nil
					} else if cb.OnSearchChats != nil {
						cb.OnSearchChats(b, strings.TrimSpace(p6.ChatsQuery), p6.ChatsPerson)
					}
				}
				if uikit.Button(c.Key("chats-reset"), "Reset chat", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnResetChat != nil {
					cb.OnResetChat(b)
				}
			})
			// Own / all chats toggle, unseen filter, person filter, fold toggles.
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				scopeOwn := p6.ChatsScope != "all"
				if uikit.Button(c.Key("chats-scope-own"), "My chats", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: btnVar(scopeOwn)}).Clicked() {
					p6.ChatsScope = "own"
				}
				if uikit.Button(c.Key("chats-scope-all"), "All chats", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: btnVar(!scopeOwn)}).Clicked() {
					p6.ChatsScope = "all"
				}
				unseenLbl := "Unseen only"
				if p6.ChatsUnseenOnly {
					unseenLbl = "Unseen only ✓"
				}
				if uikit.Button(c.Key("chats-unseen-only"), unseenLbl, p, uikit.ButtonProps{Size: theme.SizeSM, Variant: btnVar(p6.ChatsUnseenOnly)}).Clicked() {
					p6.ChatsUnseenOnly = !p6.ChatsUnseenOnly
				}
				if uikit.Button(c.Key("chats-fold-all"), "Fold all", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() {
					for _, ch := range s.Detail(b.ID).ChatTree.Chats {
						delete(p6.ChatsUnfolded, ch.ChatID)
					}
				}
				if uikit.Button(c.Key("chats-unfold-all"), "Unfold all", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() {
					for _, ch := range s.Detail(b.ID).ChatTree.Chats {
						p6.ChatsUnfolded[ch.ChatID] = true
					}
				}
			})
			// Person filter: You (own chats) or Everyone.
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Filter by person").FontSize(theme.FontXS).TextColor(p.TextMuted)
				you := p6.ChatsPerson != "everyone"
				if uikit.Button(c.Key("chats-person-you"), "You", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: btnVar(you)}).Clicked() {
					p6.ChatsPerson = ""
				}
				if uikit.Button(c.Key("chats-person-everyone"), "Everyone", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: btnVar(!you)}).Clicked() {
					p6.ChatsPerson = "everyone"
				}
				if n := p6.SearchMore; n > 0 {
					ui.Text(c, fmt.Sprintf("%d more matches", n)).FontSize(theme.FontXS).TextColor(p.TextMuted)
				}
			})
		})
		theme.HDivider(c, p.BorderSubtle)
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(8, 14, 12, 14).Gap(4).Children(func() {
				if p6.SearchErr != "" {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "Couldn't search this bot's chats: "+p6.SearchErr).FontSize(theme.FontSM).TextColor(p.Danger).Grow(1).Wrap()
						if uikit.Button(c.Key("chats-search-retry"), "Try again", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() && cb.OnSearchChats != nil {
							p6.SearchErr = ""
							p6.SearchDone = false
							cb.OnSearchChats(b, strings.TrimSpace(p6.ChatsQuery), p6.ChatsPerson)
						}
					})
				}
				chats := s.VisibleChats(b.ID)
				querying := strings.TrimSpace(p6.ChatsQuery) != "" && p6.SearchDone
				if querying && p6.SearchErr == "" && len(chats) == 0 {
					ui.Text(c, "No chats or workers match.").FontSize(theme.FontSM).TextColor(p.TextMuted).Padding(8, 4)
				}
				if !querying && len(s.Detail(b.ID).ChatTree.Chats) == 0 {
					uikit.EmptyState(c, nil, "No chats yet", "Start a chat with "+b.Name+" to see it here.", "", p, nil)
					return
				}
				for _, ch := range chats {
					ch := ch
					renderChatRow(c, s, b, ch, p, cb)
					if p6.ChatsUnfolded[ch.ChatID] || (querying && p6.SearchMatches[ch.ChatID] != nil) {
						renderChatWorkersTree(c, s, b, ch, p, cb)
					}
				}
			})
		})
		theme.HDivider(c, p.BorderSubtle)
		ui.Scroll(c).FillWidth().Shrink(0).MaxHeight(260).Children(func() {
			ui.Column(c).FillWidth().Padding(10, 14, 12, 14).Children(func() {
				renderActivityPanel(c, s, b, p, cb)
			})
		})
	})
}

func btnVar(active bool) uikit.ButtonVariant {
	if active {
		return uikit.BtnPrimary
	}
	return uikit.BtnGhost
}

// renderChatRow is one Chats tab row: title, origin/live/preview line, tree toggle, and controls
// (stop/steer while replying, rename inline, delete, origin).
func renderChatRow(c *ui.Context, s *State, b Bot, ch ChatTreeChat, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	title := ch.Title
	if title == "" {
		title = "New chat"
	}
	ui.Column(c).FillWidth().Padding(6, 8).Gap(4).Radius(theme.RadiusSM).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			toggleLabel := "Unfold " + title
			if p6.ChatsUnfolded[ch.ChatID] {
				toggleLabel = "Fold " + title
			}
			if len(VisibleWorkers(ch)) > 0 {
				if uikit.Button(c.Key("chat-tree-"+ch.ChatID), toggleLabel, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
					if p6.ChatsUnfolded[ch.ChatID] {
						delete(p6.ChatsUnfolded, ch.ChatID)
					} else {
						p6.ChatsUnfolded[ch.ChatID] = true
					}
				}
			}
			if p6.ChatRenamingID == ch.ChatID {
				uikit.Input(c.Key("chat-rename-input-"+ch.ChatID), &p6.ChatRenameDraft, p, uikit.InputProps{Label: "Chat title"})
				if uikit.Button(c.Key("chat-rename-save-"+ch.ChatID), "Save title", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnPrimary}).Clicked() {
					if name := strings.TrimSpace(p6.ChatRenameDraft); name != "" && cb.OnRenameChat != nil {
						cb.OnRenameChat(b, ch, name)
					}
					p6.ChatRenamingID = ""
				}
				if uikit.Button(c.Key("chat-rename-cancel-"+ch.ChatID), "Cancel", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() {
					p6.ChatRenamingID = ""
				}
			} else {
				row := ui.ButtonBase(c.Key("chat-row-"+ch.ChatID)).Grow(1).MinWidth(0).Padding(4, 6).Radius(theme.RadiusXS).
					Label(title).Cursor(ui.CursorPointer)
				if row.Hovered() {
					row.Background(p.FillTertiary)
				}
				row.Children(func() {
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
							if ch.Unseen || ch.Unread {
								uikit.Tag(c, "New", p, uikit.TagProps{Tone: uikit.ToneAccent, Round: true})
							}
							if live := ChatLiveLabel(ch); live != "" {
								ui.Text(c, live).FontSize(theme.FontXS).TextColor(p.TextSecondary)
							}
						})
						sub := ChatOriginLabel(ch)
						if ch.Person != nil && ch.Person["name"] != "" {
							sub += " · " + ch.Person["name"]
						}
						if ch.Closed {
							sub += " · closed"
						}
						if ch.Preview != "" {
							sub += " · " + ch.Preview
						} else if ch.Origin == "home" {
							sub += " · Say hi to " + b.Name
						}
						ui.Text(c, sub).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
					})
				})
				if row.Clicked() {
					if (ch.Unseen || ch.Unread) && cb.OnMarkChatSeen != nil {
						cb.OnMarkChatSeen(b, []string{ch.ChatID})
					}
					if cb.OnOpenBotChat != nil {
						cb.OnOpenBotChat(b, ch)
					}
				}
			}
		})
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
			if ch.Live == "replying" || ch.Live == "needs-you" {
				if uikit.Button(c.Key("chat-stop-"+ch.ChatID), "Stop", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() && cb.OnStopChat != nil {
					cb.OnStopChat(b, ch)
				}
				if uikit.Button(c.Key("chat-steer-"+ch.ChatID), "Steer", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() {
					p6.ChatSteerID = ch.ChatID
				}
			}
			if uikit.Button(c.Key("chat-rename-"+ch.ChatID), "Rename", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() {
				p6.ChatRenamingID = ch.ChatID
				p6.ChatRenameDraft = ch.Title
			}
			if ChatHasDelete(ch) {
				if uikit.Button(c.Key("chat-delete-"+ch.ChatID), "Delete chat", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() && cb.OnDeleteChat != nil {
					cb.OnDeleteChat(b, ch)
				}
			}
			if cb.OnNewChat != nil && ch.Origin == "home" {
				if uikit.Button(c.Key("chat-new-from-"+ch.ChatID), "New chat", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() {
					cb.OnNewChat(b)
				}
			}
		})
		if p6.ChatSteerID == ch.ChatID {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.End).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					uikit.Input(c.Key("chat-steer-input-"+ch.ChatID), &p6.ChatSteerDraft, p, uikit.InputProps{
						Label: "Steer the running turn", Placeholder: "Tell it while it works…",
					})
				})
				if uikit.Button(c.Key("chat-steer-send-"+ch.ChatID), "Send steer", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnPrimary}).Clicked() {
					if text := strings.TrimSpace(p6.ChatSteerDraft); text != "" && cb.OnSteerChat != nil {
						cb.OnSteerChat(b, ch, text)
					}
					p6.ChatSteerDraft, p6.ChatSteerID = "", ""
				}
			})
		}
	})
}
