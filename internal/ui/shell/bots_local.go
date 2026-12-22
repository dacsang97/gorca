package shell

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/botavatar"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

func (a *App) localBotActions() bots.LocalActions {
	s := a.Bots
	run := func(key, method string, params map[string]any, after func(map[string]any)) {
		if s.Busy[key] {
			return
		}
		s.Busy[key] = true
		s.ActionError = ""
		a.botsDo("Bot action", "", key, botsCallTimeout, method, params, after)
	}
	upload := func(b bots.Bot, data []byte) {
		a.botsDo("Saving picture", b.ID, "", botsCallTimeout, "bots.avatar.upload", map[string]any{"botId": b.ID, "png": base64.StdEncoding.EncodeToString(data), "expectedAvatarRevision": b.AvatarRevision}, nil)
	}
	return bots.LocalActions{
		UploadAvatar: upload,
		GenerateAvatar: func(ctx context.Context, id, description string, finish func([]byte, error)) {
			go func() {
				data, err := botavatar.Generate(ctx, id, description)
				a.postUI(func() { finish(data, err); a.InvalidateViews() })
			}()
		},
		OnItemChange: func(b bots.Bot, it bots.Item, key, text string) {
			params := map[string]any{"botId": b.ID, "item": it.Number}
			method := "bots.items.owner.comment"
			if text == "" {
				method = "bots.items.owner.status"
				params["status"] = "done"
			} else {
				params["text"] = text
			}
			run(key, method, params, func(_ map[string]any) {
				if s.Drafts[key] == text {
					delete(s.Drafts, key)
				}
			})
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
				a.botsDo("Finishing sign-in", b.ID, key, botsConfirmTimeout, "bots.tools.finishSignIn", params, nil)
				return
			}
			a.botsDo("Signing in to "+t.Name, b.ID, key, botsConfirmTimeout, "bots.tools.connect", params, func(out map[string]any) {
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
				err := a.botsCall(botsCallTimeout, "bots.tools.details", map[string]any{"botId": b.ID, "name": e.Name}, &out)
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
				err := a.botsCall(botsConfirmTimeout, method, params, &out)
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
			run("schedule", "automation.create", map[string]any{"name": name, "prompt": prompt, "rrule": rule, "bot": map[string]string{"botId": b.ID, "runsIn": "chat", "resultsTo": "chat"}}, func(_ map[string]any) {
				if s.Schedule.BotID == b.ID {
					s.Schedule = bots.Schedule{}
				}
			})
		},
		OnAutomation: func(auto bots.Automation, action string) {
			params := map[string]any{"id": auto.ID}
			if action == "update" {
				params["updates"] = map[string]bool{"enabled": !auto.Enabled}
			}
			run(auto.ID, "automation."+action, params, nil)
		},
		OnCreate: func(d bots.NewBotRequest) {
			params := d.Params()
			run("create", "bots.create", params, func(out map[string]any) {
				var b bots.Bot
				bots.DecodeInto(out["bot"], &b)
				if len(d.PicturePNG) > 0 && b.ID != "" {
					upload(b, d.PicturePNG)
				}
				s.Page, s.GroupID, s.Editing, s.ChatID, s.Search = "", "", "", "", ""
				s.SelectedID, s.Tab = b.ID, bots.TabChat
				s.NewBot = nil
				a.botsMeta.focusNewBot = b.ID
				s.Folded = false
				a.SetActiveSection(apprail.SectionBots)
				if d.Template != nil {
					s.AskFor = b.ID
					s.PendingAsk = "Help me get started. " + d.Template.First
					for i, schedule := range d.Schedules {
						key := fmt.Sprintf("schedule-%s-%d", b.ID, i)
						a.botsDo("Creating schedule for "+b.Name, b.ID, key, botsCallTimeout, "automation.create", map[string]any{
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
			run("sources", "bots.import.sources", nil, func(out map[string]any) { bots.DecodeInto(out["sources"], &s.Sources) })
		},
		OnNewChat: func(b bots.Bot) {
			run("new-chat", "bots.session.start", map[string]any{"botId": b.ID}, func(out map[string]any) {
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
			run("remove", "bots.delete", map[string]any{"botId": b.ID}, func(_ map[string]any) { s.Confirm = ""; s.ClearKeys() })
		},
		OnRestore: func(b bots.Bot) {
			method := "bots.import.orca"
			if b.Status == "home_missing" {
				method = "bots.home.restore"
			}
			run("restore", method, map[string]any{"botId": b.ID}, nil)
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
			run("picture", "bots.update", map[string]any{"botId": b.ID, "updates": map[string]any{"avatar": avatar, "avatarColor": c, "avatarOutfit": o}}, nil)
		},
		OnUndo: func(b bots.Bot, id string) {
			run(id, "bots.memory.undo", map[string]any{"botId": b.ID, "rowId": id}, nil)
		},
		OnLookNow: func(b bots.Bot) {
			run("look-now", "bots.lookAround.lookNow", map[string]any{"botId": b.ID}, func(out map[string]any) {
				if reason, _ := out["refused"].(string); reason != "" {
					a.PostToast(reason)
				} else {
					a.PostToast("Looking around for " + b.Name)
				}
			})
		},
		OnSuggestion: func(b bots.Bot, id, action string) {
			run(id, "bots.suggestions."+action, map[string]any{"botId": b.ID, "suggestionId": id}, func(out map[string]any) {
				if action == "start" && s.SelectedID == b.ID {
					a.botsMeta.editorSeq++
					a.botsMeta.stashEditor()
					s.ChatID = ""
					s.AskFor = b.ID
					s.PendingAsk, _ = out["ask"].(string)
					s.Editing = ""
					s.Tab = bots.TabChat
				}
			})
		},
		OnStopWorker: func(b bots.Bot, w bots.Work) {
			run("stop-"+w.DispatchID, "orchestration.workerStop", map[string]any{"dispatch": w.DispatchID}, nil)
		},
		OnGroupCreate: func(name string, ids []string) {
			params := map[string]any{"name": name, "botIds": ids}
			method := "bots.groups.create"
			if g := s.EditGroup; g.ID != "" {
				method = "bots.groups.update"
				params["revision"] = g.Revision
				params["groupId"] = g.ID
			}
			run("create", method, params, func(out map[string]any) {
				var g bots.Group
				bots.DecodeInto(out["group"], &g)
				s.Page, s.Search = "", ""
				a.openBotRoom(g.ID, "", 0)
			})
		},
		OnRoom: a.openBotRoom,
		OnGroupSend: func(g bots.Group, thread, text string) {
			id, err := orcad.NewUUIDv4()
			if err != nil {
				s.ActionError = err.Error()
				return
			}
			run("send", "bots.groups.send", map[string]any{"groupId": g.ID, "threadId": thread, "revision": g.Revision, "messageId": id, "text": strings.TrimSpace(text)}, func(_ map[string]any) {
				delete(s.Drafts, g.ID+"/"+thread)
				if s.GroupID == g.ID && s.ThreadID == thread {
					a.openBotRoom(g.ID, thread, 0)
				}
			})
		},
		OnGroupStop: func(id, thread string) {
			run("stop", "bots.groups.stop", map[string]any{"groupId": id, "threadId": thread}, nil)
		},
		OnRoomLink: func(g bots.Group, link string) {
			a.openChatLink("folder:"+g.FolderWorkspaceID, link)
		},
		OnThread: func(g bots.Group) {
			run("thread", "bots.groups.newThread", map[string]any{"groupId": g.ID, "revision": g.Revision}, func(out map[string]any) {
				thread, _ := out["threadId"].(string)
				if s.GroupID == g.ID {
					a.openBotRoom(g.ID, thread, 0)
				}
			})
		},
	}
}

// Each navigation invalidates older replies, including a poll of the previous room.
func (a *App) openBotRoom(id, thread string, before int) {
	s := a.Bots
	s.ClearKeys()
	if s.GroupID != id || s.ThreadID != thread {
		s.Room = bots.Room{}
	}
	s.GroupID, s.ThreadID = id, thread
	a.botsMeta.roomSeq++
	seq := a.botsMeta.roomSeq
	go func() {
		var room bots.Room
		err := a.botsCall(botsCallTimeout, "bots.groups.read", map[string]any{"groupId": id, "threadId": thread, "beforeSequence": before}, &room)
		a.postUI(func() {
			if a.botsMeta.roomSeq != seq || s.GroupID != id || s.ThreadID != thread {
				return
			}
			if err != nil {
				s.ActionError = err.Error()
				a.InvalidateViews()
				return
			}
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
			time.AfterFunc(3*time.Second, func() {
				a.postUI(func() {
					if a.currentSection() == apprail.SectionBots && a.botsMeta.roomSeq == seq && s.GroupID == id && s.ThreadID == thread {
						a.openBotRoom(id, thread, 0)
					}
				})
			})
		})
	}()
}
