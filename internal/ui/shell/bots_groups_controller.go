package shell

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/egoist/mygo"
)

// Phase 6 controller: sidebar/tree navigation, Home retries, Chats tab search/row actions, group
// list/room/threads/delete/items, workers/activity and hand-to-bot. Every RPC is off the UI thread;
// local state changes happen in click handlers or when a loader's answer lands in postUI.

func botsUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s", hex.EncodeToString(b[0:4]), hex.EncodeToString(b[4:6]), hex.EncodeToString(b[6:8]), hex.EncodeToString(b[8:10]), hex.EncodeToString(b[10:16]))
}

func groupRemoteBotsPayload(list []bots.BotGroupRemoteMember) []any {
	out := make([]any, 0, len(list))
	for _, m := range list {
		entry := map[string]any{
			"environmentId": m.EnvironmentID, "botId": m.BotID, "chatSessionId": m.ChatSessionID,
			"computer": m.Computer, "name": m.Name, "agent": m.Agent,
		}
		if m.Avatar != nil {
			entry["avatar"] = *m.Avatar
		}
		out = append(out, entry)
	}
	return out
}

func (a *App) wireBotsPhase6Callbacks(cb *bots.Callbacks) {
	p6 := func() *bots.Phase6State { return a.Bots.Phase6() }
	refresh := func(botID string) { a.refreshBots(false, botID) }

	cb.OnNewGroup = func() {
		a.postUI(func() {
			a.Bots.OpenGroupCreate()
			a.InvalidateViews()
		})
	}
	cb.OnCycleBot = func(delta int) {
		id := a.Bots.CycleBot(delta)
		if id == "" {
			return
		}
		a.Bots.Editing = ""
		if b := a.Bots.Selected(); b != nil {
			a.Bots.NameDraft, a.Bots.NameDraftFor = b.Name, b.ID
		}
		a.InvalidateViews()
	}
	cb.OnOpenBotChat = func(b bots.Bot, chat bots.ChatTreeChat) {
		a.Bots.ClearKeys()
		a.Bots.SelectedID = b.ID
		if chat.Origin == "home" {
			a.Bots.Tab = bots.TabChat
		} else {
			a.Bots.Tab = bots.TabChats
		}
		a.InvalidateViews()
	}
	cb.OnNewChat = func(b bots.Bot) {
		go func() {
			var out struct {
				SessionID string `json:"sessionId"`
			}
			if err := a.botsCall(botsCallTimeout, "bots.session.start", map[string]any{"botId": b.ID}, &out); err != nil {
				a.postUI(func() { a.PostToast("Starting a new chat failed: " + err.Error()) })
				return
			}
			a.postUI(func() {
				a.Bots.SelectedID, a.Bots.Tab = b.ID, bots.TabChats
				a.InvalidateViews()
			})
			refresh(b.ID)
		}()
	}
	cb.OnStopWorker = func(b bots.Bot, chat bots.ChatTreeChat, w bots.ChatTreeWorker) {
		a.botsDo("Stopping worker", b.ID, "", botsCallTimeout, "orchestration.workerStop", map[string]any{"dispatch": w.DispatchID, "botId": b.ID}, nil)
	}
	cb.OnOpenWorker = func(b bots.Bot, chat bots.ChatTreeChat, w bots.ChatTreeWorker) {
		if w.WorktreeID == "" {
			a.PostToast("This worker has no workspace yet.")
			return
		}
		a.SetActiveSection(apprail.SectionWorkspaces)
		a.ActivateWorktree(w.WorktreeID)
	}
	cb.OnOpenWorktree = func(worktreeID string) {
		if worktreeID == "" {
			return
		}
		a.SetActiveSection(apprail.SectionWorkspaces)
		a.ActivateWorktree(worktreeID)
	}
	cb.OnKickoffRetry = func(b bots.Bot) {
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.kickoff.retry", map[string]any{"botId": b.ID}, &out)
			a.postUI(func() {
				delete(p6().KickoffBusy, b.ID)
				if err != nil {
					a.PostToast("Trying again failed: " + err.Error())
				}
				a.InvalidateViews()
			})
			if err == nil {
				refresh(b.ID)
			}
		}()
	}
	cb.OnSendRunAgain = func(b bots.Bot, chat bots.ChatTreeChat, runID string) {
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.sendRunAgain", map[string]any{
				"botId": b.ID, "sessionId": chat.ChatID, "runId": runID,
			}, &out)
			a.postUI(func() {
				p6().SendAgainID = ""
				if err != nil {
					a.PostToast("Sending the run again failed: " + err.Error())
				}
				a.InvalidateViews()
			})
			if err == nil {
				refresh(b.ID)
			}
		}()
	}
	cb.OnResetChat = func(b bots.Bot) {
		go func() {
			var out map[string]any
			if err := a.botsCall(botsCallTimeout, "bots.chat.reset", map[string]any{"botId": b.ID}, &out); err != nil {
				a.PostToast("Resetting the chat failed: " + err.Error())
				return
			}
			refresh(b.ID)
		}()
	}
	cb.OnSearchChats = func(b bots.Bot, query, person string) {
		p := p6()
		p.SearchLoading, p.SearchDone, p.SearchErr = true, false, ""
		a.InvalidateViews()
		go func() {
			params := map[string]any{"botId": b.ID, "query": query}
			if person == "everyone" {
				// local single-owner bots have no other person's chats; omit person.
			}
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.chats.search", params, &out)
			a.postUI(func() {
				p := p6()
				p.SearchLoading = false
				p.SearchDone = true
				if err != nil {
					p.SearchErr = err.Error()
					p.SearchChats = nil
					p.SearchMatches = map[string]map[string]bool{}
					a.InvalidateViews()
					return
				}
				var res struct {
					Chats   []bots.ChatTreeChat `json:"chats"`
					Matches []struct {
						ChatID     string   `json:"chatId"`
						WorkerKeys []string `json:"workerKeys"`
					} `json:"matches"`
					More int `json:"more"`
				}
				bots.DecodeInto(out, &res)
				p.SearchChats = res.Chats
				p.SearchMatches = map[string]map[string]bool{}
				for _, m := range res.Matches {
					if len(m.WorkerKeys) == 0 {
						continue
					}
					set := map[string]bool{}
					for _, k := range m.WorkerKeys {
						set[k] = true
					}
					p.SearchMatches[m.ChatID] = set
				}
				p.SearchMore = res.More
				p.SearchErr = ""
				a.InvalidateViews()
			})
		}()
	}
	cb.OnMarkChatSeen = func(b bots.Bot, chatIDs []string) {
		// Optimistically clear the unseen flags so the row updates before the reload lands.
		if d := a.Bots.Details[b.ID]; d != nil {
			for _, id := range chatIDs {
				for i := range d.ChatTree.Chats {
					if d.ChatTree.Chats[i].ChatID == id {
						d.ChatTree.Chats[i].Unseen = false
						d.ChatTree.Chats[i].Unread = false
					}
				}
			}
			if d.Unseen != nil && d.Unseen[b.ID] > 0 {
				delete(d.Unseen, b.ID)
			}
		}
		go func() {
			var out map[string]any
			_ = a.botsCall(botsCallTimeout, "bots.chats.seen", map[string]any{"sessionIds": chatIDs}, &out)
		}()
	}
	cb.OnRenameChat = func(b bots.Bot, chat bots.ChatTreeChat, title string) {
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "chat.rename", map[string]any{"sessionId": chat.ChatID, "name": title}, &out)
			if err != nil {
				err = a.botsCall(botsCallTimeout, "agentSession.rename", map[string]any{"sessionId": chat.ChatID, "title": title}, &out)
			}
			a.postUI(func() {
				if err != nil {
					a.PostToast("Renaming the chat failed: " + err.Error())
				} else if d := a.Bots.Details[b.ID]; d != nil {
					for i := range d.ChatTree.Chats {
						if d.ChatTree.Chats[i].ChatID == chat.ChatID {
							d.ChatTree.Chats[i].Title = title
						}
					}
				}
				a.InvalidateViews()
			})
			if err == nil {
				refresh(b.ID)
			}
		}()
	}
	cb.OnDeleteChat = func(b bots.Bot, chat bots.ChatTreeChat) {
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "agentSession.delete", map[string]any{"sessionId": chat.ChatID}, &out)
			a.postUI(func() {
				if err != nil {
					a.PostToast("Deleting the chat failed: " + err.Error())
				}
				a.InvalidateViews()
			})
			if err == nil {
				refresh(b.ID)
			}
		}()
	}
	cb.OnStopChat = func(b bots.Bot, chat bots.ChatTreeChat) {
		go func() {
			if cl := a.Client(); cl != nil {
				if err := cl.AgentSessionCancel(context.Background(), chat.ChatID, 1); err != nil {
					a.postUI(func() { a.PostToast("Stopping the chat failed: " + err.Error()) })
					return
				}
			} else {
				var out map[string]any
				if err := a.botsCall(botsCallTimeout, "agentSession.cancel", map[string]any{"envelope": map[string]any{"sessionId": chat.ChatID}}, &out); err != nil {
					a.postUI(func() { a.PostToast("Stopping the chat failed: " + err.Error()) })
					return
				}
			}
			refresh(b.ID)
		}()
	}
	cb.OnSteerChat = func(b bots.Bot, chat bots.ChatTreeChat, text string) {
		go func() {
			if cl := a.Client(); cl != nil {
				if err := cl.AgentSessionSend(context.Background(), chat.ChatID, 1, text, nil); err != nil {
					a.postUI(func() { a.PostToast("Steering the chat failed: " + err.Error()) })
					return
				}
			}
			refresh(b.ID)
		}()
	}

	// ---------- workers / activity ----------
	cb.OnLoadActivity = func(b bots.Bot) {
		go func() {
			var act map[string]any
			err := a.botsCall(botsCallTimeout, "bots.activity", map[string]any{"botId": b.ID}, &act)
			var work map[string]any
			workErr := a.botsCall(botsCallTimeout, "bots.work.list", map[string]any{"botId": b.ID}, &work)
			a.postUI(func() {
				p := p6()
				if err != nil && workErr != nil {
					p.ActivityE = err.Error()
				} else {
					p.ActivityE = ""
					if err == nil {
						p.Activity = bots.ParseActivity(act)
					}
					if workErr == nil {
						p.WorkErr = ""
						p.WorkRows = bots.ParseWorkRows(work)
					} else {
						p.WorkErr = workErr.Error()
					}
				}
				a.InvalidateViews()
			})
		}()
	}

	// ---------- groups ----------
	cb.OnLoadGroups = func() { a.reloadBotGroups() }
	cb.OnReadGroup = func(groupID, threadID string) { a.readBotGroup(groupID, threadID) }
	cb.OnOpenGroup = func(g bots.BotGroup, threadID string) {
		p6().GroupSelectedID, p6().GroupThreadID, p6().GroupOpen = g.ID, threadID, true
		a.readBotGroup(g.ID, threadID)
		a.InvalidateViews()
	}
	cb.OnCreateGroup = func(draft bots.GroupDraft) {
		p := p6()
		p.GroupCreateBusy = true
		ids := append([]string(nil), draft.BotIDs...)
		params := map[string]any{
			"name": strings.TrimSpace(draft.Name), "botIds": ids,
		}
		if len(draft.RemoteBots) > 0 {
			params["remoteBots"] = groupRemoteBotsPayload(draft.RemoteBots)
		}
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.groups.create", params, &out)
			a.postUI(func() {
				p := p6()
				p.GroupCreateBusy = false
				if err != nil {
					p.GroupCreateErr = err.Error()
					p.GroupCreateOpen = true
					a.InvalidateViews()
					return
				}
				p.GroupCreateOpen = false
				p.GroupCreate = bots.GroupDraft{}
				if g := bots.ParseGroups(map[string]any{"groups": []any{out["group"]}}); len(g) > 0 {
					p.Groups = append(p.Groups, g[0])
					p.GroupSelectedID, p.GroupThreadID, p.GroupOpen = g[0].ID, "", true
					a.readBotGroup(g[0].ID, "")
				}
				a.InvalidateViews()
			})
		}()
	}
	saveMembers := func(group bots.BotGroup, name string, botIDs []string, remote []bots.BotGroupRemoteMember, withRemote bool) {
		ids := append([]string(nil), botIDs...)
		params := map[string]any{
			"groupId": group.ID, "revision": group.Revision, "name": strings.TrimSpace(name), "botIds": ids,
		}
		if withRemote {
			params["remoteBots"] = groupRemoteBotsPayload(remote)
		}
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.groups.update", params, &out)
			a.postUI(func() {
				p := p6()
				p.GroupCreateBusy = false
				if err != nil {
					p.GroupCreateErr = err.Error()
					a.PostToast("Saving the group failed: " + err.Error())
					a.InvalidateViews()
					return
				}
				if g := bots.ParseGroups(map[string]any{"groups": []any{out["group"]}}); len(g) > 0 {
					replaceBotGroup(p, g[0])
				}
				p.GroupMembersOpen = false
				a.InvalidateViews()
			})
		}()
	}
	cb.OnSaveGroupMembers = func(group bots.BotGroup, name string, botIDs []string) {
		saveMembers(group, name, botIDs, nil, false)
	}
	cb.OnSaveGroupMembersRemote = func(group bots.BotGroup, name string, botIDs []string, remote []bots.BotGroupRemoteMember) {
		saveMembers(group, name, botIDs, remote, true)
	}
	cb.OnSelectGroup = func(groupID, threadID string) {
		p := p6()
		p.GroupSelectedID, p.GroupThreadID, p.GroupOpen = groupID, threadID, true
		a.readBotGroup(groupID, threadID)
		a.InvalidateViews()
	}
	cb.OnSendGroupPost = func(groupID, threadID, text string) {
		go func() {
			p := p6()
			rev := 0
			for _, g := range p.Groups {
				if g.ID == groupID {
					rev = g.Revision
					break
				}
			}
			if rev == 0 {
				var list map[string]any
				if a.botsCall(botsCallTimeout, "bots.groups.list", map[string]any{}, &list) == nil {
					for _, g := range bots.ParseGroups(list) {
						if g.ID == groupID {
							rev = g.Revision
							break
						}
					}
				}
			}
			params := map[string]any{
				"groupId": groupID, "revision": rev, "messageId": botsUUID(), "text": strings.TrimSpace(text),
			}
			if threadID != "" {
				params["threadId"] = threadID
			}
			if p.GroupQuietWake {
				params["followUps"] = "queue"
			}
			var out map[string]any
			if err := a.botsCall(botsCallTimeout, "bots.groups.send", params, &out); err != nil {
				a.postUI(func() {
					room := p6().Room(groupID, threadID)
					room.Err = err.Error()
					a.PostToast("Posting to the group failed: " + err.Error())
					a.InvalidateViews()
				})
				return
			}
			a.readBotGroup(groupID, threadID)
			a.reloadBotGroups()
		}()
	}
	cb.OnStopGroup = func(groupID, threadID, botID string) {
		go func() {
			params := map[string]any{"groupId": groupID}
			if threadID != "" {
				params["threadId"] = threadID
			}
			if botID != "" {
				params["botId"] = botID
			}
			var out map[string]any
			if err := a.botsCall(botsCallTimeout, "bots.groups.stop", params, &out); err != nil {
				a.postUI(func() { a.PostToast("Stopping the group failed: " + err.Error()) })
			}
			a.readBotGroup(groupID, threadID)
		}()
	}
	cb.OnNewThread = func(groupID string) {
		go func() {
			var out map[string]any
			if err := a.botsCall(botsCallTimeout, "bots.groups.newThread", map[string]any{"groupId": groupID}, &out); err != nil {
				a.postUI(func() { a.PostToast("Starting a thread failed: " + err.Error()) })
				return
			}
			threadID, _ := out["threadId"].(string)
			a.postUI(func() {
				p := p6()
				if g := bots.ParseGroups(map[string]any{"groups": []any{out["group"]}}); len(g) > 0 {
					replaceBotGroup(p, g[0])
				}
				p.GroupThreadID = threadID
				a.InvalidateViews()
			})
			a.readBotGroup(groupID, threadID)
		}()
	}
	cb.OnRenameThread = func(groupID, threadID, title string) {
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.groups.renameThread", map[string]any{
				"groupId": groupID, "threadId": threadID, "title": title,
			}, &out)
			a.postUI(func() {
				if err != nil {
					a.PostToast("Renaming the thread failed: " + err.Error())
					return
				}
				if g := bots.ParseGroups(map[string]any{"groups": []any{out["group"]}}); len(g) > 0 {
					replaceBotGroup(p6(), g[0])
				}
				a.InvalidateViews()
			})
		}()
	}
	cb.OnReorderGroup = func(groupID string, sidebarOrder int) {
		go func() {
			var out map[string]any
			if err := a.botsCall(botsCallTimeout, "bots.groups.reorder", map[string]any{"groupId": groupID, "sidebarOrder": sidebarOrder}, &out); err != nil {
				a.postUI(func() { a.PostToast("Reordering the group failed: " + err.Error()) })
				return
			}
			a.reloadBotGroups()
		}()
	}
	cb.OnUpdateReplyMode = func(groupID string, revision int, mode bots.BotGroupReplyMode) {
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.groups.update", map[string]any{
				"groupId": groupID, "revision": revision, "replyMode": map[string]any{"kind": mode.Kind, "botId": mode.BotID},
			}, &out)
			a.postUI(func() {
				if err != nil {
					a.PostToast("Changing who answers failed: " + err.Error())
					return
				}
				if g := bots.ParseGroups(map[string]any{"groups": []any{out["group"]}}); len(g) > 0 {
					replaceBotGroup(p6(), g[0])
				}
				a.InvalidateViews()
			})
		}()
	}
	cb.OnDeleteGroup = func(group bots.BotGroup) {
		p := p6()
		p.GroupDeleteBusy = true
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.groups.delete", map[string]any{"groupId": group.ID}, &out)
			a.postUI(func() {
				p := p6()
				p.GroupDeleteBusy = false
				if err != nil {
					a.PostToast("Deleting the group failed: " + err.Error())
					a.InvalidateViews()
					return
				}
				kept := p.Groups[:0]
				for _, g := range p.Groups {
					if g.ID != group.ID {
						kept = append(kept, g)
					}
				}
				p.Groups = kept
				if p.GroupSelectedID == group.ID {
					p.GroupSelectedID, p.GroupThreadID, p.GroupOpen = "", "", false
				}
				a.InvalidateViews()
			})
		}()
	}
	cb.OnGroupTurnRows = func(groupID, threadID, operationID string) {
		go func() {
			params := map[string]any{"groupId": groupID, "operationId": operationID}
			if threadID != "" {
				params["threadId"] = threadID
			}
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.groups.turnRows", params, &out)
			a.postUI(func() {
				room := p6().Room(groupID, threadID)
				if err != nil {
					room.Err = err.Error()
				} else {
					room.TurnRows[operationID] = bots.ParseTurnRows(out)
				}
				a.InvalidateViews()
			})
		}()
	}
	cb.OnLoadGroupItems = func(groupID string) { a.loadBotGroupItems(groupID) }
	cb.OnOpenURL = func(url string) { _ = mygo.Shell.OpenExternal(url) }

	// ---------- hand to bot ----------
	cb.OnHandToBotOpen = func(b bots.Bot, source string) {
		a.postUI(func() {
			if source == "" {
				if snap := a.Store.Snapshot(); snap.ActiveWorktreeID != "" {
					source = snap.ActiveWorktreeID
				}
			}
			a.Bots.OpenHandToBot(b, source)
			a.InvalidateViews()
		})
	}
	cb.OnHandToBot = func(b bots.Bot, goal string, newChat bool, source string) {
		p := p6()
		p.HandBusy = true
		wsID, wsName := source, source
		if wsID != "" {
			wt := a.worktreeInfo(wsID)
			if wt.Name != "" {
				wsName = wt.Name
			}
			if wt.ID != "" {
				wsID = wt.ID
			}
		}
		if wsID == "" {
			wsID, wsName = "current", "Current workspace"
		}
		chat := "home"
		if newChat {
			chat = "new"
		}
		params := map[string]any{
			"botId": b.ID,
			"chat":  chat,
			"takeOver": map[string]any{
				"workspace": map[string]any{"id": wsID, "name": wsName},
				"goal":      goal,
				"agents":    []string{},
			},
		}
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.takeOver", params, &out)
			a.postUI(func() {
				p := p6()
				p.HandBusy = false
				if err != nil {
					p.HandErr = err.Error()
					a.InvalidateViews()
					return
				}
				p.HandOpen = false
				p.HandErr = ""
				a.Bots.SelectedID, a.Bots.Tab = b.ID, bots.TabChat
				a.InvalidateViews()
			})
			if err == nil {
				refresh(b.ID)
			}
		}()
	}

}

func replaceBotGroup(p *bots.Phase6State, g bots.BotGroup) {
	for i := range p.Groups {
		if p.Groups[i].ID == g.ID {
			p.Groups[i] = g
			return
		}
	}
	p.Groups = append(p.Groups, g)
}

// reloadBotGroups loads bots.groups.list off the UI thread.
func (a *App) reloadBotGroups() {
	go func() {
		var out map[string]any
		err := a.botsCall(botsCallTimeout, "bots.groups.list", map[string]any{}, &out)
		a.postUI(func() {
			p := a.Bots.Phase6()
			p.GroupsLoaded = true
			if err != nil {
				p.GroupsErr = err.Error()
			} else {
				p.GroupsErr = ""
				p.Groups = bots.ParseGroups(out)
			}
			a.InvalidateViews()
		})
	}()
}

// readBotGroup loads one group room (bots.groups.read) and stores its transcript.
func (a *App) readBotGroup(groupID, threadID string) {
	go func() {
		params := map[string]any{"groupId": groupID}
		if threadID != "" {
			params["threadId"] = threadID
		}
		var out map[string]any
		err := a.botsCall(botsCallTimeout, "bots.groups.read", params, &out)
		a.postUI(func() {
			p := a.Bots.Phase6()
			room := p.Room(groupID, threadID)
			if err != nil {
				room.Loaded = true
				room.Err = err.Error()
				a.InvalidateViews()
				return
			}
			g, msgs, older := bots.ParseGroupRead(out)
			room.Group = g
			room.Messages = msgs
			room.HasOlder = older
			room.Loaded = true
			room.Err = ""
			if g.ID != "" {
				replaceBotGroup(p, g)
			}
			a.InvalidateViews()
		})
	}()
}

// loadBotGroupItems loads the items of every member bot's chat sessions for the group items panel.
func (a *App) loadBotGroupItems(groupID string) {
	go func() {
		var g bots.BotGroup
		var found bool
		for _, cand := range a.Bots.Phase6().Groups {
			if cand.ID == groupID {
				g, found = cand, true
				break
			}
		}
		var items []bots.Item
		var firstErr string
		if found {
			for _, mem := range g.Members {
				var out struct {
					Items []bots.Item `json:"items"`
				}
				if err := a.botsCall(botsCallTimeout, "bots.items.owner.list", map[string]any{"botId": mem.BotID}, &out); err != nil {
					if firstErr == "" {
						firstErr = err.Error()
					}
					continue
				}
				items = append(items, out.Items...)
			}
		}
		a.postUI(func() {
			p := a.Bots.Phase6()
			p.GroupItemsLoaded = true
			p.GroupItemsErr = firstErr
			p.GroupItems = items
			a.InvalidateViews()
		})
	}()
}
