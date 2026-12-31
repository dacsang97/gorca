package shell

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/botavatar"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

func (a *App) localBotActions() bots.LocalActions {
	s := a.Bots
	runWith := func(machineID, key, method string, params map[string]any, after func(map[string]any), failed func(error) string) {
		if s.Busy[key] {
			return
		}
		s.Busy[key] = true
		s.ActionError = ""
		a.botsDoWith(machineID, "Bot action", "", key, botsCallTimeout, method, params, after, failed)
	}
	run := func(machineID, key, method string, params map[string]any, after func(map[string]any)) {
		runWith(machineID, key, method, params, after, nil)
	}
	upload := func(b bots.Bot, data []byte) {
		a.botsDoFor(b.MachineID, "Saving picture", b.ID, "", botsCallTimeout, "bots.avatar.upload", map[string]any{"botId": b.ID, "png": base64.StdEncoding.EncodeToString(data), "expectedAvatarRevision": b.AvatarRevision}, nil)
	}
	return bots.LocalActions{
		UploadAvatar:    upload,
		PickItemFiles:   a.pickItemFiles,
		ReadItemPicture: a.readChatPicture,
		OnItemFiles:     a.sendItemFiles,
		OnDecisionReply: a.sendItemReply,
		OnBotWork: func(b bots.Bot, topic, value string) {
			key := bots.WorkSaveKey(b, topic)
			if s.Busy[key] {
				return
			}
			var edit any = value
			if value == "default" {
				edit = nil
			}
			s.Busy[key] = true
			s.Rev.Touch()
			a.botsDoFor(b.MachineID, "Saving bot work preferences", b.ID, key, botsCallTimeout, "bots.update", map[string]any{"botId": b.ID, "updates": map[string]any{topic: edit}}, nil)
		},
		GenerateAvatar: func(ctx context.Context, id, description string, finish func([]byte, error)) {
			go func() {
				data, err := botavatar.Generate(ctx, id, description)
				a.postUI(func() { finish(data, err); a.InvalidateViews() })
			}()
		},
		OnItemChange: func(b bots.Bot, it bots.Item, key, text string) {
			params := map[string]any{"botId": b.ID, "item": it.Number}
			method := "bots.items.owner.comment"
			// The draft the comment was made from, which a posted comment clears.
			var draft string
			if text != "" {
				draft = s.Drafts[key]
			}
			if text == "" {
				method = "bots.items.owner.status"
				params["status"] = "done"
			} else {
				params["text"] = text
			}
			run(b.MachineID, key, method, params, func(out map[string]any) {
				if s.Drafts[key] == draft {
					delete(s.Drafts, key)
				}
				a.itemChanged(out)
			})
		},
		OnItemStatus: func(b bots.Bot, it bots.Item, status, note string) {
			key := fmt.Sprintf("item-status-%s-%d", b.ID, it.Number)
			params := map[string]any{"botId": b.ID, "item": it.Number, "status": status}
			if strings.TrimSpace(note) != "" {
				params["note"] = strings.TrimSpace(note)
			}
			run(b.MachineID, key, "bots.items.owner.status", params, a.itemChanged)
		},
		OnItemSnooze: func(b bots.Bot, it bots.Item, until int64) {
			key := fmt.Sprintf("item-snooze-%s-%d", b.ID, it.Number)
			params := map[string]any{"botId": b.ID, "item": it.Number}
			if until > 0 {
				params["until"] = until
			} else {
				params["until"] = nil
			}
			run(b.MachineID, key, "bots.items.owner.snooze", params, a.itemChanged)
		},
		OnItemReassign: func(b bots.Bot, it bots.Item, toBotID string) {
			if toBotID == "" || toBotID == b.ID {
				return
			}
			key := fmt.Sprintf("item-reassign-%s-%d", b.ID, it.Number)
			run(b.MachineID, key, "bots.items.owner.reassign", map[string]any{"botId": b.ID, "item": it.Number, "to": toBotID}, func(_ map[string]any) {
				s.Panel.CloseItem(it.Number)
				go a.refreshBots(false, toBotID)
			})
		},
		OnItemOpened: func(b bots.Bot, it bots.Item) {
			a.readOpenedBotItem(b, it)
			now := time.Now().UnixMilli()
			if d := s.Details[b.ID]; d != nil {
				for i := range d.Items {
					if d.Items[i].Number == it.Number {
						d.Items[i].OpenedAt = &now
						break
					}
				}
			}
			go func() {
				var out map[string]any
				_ = a.botsCallFor(b.MachineID, botsCallTimeout, "bots.items.owner.opened", map[string]any{"botId": b.ID, "item": it.Number}, &out)
			}()
		},
		OnToolSignIn: func(b bots.Bot, t bots.Tool, address string) {
			key := "sign-in-" + b.ID + "-" + t.Name
			if s.Busy[key] {
				return
			}
			s.Busy[key] = true
			params := map[string]any{"botId": b.ID, "name": t.Name}
			if address != "" {
				params["address"] = address
				a.botsDoFor(b.MachineID, "Finishing sign-in", b.ID, key, botsConfirmTimeout, "bots.tools.finishSignIn", params, nil)
				return
			}
			a.botsDoFor(b.MachineID, "Signing in to "+t.Name, b.ID, key, botsConfirmTimeout, "bots.tools.connect", params, func(out map[string]any) {
				link, _ := out["authorizationUrl"].(string)
				if link == "" || a.OpenSafeURL == nil {
					a.PostToast("Could not open the sign-in page.")
					return
				}
				a.openSystemURL(link)
			})
		},
		LoadTool: func(b bots.Bot, e *bots.ToolEditor) {
			go func() {
				var out struct {
					Tool struct {
						URL, Command string
						Args         []string
						Version      int
					}
				}
				err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.tools.details", map[string]any{"botId": b.ID, "name": e.Name}, &out)
				a.postUI(func() {
					e.Loading = false
					if err != nil {
						e.Error = err.Error()
					} else {
						e.Remote = out.Tool.URL != ""
						e.URL, e.Command, e.Args, e.Version = out.Tool.URL, out.Tool.Command, out.Tool.Args, out.Tool.Version
					}
					a.InvalidateViews()
				})
			}()
		},
		SaveTool: func(b bots.Bot, e *bots.ToolEditor) {
			method := "bots.tools.add"
			params := map[string]any{"botId": b.ID}
			if e.Name == "" {
				params["source"] = strings.TrimSpace(e.Source)
			} else {
				method = "bots.tools.update"
				params["name"], params["version"] = e.Name, e.Version
				params["config"] = map[string]any{"url": strings.TrimSpace(e.URL), "command": strings.TrimSpace(e.Command), "args": append([]string(nil), e.Args...)}
			}
			e.Saving, e.Error = true, ""
			go func() {
				var out map[string]any
				err := a.botsCallFor(b.MachineID, botsConfirmTimeout, method, params, &out)
				a.postUI(func() {
					e.Saving = false
					if err != nil {
						e.Error = err.Error()
					} else {
						e.Saved = true
					}
					a.InvalidateViews()
				})
				if err == nil {
					a.refreshBots(false, b.ID)
				}
			}()
		},
		OnSchedule: func(b bots.Bot, name, prompt, rule string) {
			run(b.MachineID, "schedule", "automation.create", map[string]any{"name": name, "prompt": prompt, "rrule": rule, "bot": map[string]string{"botId": b.ID, "runsIn": "chat", "resultsTo": "chat"}}, func(_ map[string]any) {
				if s.Schedule.BotID == b.ID {
					s.Schedule = bots.Schedule{}
				}
			})
		},
		OnManageAutomations: a.manageBotAutomations,
		OnNewAutomation:     a.newBotAutomation,
		OnNewItemAutomation: a.newBotItemAutomation,
		OnEditAutomation:    func(b bots.Bot, auto bots.Automation) { a.editBotAutomation(b, auto.ID) },
		OnOpenRun: func(b bots.Bot, auto bots.Automation, runID string) {
			a.openAutomationRecord(b.MachineID, auto.ID, runID)
		},
		OnAutomation: func(b bots.Bot, auto bots.Automation, action string) {
			params := map[string]any{"id": auto.ID}
			if action == "update" {
				params["updates"] = map[string]bool{"enabled": !auto.Enabled}
			}
			run(b.MachineID, auto.ID, "automation."+action, params, nil)
		},
		OnCreate: func(d bots.NewBotRequest) {
			params := d.Params()
			machineID := a.currentActiveMachineID()
			var takeOver func(bots.Bot)
			if draft := s.NewBot; draft != nil && draft.OnTakeOver != nil {
				params["takingOver"] = true
				machineID, takeOver = draft.TakeOverMachine, draft.OnTakeOver
			}
			run(machineID, "create", "bots.create", params, func(out map[string]any) {
				record, _ := out["bot"].(map[string]any)
				b := bots.BotFromRecord(record)
				b.MachineID = machineID
				if len(d.PicturePNG) > 0 && b.ID != "" {
					upload(b, d.PicturePNG)
				}
				s.NewBot = nil
				if takeOver != nil {
					takeOver(b)
				} else {
					a.showNewBot(b.ID)
				}
				if d.Template != nil {
					if takeOver == nil {
						s.Asks[b.ID] = "Help me get started. " + d.Template.First
					}
					for i, schedule := range d.Schedules {
						key := fmt.Sprintf("schedule-%s-%d", b.ID, i)
						a.botsDoFor(machineID, "Creating schedule for "+b.Name, b.ID, key, botsCallTimeout, "automation.create", map[string]any{
							"name": schedule.What, "prompt": d.Purpose + "\n\n" + schedule.What + ". Use only available local data. If input is missing, ask for it in Home chat.",
							"enabled": false, "rrule": schedule.RRule, "bot": map[string]string{"botId": b.ID, "runsIn": "chat", "resultsTo": "chat"},
						}, nil)
					}
				}
				if result, ok := out["imported"].(map[string]any); ok {
					var skipped []string
					bots.DecodeInto(result["skipped"], &skipped)
					if len(skipped) > 0 {
						a.PostToast(fmt.Sprintf("Imported %s. Skipped %d entries including %s", d.Name, len(skipped), skipped[0]))
					}
				}
			})
		},
		OnImport: func() {
			s.Sources = nil
			run(a.currentActiveMachineID(), "sources", "bots.import.sources", nil, func(out map[string]any) { bots.DecodeInto(out["sources"], &s.Sources) })
		},
		OnExport:       a.exportBot,
		OnExportSave:   func(d *bots.BundleDraft) { d.Working = true; go a.saveBotExport(d) },
		OnImportFile:   func() { go a.openBotBundle(a.currentActiveMachineID()) },
		OnImportBundle: func(d *bots.BundleDraft) { d.Working = true; go a.importBot(d) },
		OnBatchGather:  a.gatherBots,
		OnBatchSave:    func(d *bots.BatchDraft) { d.Working = true; go a.saveBatchExport(d) },
		OnBatchImport:  func(d *bots.BatchDraft) { go a.importBatch(d) },
		OnNewChat: func(b bots.Bot) {
			run(b.MachineID, "new-chat", "bots.session.start", map[string]any{"botId": b.ID}, func(out map[string]any) {
				if s.SelectedID == b.ID && s.GroupID == "" {
					a.botsMeta.editorSeq++
					a.botsMeta.stashEditor()
					s.ChatID, _ = out["sessionId"].(string)
					s.Tab = bots.TabChat
					s.Editing = ""
					s.ClearKeys()
				}
			})
		},
		OnDelete: func(b bots.Bot) {
			run(b.MachineID, "remove", "bots.delete", map[string]any{"botId": b.ID}, func(_ map[string]any) { s.Confirm = ""; s.ClearKeys() })
		},
		OnRestore: func(b bots.Bot) {
			method := "bots.import.orca"
			if b.Status == "home_missing" {
				method = "bots.home.restore"
			}
			run(b.MachineID, "restore", method, map[string]any{"botId": b.ID}, nil)
		},
		OnLook: func(b bots.Bot, avatar, color, outfit string) {
			// "" clears a color or an outfit: orcad drops a field set to null.
			var c, o any
			if color != "" {
				c = color
			}
			if outfit != "" {
				o = outfit
			}
			run(b.MachineID, "picture", "bots.update", map[string]any{"botId": b.ID, "updates": map[string]any{"avatar": avatar, "avatarColor": c, "avatarOutfit": o}}, nil)
		},
		OnUndo: func(b bots.Bot, id string) {
			run(b.MachineID, id, "bots.memory.undo", map[string]any{"botId": b.ID, "rowId": id}, nil)
		},
		OnLookNow: func(b bots.Bot) {
			run(b.MachineID, "look-now", "bots.lookAround.lookNow", map[string]any{"botId": b.ID}, func(out map[string]any) {
				if started, _ := out["started"].(bool); !started {
					a.PostToast(lookRefusalText(out))
				} else {
					a.PostToast("Looking around for " + b.Name)
				}
			})
		},
		OnSuggestion: func(b bots.Bot, id, action string) {
			runWith(b.MachineID, id, "bots.suggestions."+action, map[string]any{"botId": b.ID, "suggestionId": id}, func(out map[string]any) {
				if action != "start" {
					return
				}
				// The words wait for this bot's chat, whichever bot is open now.
				if ask, _ := out["ask"].(string); ask != "" {
					s.Asks[b.ID] = ask
				}
				if s.SelectedID == b.ID {
					a.botsMeta.editorSeq++
					a.botsMeta.stashEditor()
					s.ChatID = ""
					s.Editing = ""
					s.Tab = bots.TabChat
				} else {
					a.PostToast("Its message is waiting in " + b.Name + "’s chat.")
				}
			}, func(err error) string {
				var rpcErr *orcarpc.RPCError
				if errors.As(err, &rpcErr) && rpcErr.Code == "not_found" {
					return "That suggestion is no longer listed."
				}
				return ""
			})
		},
		OnDeleteChat: func(b bots.Bot, chatID string) {
			run(b.MachineID, "delete-chat-"+chatID, "agentSession.delete", map[string]any{"sessionId": chatID}, func(out map[string]any) {
				// An Orca host answers a refusal as a result; a chat already gone is deleted.
				if reason, _ := out["reason"].(string); out["outcome"] == "refused" && reason != "not-found" {
					text := map[string]string{
						"group":   "A group room's chat can't be deleted",
						"home":    "A managed agent's Home Chat can't be deleted",
						"workers": "An orchestration still waits on this chat",
					}[reason]
					if text == "" {
						text = "Couldn't delete the chat"
					}
					a.PostToast(text)
					return
				}
				s.ForgetChat(b.ID, chatID)
				a.PostToast("Chat deleted")
			})
		},
		OnStopWorker: func(b bots.Bot, w bots.Work) {
			run(b.MachineID, "stop-"+w.DispatchID, "orchestration.workerStop", map[string]any{"dispatch": w.DispatchID}, nil)
		},
		OnGroupCreate: func(name string, ids []string) {
			params := map[string]any{"name": name, "botIds": ids}
			method := "bots.groups.create"
			machineID := a.currentActiveMachineID()
			if len(ids) > 0 {
				machineID = a.botMachineID(ids[0])
			}
			if g := s.EditGroup; g.ID != "" {
				method = "bots.groups.update"
				params["revision"] = g.Revision
				params["groupId"] = g.ID
				machineID = g.MachineID
			}
			run(machineID, "create", method, params, func(out map[string]any) {
				var g bots.Group
				bots.DecodeInto(out["group"], &g)
				g.MachineID = machineID
				g.MachineName = a.botMachineName(machineID)
				s.Page, s.Search = "", ""
				a.openBotRoomOn(machineID, g.ID, "", 0)
			})
		},
		OnRoom: a.openBotRoom,
		OnGroupReplyMode: func(g bots.Group, kind, botID string) {
			mode := map[string]any{"kind": kind}
			if botID != "" {
				mode["botId"] = botID
			}
			run(g.MachineID, "replies", "bots.groups.update", map[string]any{"groupId": g.ID, "revision": g.Revision, "replyMode": mode}, func(map[string]any) {
				if s.GroupID == g.ID {
					a.openBotRoomOn(g.MachineID, g.ID, s.ThreadID, 0)
				}
				a.refreshBotsList()
			})
		},
		OnThread: func(g bots.Group) {
			run(g.MachineID, "thread", "bots.groups.newThread", map[string]any{"groupId": g.ID, "revision": g.Revision}, func(out map[string]any) {
				thread, _ := out["threadId"].(string)
				if s.GroupID == g.ID {
					a.openBotRoomOn(g.MachineID, g.ID, thread, 0)
				}
			})
		},
	}
}

// Each navigation invalidates older replies, including a poll of the previous room.
func (a *App) openBotRoom(id, thread string, before int) {
	a.openBotRoomOn(a.groupMachineID(id), id, thread, before)
}

func (a *App) openBotRoomOn(machineID, id, thread string, before int) {
	s := a.Bots
	s.ClearKeys()
	s.EnterRoom(id, thread)
	a.botsMeta.roomSeq++
	seq := a.botsMeta.roomSeq
	go func() {
		var room bots.Room
		err := a.botsCallFor(machineID, botsCallTimeout, "bots.groups.read", map[string]any{"groupId": id, "threadId": thread, "beforeSequence": before}, &room)
		a.postUI(func() {
			if a.botsMeta.roomSeq != seq || s.GroupID != id || s.ThreadID != thread {
				return
			}
			if err != nil {
				s.ActionError = err.Error()
				a.InvalidateViews()
				return
			}
			room.Group.MachineID = machineID
			room.Group.MachineName = a.botMachineName(machineID)
			if before > 0 {
				room.Messages = append(room.Messages, s.Room.Messages...)
			} else if len(room.Messages) > 0 && len(s.Room.Messages) > 0 {
				for i, msg := range s.Room.Messages {
					if msg.Sequence == room.Messages[0].Sequence {
						room.Messages = append(s.Room.Messages[:i:i], room.Messages...)
						room.HasOlder = s.Room.HasOlder
						break
					}
				}
			}
			s.ActionError = ""
			s.Room = room
			a.InvalidateViews()
			pollEvery := 3 * time.Second
			if bots.RoomWorking(room.Messages) {
				pollEvery = 1 * time.Second
			}
			time.AfterFunc(pollEvery, func() {
				a.postUI(func() {
					if a.currentSection() == apprail.SectionBots && a.botsMeta.roomSeq == seq && s.GroupID == id && s.ThreadID == thread {
						a.openBotRoomOn(machineID, id, thread, 0)
					}
				})
			})
		})
	}()
}

// lookRefusalText says, in words for the owner, why a look did not start.
func lookRefusalText(out map[string]any) string {
	switch reason, _ := out["refused"].(string); reason {
	case "running":
		return "Already looking around."
	case "paused":
		return "Turn the bot on to look around."
	case "off":
		return "Turn on Look around for this bot first."
	case "unsupported":
		if why, _ := out["reason"].(string); why != "" {
			return why
		}
		return "Look around isn’t available for this agent yet."
	case "now_limit":
		return "You can ask for 3 looks a day for each bot. Try tomorrow."
	case "daily_limit":
		return "Today’s look limit is reached. Try tomorrow."
	}
	return "Could not start a look. Try again."
}
