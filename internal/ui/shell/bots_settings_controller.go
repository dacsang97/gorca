package shell

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

var _ = theme.Dark
var _ = uikit.ToneAccent
var _ = ui.NewTextBuffer

// loadUpNextUnseen reads every bot's Up next unseen count once per refresh.
func (a *App) loadUpNextUnseen() map[string]int {
	var out map[string]any
	if a.botsCall(botsCallTimeout, "bots.upNext.unseen", map[string]any{}, &out) != nil {
		return nil
	}
	return bots.ParseUnseenCounts(out)
}

// loadBotsPageExtras reads one bot's Phase 7 data off the UI thread: memory history, tidy-up
// view, skills scan, Look around Up next, and its SOUL.md/MEMORY.md home files (read-only).
func (a *App) loadBotsPageExtras(b bots.Bot, d *bots.Detail) {
	var hist map[string]any
	if a.botsCall(botsCallTimeout, "bots.memory.history", map[string]any{"botId": b.ID}, &hist) == nil {
		d.MemoryHistory = bots.ParseMemoryHistory(hist)
	}
	var tidy map[string]any
	if a.botsCall(botsCallTimeout, "bots.tidyUp.get", map[string]any{"botId": b.ID}, &tidy) == nil {
		d.TidyUp = bots.ParseTidyUpView(tidy)
	}
	var scan map[string]any
	if a.botsCallForHost(b.HostID, botsCallTimeout, "bots.skillProjects.scan", map[string]any{"botId": b.ID}, &scan) == nil {
		d.Skills = bots.ParseSkillScan(scan)
	}
	var act map[string]any
	if a.botsCall(botsCallTimeout, "bots.activity", map[string]any{"botId": b.ID}, &act) == nil {
		d.UpNext = bots.ParseUpNext(act)
	}
	err := a.withBotHomeClient(b, func(ctx context.Context, cl *orcarpc.Client) error {
		for _, file := range []string{"SOUL.md", "MEMORY.md"} {
			text, err := readBotHomeText(ctx, cl, b.WorkspaceID, file)
			if err != nil {
				d.HomeFile(file).Err = err.Error()
			} else {
				d.SetHomeFile(file, text)
			}
		}
		if entries, err := cl.FilesReadDir(ctx, b.WorkspaceID, "memory"); err == nil {
			topics := &bots.MemoryTopicFiles{}
			for _, entry := range entries {
				if entry.Directory() || entry.IsSymlink || !strings.HasSuffix(strings.ToLower(entry.Name), ".md") {
					continue
				}
				if entry.Name == "archive.md" {
					topics.Archive = true
				} else {
					topics.Files = append(topics.Files, entry.Name)
				}
			}
			slices.Sort(topics.Files)
			d.MemoryTopics = topics
		}
		return nil
	})
	if err != nil {
		d.HomeFile("SOUL.md").Err = err.Error()
		d.HomeFile("MEMORY.md").Err = err.Error()
	}
}

func (a *App) withBotHomeClient(b bots.Bot, run func(context.Context, *orcarpc.Client) error) error {
	if b.WorkspaceID == "" {
		return fmt.Errorf("this bot's home is not reachable from here")
	}
	ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
	defer cancel()
	if b.HostID != "" && b.HostID != "local" {
		return a.withMachineClient(ctx, b.HostID, run)
	}
	cl := a.Client()
	if cl == nil || cl.Local == nil {
		return fmt.Errorf("this bot's home is not reachable from here")
	}
	return run(ctx, &orcarpc.Client{Local: cl.Local})
}

func readBotHomeText(ctx context.Context, cl *orcarpc.Client, workspace, file string) (string, error) {
	result, err := cl.FilesRead(ctx, workspace, file)
	if err != nil {
		return "", err
	}
	if result.IsBinary || result.Truncated {
		return "", fmt.Errorf("%s cannot be loaded as a complete text file", file)
	}
	return result.Content, nil
}

// wireBotsPhase7Callbacks attaches the Phase 7 callbacks to the Bots area.
func (a *App) wireBotsPhase7Callbacks(cb *bots.Callbacks) {
	upd := func(b bots.Bot, updates map[string]any) {
		a.botsDo("Saving "+b.Name, b.ID, "", botsCallTimeout, "bots.update", map[string]any{"botId": b.ID, "updates": updates}, nil)
	}
	cb.OnItemAnswerFree = func(b bots.Bot, it bots.Item, ask int, text string) {
		a.botsDo("Answering", b.ID, "", botsCallTimeout, "bots.items.owner.comment", map[string]any{
			"botId": b.ID, "item": it.Number, "text": text, "questionEvent": it.QuestionEvent, "expectedVersion": it.Version,
		}, nil)
	}
	cb.OnItemComment = func(b bots.Bot, it bots.Item, text string) {
		a.botsDo("Commenting", b.ID, "", botsCallTimeout, "bots.items.owner.comment", map[string]any{
			"botId": b.ID, "item": it.Number, "text": text, "expectedVersion": it.Version,
		}, nil)
	}
	cb.OnItemStatus = func(b bots.Bot, it bots.Item, status string) {
		a.botsDo("Updating item", b.ID, "", botsCallTimeout, "bots.items.owner.status", map[string]any{
			"botId": b.ID, "item": it.Number, "status": status,
		}, nil)
	}
	cb.OnItemSnooze = func(b bots.Bot, it bots.Item, untilMS int64) {
		a.botsDo("Snoozing", b.ID, "", botsCallTimeout, "bots.items.owner.snooze", map[string]any{
			"botId": b.ID, "item": it.Number, "until": untilMS,
		}, nil)
	}
	cb.OnItemReassign = func(b bots.Bot, it bots.Item, toBotID string) {
		a.botsDo("Reassigning item", b.ID, "", botsCallTimeout, "bots.items.owner.reassign", map[string]any{
			"botId": b.ID, "item": it.Number, "to": toBotID,
		}, nil)
	}
	cb.OnItemLink = func(b bots.Bot, it bots.Item, ref string) {
		a.botsDo("Linking item", b.ID, "", botsCallTimeout, "bots.items.link", map[string]any{
			"id": strconv.Itoa(it.Number), "ref": []string{ref},
		}, nil)
	}
	cb.OnItemOpenLink = func(b bots.Bot, it bots.Item, link bots.ItemLink) {
		switch link.Kind {
		case "worktree", "dispatch":
			a.SetActiveSection("workspaces")
			a.ActivateWorktree(link.Ref)
		case "chat":
			a.Bots.SelectedID, a.Bots.Tab = b.ID, bots.TabChat
			a.InvalidateViews()
		case "automation":
			a.Bots.OpenAutomation(b.ID, strings.TrimPrefix(link.Ref, "automation:"))
			a.InvalidateViews()
		default:
			if a.OpenSafeURL != nil {
				a.OpenSafeURL(link.Ref)
			}
		}
	}
	cb.OnOpenAutomation = func(b bots.Bot, automationID string) {
		a.Bots.OpenAutomation(b.ID, automationID)
		a.InvalidateViews()
	}
	cb.OnAutomationToggle = func(b bots.Bot, auto bots.Automation, enabled bool) {
		a.botsDo("Updating automation", b.ID, "", botsCallTimeout, "automation.update", map[string]any{
			"id": auto.ID, "updates": map[string]any{"enabled": enabled},
		}, nil)
	}
	cb.OnAutomationDelete = func(b bots.Bot, auto bots.Automation) {
		a.botsDo("Deleting automation", b.ID, "", botsCallTimeout, "automation.delete", map[string]any{"id": auto.ID}, nil)
	}
	cb.OnAutomationRuns = func(b bots.Bot, auto bots.Automation) {
		key := "automation-" + b.ID + "-" + auto.ID + "-runs"
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "automation.runs", map[string]any{"automationId": auto.ID, "limit": 20}, &out)
			runs := bots.ParseAutomationRuns(out)
			a.postUI(func() {
				delete(a.Bots.Busy, key)
				if err != nil {
					a.PostToast("Loading run history failed: " + err.Error())
					a.InvalidateViews()
					return
				}
				d := a.Bots.Detail(b.ID)
				if d.AutomationRuns == nil {
					d.AutomationRuns = map[string][]bots.AutomationRun{}
				}
				d.AutomationRuns[auto.ID] = runs
				a.InvalidateViews()
			})
		}()
	}
	cb.OnSetTidyUp = func(b bots.Bot, on bool, every, at string) {
		upd(b, map[string]any{"tidyUp": map[string]any{"on": on, "every": every, "at": at}})
	}
	cb.OnTidyUpNow = func(b bots.Bot) {
		a.botsDo("Tidying memory", b.ID, "", botsCallTimeout, "bots.tidyUp.now", map[string]any{"botId": b.ID}, func(out map[string]any) {
			if reason, _ := out["refused"].(string); reason != "" {
				a.PostToast("Memory upkeep did not start: " + reason)
			}
		})
	}
	cb.OnTidyUpUndo = func(b bots.Bot, rowID string) {
		a.botsCallAsync("Undoing tidy-up", b.ID, "", botsCallTimeout, "bots.tidyUp.undo", map[string]any{"botId": b.ID, "rowId": rowID})
	}
	cb.OnMemoryHistory = func(b bots.Bot) {
		a.botsCallAsync("Loading memory history", b.ID, "", botsCallTimeout, "bots.memory.history", map[string]any{"botId": b.ID})
	}
	cb.OnMemoryEdit = func(b bots.Bot, fact, text string) {
		params := map[string]any{"botId": b.ID, "text": text}
		if strings.TrimSpace(fact) != "" {
			params["fact"] = fact
		}
		a.botsDo("Saving memory", b.ID, "", botsCallTimeout, "bots.memory.edit", params, nil)
	}
	cb.OnMemoryForget = func(b bots.Bot, fact string) {
		a.botsDo("Forgetting", b.ID, "", botsCallTimeout, "bots.memory.forget", map[string]any{"botId": b.ID, "fact": fact}, nil)
	}
	cb.OnMemoryUndo = func(b bots.Bot, rowID string) {
		a.botsCallAsync("Undoing memory change", b.ID, "", botsCallTimeout, "bots.memory.undo", map[string]any{"botId": b.ID, "id": rowID})
	}
	cb.OnMemoryAutoUnfold = func(b bots.Bot, on bool) {
		upd(b, map[string]any{"memoryAutoUnfold": on})
	}
	cb.OnLoadSkillScan = func(b bots.Bot) {
		go func() {
			var out map[string]any
			err := a.botsCallForHost(b.HostID, botsCallTimeout, "bots.skillProjects.scan", map[string]any{"botId": b.ID}, &out)
			scan := bots.ParseSkillScan(out)
			a.postUI(func() {
				if err != nil {
					a.PostToast("Scanning skills failed: " + err.Error())
				} else {
					d := a.Bots.Detail(b.ID)
					d.Skills = scan
					a.Bots.Details[b.ID] = d
				}
				a.InvalidateViews()
			})
		}()
	}
	cb.OnReviewSkillProject = func(b bots.Bot, repoID string, done func(*bots.SkillProjectReview, error)) {
		go func() {
			var out struct {
				Review *bots.SkillProjectReview `json:"review"`
			}
			err := a.botsCallForHost(b.HostID, botsCallTimeout, "bots.skillProjects.scan", map[string]any{"botId": b.ID, "reviewRepoId": repoID}, &out)
			a.postUI(func() { done(out.Review, err); a.InvalidateViews() })
		}()
	}
	cb.OnChangeSkillProject = func(b bots.Bot, repoID, digest string, done func(error)) {
		updates := map[string]any{"skillProjectUnlink": repoID}
		if digest != "" {
			updates = map[string]any{"skillProjectReview": map[string]any{"repoId": repoID, "digest": digest}}
		}
		go func() {
			err := a.botsCallForHost(b.HostID, botsCallTimeout, "bots.update", map[string]any{"botId": b.ID, "updates": updates}, nil)
			a.postUI(func() { done(err); a.InvalidateViews() })
			if err == nil {
				a.refreshBots(false, b.ID)
			}
		}()
	}
	cb.OnLookAroundUpdate = func(b bots.Bot, changes map[string]any) {
		upd(b, map[string]any{"lookAround": changes})
	}
	cb.OnLookNow = func(b bots.Bot) {
		a.botsCallAsync("Look around", b.ID, "", botsCallTimeout, "bots.lookAround.lookNow", map[string]any{"botId": b.ID})
	}
	cb.OnSuggestionStart = func(b bots.Bot, sug bots.Suggestion) { a.startBotSuggestion(b, sug) }
	cb.OnSuggestionDismiss = func(b bots.Bot, sug bots.Suggestion) {
		a.botsCallAsync("Dismissing suggestion", b.ID, "", botsCallTimeout, "bots.suggestions.dismiss", map[string]any{"botId": b.ID, "suggestionId": sug.ID})
	}
	cb.OnUpNextSeen = func(b bots.Bot) {
		a.botsCallAsync("Marking Up next seen", b.ID, "", botsCallTimeout, "bots.upNext.seen", map[string]any{"botId": b.ID})
	}
	cb.OnLoadHomeFile = func(b bots.Bot, file string) { a.loadBotHomeFile(b, file) }
	cb.OnSaveHomeFile = func(b bots.Bot, file, text string) { a.saveBotHomeFile(b, file, text) }
	cb.OnToolAdd = func(b bots.Bot, source, name string) {
		params := map[string]any{"botId": b.ID, "source": source}
		if name != "" {
			params["name"] = name
		}
		a.botsDo("Adding tool", b.ID, "", botsCallTimeout, "bots.tools.add", params, nil)
	}
	cb.OnToolAddConfig = func(b bots.Bot, name string, config map[string]any) {
		a.botsDo("Adding tool", b.ID, "", botsCallTimeout, "bots.tools.add", map[string]any{"botId": b.ID, "name": name, "config": config}, nil)
	}
	cb.OnToolDetails = func(b bots.Bot, t bots.Tool) { a.loadBotToolDetails(b, t) }
	cb.OnToolEdit = func(b bots.Bot, t bots.Tool, config map[string]any) {
		a.botsDo("Saving tool", b.ID, "", botsCallTimeout, "bots.tools.update", map[string]any{"botId": b.ID, "name": t.Name, "config": config}, nil)
	}
	cb.OnToolConnect = func(b bots.Bot, t bots.Tool) {
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.tools.connect", map[string]any{"botId": b.ID, "name": t.Name}, &out)
			authURL, _ := out["authorizationUrl"].(string)
			a.postUI(func() {
				d := a.Bots.Detail(b.ID)
				if d.SignInStatus == nil {
					d.SignInStatus = map[string]bots.SignInStatus{}
				}
				if err != nil {
					a.PostToast("Sign-in failed: " + err.Error())
					d.SignInStatus[t.Name] = bots.SignInStatus{Status: "failed", Error: err.Error()}
				} else {
					d.SignInStatus[t.Name] = bots.SignInStatus{Status: "waiting"}
					if authURL != "" && a.OpenSafeURL != nil {
						a.OpenSafeURL(authURL)
					}
				}
				a.InvalidateViews()
			})
		}()
	}
	cb.OnToolFinishSignIn = func(b bots.Bot, t bots.Tool, address string) {
		a.botsDo("Finishing sign-in", b.ID, "", botsCallTimeout, "bots.tools.finishSignIn", map[string]any{"botId": b.ID, "name": t.Name, "address": address}, nil)
	}
	cb.OnToolSignInStatus = func(b bots.Bot, t bots.Tool) {
		go func() {
			var out map[string]any
			err := a.botsCall(botsCallTimeout, "bots.tools.signInStatus", map[string]any{"botId": b.ID, "name": t.Name}, &out)
			a.postUI(func() {
				d := a.Bots.Detail(b.ID)
				if d.SignInStatus == nil {
					d.SignInStatus = map[string]bots.SignInStatus{}
				}
				if err != nil {
					a.PostToast("Checking sign-in failed: " + err.Error())
				} else {
					var st bots.SignInStatus
					bots.DecodeInto(out, &st)
					d.SignInStatus[t.Name] = st
				}
				a.InvalidateViews()
			})
		}()
	}
	cb.OnSetModel = func(b bots.Bot, model, effort string) {
		updates := map[string]any{"model": model}
		if strings.TrimSpace(model) == "" {
			updates["model"] = nil
		}
		upd(b, updates)
	}
}

func (a *App) loadBotToolDetails(b bots.Bot, t bots.Tool) {
	key := "tool-" + b.ID + "-" + t.Name + "-details"
	go func() {
		var out map[string]any
		err := a.botsCall(botsCallTimeout, "bots.tools.details", map[string]any{"botId": b.ID, "name": t.Name}, &out)
		var td bots.ToolDetails
		if err == nil {
			bots.DecodeInto(out["tool"], &td)
		}
		a.postUI(func() {
			delete(a.Bots.Busy, key)
			if err != nil {
				a.PostToast("Loading tool details failed: " + err.Error())
			} else {
				d := a.Bots.Detail(b.ID)
				if d.ToolDetails == nil {
					d.ToolDetails = map[string]bots.ToolDetails{}
				}
				d.ToolDetails[t.Name] = td
			}
			a.InvalidateViews()
		})
	}()
}

func (a *App) loadBotHomeFile(b bots.Bot, file string) {
	go func() {
		var text string
		err := a.withBotHomeClient(b, func(ctx context.Context, cl *orcarpc.Client) error {
			var err error
			text, err = readBotHomeText(ctx, cl, b.WorkspaceID, file)
			return err
		})
		a.postUI(func() {
			d := a.Bots.Detail(b.ID)
			if err != nil {
				h := d.HomeFile(file)
				h.Err = err.Error()
			} else {
				d.SetHomeFile(file, text)
			}
			a.InvalidateViews()
		})
	}()
}

func (a *App) saveBotHomeFile(b bots.Bot, file, text string) {
	base := a.Bots.Detail(b.ID).HomeFile(file).Base
	go func() {
		var disk string
		var conflict bool
		err := a.withBotHomeClient(b, func(ctx context.Context, cl *orcarpc.Client) error {
			res, err := cl.FilesWriteIfUnchanged(ctx, b.WorkspaceID, file, text, orcarpc.DiskBaselineSignature(base), 0)
			if err != nil {
				return err
			}
			conflict = res.Conflict
			if conflict {
				disk, err = readBotHomeText(ctx, cl, b.WorkspaceID, file)
				return err
			}
			disk = text
			return nil
		})
		a.postUI(func() {
			d := a.Bots.Detail(b.ID)
			h := d.HomeFile(file)
			if err != nil {
				h.Err = "Saving " + file + " failed: " + err.Error()
			} else {
				if !conflict {
					h.Base = text
				}
				d.SetHomeFile(file, disk)
			}
			a.InvalidateViews()
		})
	}()
}

// startBotSuggestion starts a Look around suggestion: the backend hands back its ask, which the
// client sends as the owner's own words into the bot's Home Chat.
func (a *App) startBotSuggestion(b bots.Bot, sug bots.Suggestion) {
	go func() {
		var out map[string]any
		if err := a.botsCall(botsCallTimeout, "bots.suggestions.start", map[string]any{"botId": b.ID, "suggestionId": sug.ID}, &out); err != nil {
			a.postUI(func() { a.PostToast("Starting the suggestion failed: " + err.Error()) })
			return
		}
		ask, _ := out["ask"].(string)
		if strings.TrimSpace(ask) == "" {
			ask = sug.Ask
		}
		var chat struct {
			SessionID string `json:"sessionId"`
		}
		if a.botsCall(botsCallTimeout, "bots.chat.open", map[string]any{"botId": b.ID}, &chat) == nil && chat.SessionID != "" && strings.TrimSpace(ask) != "" {
			if cl := a.Client(); cl != nil {
				if err := cl.AgentSessionSend(context.Background(), chat.SessionID, 1, ask, nil); err != nil {
					a.PostToast("Sending the suggestion failed: " + err.Error())
				}
			}
		}
		a.postUI(func() {
			a.Bots.SelectedID, a.Bots.Tab = b.ID, bots.TabChat
			a.InvalidateViews()
		})
		a.refreshBots(false, b.ID)
	}()
}

var _ = orcarpc.AutomationItem{}
var _ = time.Now

// setBotsGlobalSetting writes one Settings -> Bots choice through the existing settings.update
// persistence path, then reloads the bot list so the rail and Settings reflect it.
func (a *App) setBotsGlobalSetting(key string, value any) {
	go func() {
		var out map[string]any
		err := a.botsCall(botsCallTimeout, "settings.update", map[string]any{key: value}, &out)
		a.postUI(func() {
			if err != nil {
				a.PostToast("Saving bot settings failed: " + err.Error())
				a.InvalidateViews()
			}
		})
		if err == nil {
			a.refreshBots(false, "")
			a.postUI(func() { a.InvalidateViews() })
		}
	}()
}

// openBotSettingsFromSettings jumps from Settings -> Bots to a bot's own Settings tab.
func (a *App) openBotSettingsFromSettings(botID string) {
	a.postUI(func() {
		if a.Bots == nil {
			return
		}
		a.Bots.SelectedID, a.Bots.Tab = botID, bots.TabSettings
		a.SetActiveSection("bots")
		if w := a.settingsWindow.Load(); w != nil {
			w.Close()
		}
		a.InvalidateViews()
	})
}
