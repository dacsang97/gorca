package shell

import (
	"context"
	"encoding/base64"
	"errors"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Bots RPCs use the local socket on this computer (so orcad recognises the desktop by the file it
// runs from) and fall back to the paired WebSocket when viewing another machine. Pairing relay
// helpers keep using botsLocal.

var errBotsNotHere = errors.New("Bots on another computer are managed on that computer, or from your paired phone.")

const (
	botsCallTimeout    = 20 * time.Second
	botsConfirmTimeout = 3 * time.Minute // orcad may be waiting on its own confirmation dialog
	botsMetaEvery      = time.Minute
	botsMetaOffScreen  = 5 * time.Minute
)

type botsMeta struct {
	files       botFilesPanel
	focusNewBot string
	roomSeq     uint64
	editorSeq   uint64
	enabled     atomic.Bool
	lastPoll    atomic.Int64
	polling     atomic.Bool
	repoll      atomic.Bool
	opening     atomic.Bool
	layoutRead  atomic.Bool   // the saved sidebar layout was taken in
	seq         atomic.Uint64 // numbers each reload in the order started
	memOrig     string        // MEMORY.md as loaded, to tell what the owner changed
	editorDoc   *editorpane.DocState
	// machineName is this computer's name as its own runtime reports it.
	machineName atomic.Pointer[string]
	// rooms are the group chats opened, by group and thread: each keeps its draft and place.
	// room is the one last shown; responder is the bot its composer shows model and permission for.
	rooms      map[string]*chatpane.SessionState
	room       string
	responder  string
	drafts     map[botFileKey]botFileDraft
	permCancel map[string]context.CancelFunc // bot id -> its permission request still waiting
	forks      map[string]*botForkIntent     // "source session|reply id" -> its fork, until it is settled
	// layoutSaves are the sidebar layouts still to write, oldest first, one per client;
	// layoutSaving is set while their writer runs. layoutMu guards both.
	layoutMu     sync.Mutex
	layoutSaves  []sidebarLayoutSave
	layoutSaving bool
}

// sidebarLayoutSave is a layout and the client it was made on.
type sidebarLayoutSave struct {
	local  *orcarpc.LocalClient
	layout bots.SidebarLayout
}

func (a *App) botsLocal() (*orcarpc.LocalClient, error) {
	cl := a.Client()
	if cl == nil || cl.Local == nil {
		return nil, errBotsNotHere
	}
	return cl.Local, nil
}

func (a *App) callBotRPC(ctx context.Context, cl *orcarpc.Client, method string, params any, out any) error {
	if cl == nil {
		return errBotsNotHere
	}
	if cl.Local != nil {
		return cl.Local.Call(ctx, method, params, out)
	}
	return cl.Call(ctx, method, params, out)
}

func (a *App) botsCall(timeout time.Duration, method string, params any, out any) error {
	cl := a.Client()
	if cl == nil {
		return errBotsNotHere
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return a.callBotRPC(ctx, cl, method, params, out)
}

// resetBotsForMachine drops the outgoing machine's bots state and forces the next refresh to poll
// the newly selected machine immediately. Any in-flight reload from the old machine is ignored.
func (a *App) resetBotsForMachine() {
	seq := a.botsMeta.seq.Add(1)
	a.botsMeta.enabled.Store(false)
	a.botsMeta.lastPoll.Store(0)
	a.botsMeta.layoutRead.Store(false)
	a.botsMeta.editorSeq++
	a.botsMeta.roomSeq++
	a.botsMeta.editorDoc = nil
	a.botsMeta.memOrig = ""
	a.botsMeta.drafts = nil
	if a.Bots == nil {
		return
	}
	s := a.Bots
	s.Applied = seq
	s.Bots = nil
	s.Groups = nil
	s.Details = map[string]*bots.Detail{}
	s.SelectedID = ""
	s.GroupID = ""
	s.ChatID = ""
	s.Editing = ""
	s.Page = ""
	s.Err = ""
	s.Unavailable = ""
	s.ActionError = ""
	s.OpenFailure = ""
	s.Loading = false
	s.IsDesktop = true
	s.ClearKeys()
	s.Rev.Touch()
}

// saveSidebarLayout keeps the layout in the profile's ui settings, so the next run starts with it.
// It writes off the UI thread, one at a time: a change made during a write replaces the one
// waiting, so the latest layout is always written last. Each goes to the client it was made on.
func (a *App) saveSidebarLayout(layout bots.SidebarLayout) {
	local, err := a.botsLocal()
	if err != nil {
		log.Printf("gorca: bots: saving the sidebar layout: %v", err)
		return
	}
	m := &a.botsMeta
	m.layoutMu.Lock()
	defer m.layoutMu.Unlock()
	save := sidebarLayoutSave{local, layout}
	if n := len(m.layoutSaves); n > 0 && m.layoutSaves[n-1].local == local {
		m.layoutSaves[n-1] = save
	} else {
		m.layoutSaves = append(m.layoutSaves, save)
	}
	if !m.layoutSaving {
		m.layoutSaving = true
		go a.writeSidebarLayouts()
	}
}

// writeSidebarLayouts writes the waiting layouts and returns once there are none.
func (a *App) writeSidebarLayouts() {
	m := &a.botsMeta
	for {
		m.layoutMu.Lock()
		if len(m.layoutSaves) == 0 {
			m.layoutSaving = false
			m.layoutMu.Unlock()
			return
		}
		save := m.layoutSaves[0]
		m.layoutSaves = slices.Delete(m.layoutSaves, 0, 1)
		m.layoutMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
		var out map[string]any
		if err := save.local.Call(ctx, "ui.set", map[string]any{bots.SidebarUIKey: save.layout}, &out); err != nil {
			log.Printf("gorca: bots: saving the sidebar layout: %v", err)
		}
		cancel()
	}
}

// pollBotsMeta keeps the rail's Bots entry current (shown when bots are on; a dot when one needs
// the owner), off the UI thread. On the Bots screen it reloads everything once a minute; off it,
// only the sidebar list and its chats, and rarely: the dot then shows what was last loaded.
func (a *App) pollBotsMeta(onScreen bool) {
	m := &a.botsMeta
	if a.Client() == nil {
		return // not connected yet: ask once it is
	}
	every := botsMetaOffScreen
	if onScreen {
		every = botsMetaEvery
	}
	if time.Since(time.UnixMilli(m.lastPoll.Load())) < every {
		return
	}
	if !m.polling.CompareAndSwap(false, true) {
		if m.lastPoll.Load() == 0 {
			m.repoll.Store(true)
			if !m.polling.CompareAndSwap(false, true) {
				return
			}
			m.repoll.Store(false)
		} else {
			return
		}
	}
	m.lastPoll.Store(time.Now().UnixMilli())
	go func() {
		defer func() {
			m.polling.Store(false)
			if m.repoll.Swap(false) {
				a.InvalidateViews()
			}
		}()
		if onScreen {
			a.refreshBots(false, "")
		} else {
			a.refreshBotsList()
		}
	}()
}

// loadBotsSidebarLayout reads the saved sidebar layout: the layout (nil when none was saved) and
// whether the read worked at all, so a failed read is tried again.
func (a *App) loadBotsSidebarLayout() (*bots.SidebarLayout, bool) {
	var out struct {
		UI map[string]any `json:"ui"`
	}
	if a.botsCall(botsCallTimeout, "ui.get", map[string]any{}, &out) != nil {
		return nil, false
	}
	return bots.ParseSidebarLayout(out.UI[bots.SidebarUIKey]), true
}

// refreshBots reloads the bots and the bots' page data: every bot's, or only bot only's.
func (a *App) refreshBots(showLoading bool, only string) { a.reloadBots(showLoading, only, true) }

// refreshBotsList reloads sidebar rows without opening settings, memory or tools.
func (a *App) refreshBotsList() { a.reloadBots(false, "", false) }

func (a *App) reloadBots(showLoading bool, only string, pages bool) {
	seq := a.botsMeta.seq.Add(1) // taken in the order started: an older answer never overwrites a newer one
	if showLoading {
		a.postUI(func() { a.Bots.Loading = true; a.InvalidateViews() })
	}
	var list struct {
		Bots        []map[string]any `json:"bots"`
		BotsEnabled bool             `json:"botsEnabled"`
		IsDesktop   *bool            `json:"isDesktop"`
	}
	err := a.botsCall(botsCallTimeout, "bots.list", map[string]any{}, &list)
	if err != nil {
		if !errors.Is(err, errBotsNotHere) {
			log.Printf("gorca: bots: %v", err)
		}
		a.postUI(func() {
			if seq <= a.Bots.Applied {
				return
			}
			a.Bots.Loading = false
			if errors.Is(err, errBotsNotHere) {
				a.Bots.Unavailable = err.Error()
			} else {
				a.Bots.Err = err.Error()
			}
			a.InvalidateViews()
		})
		return
	}
	// Read again with the pages: the runtime may have restarted or been renamed.
	if pages || a.botsMeta.machineName.Load() == nil {
		var status orcarpc.StatusResult
		if a.botsCall(botsCallTimeout, "status.get", map[string]any{}, &status) == nil && status.MachineName != "" {
			a.botsMeta.machineName.Store(&status.MachineName)
		}
	}
	var rooms struct{ Groups []bots.Group }
	if list.BotsEnabled {
		if err := a.botsCall(botsCallTimeout, "bots.groups.list", map[string]any{}, &rooms); err != nil {
			log.Printf("gorca: loading groups: %v", err)
		}
	}
	r := bots.Refresh{Seq: seq, IsDesktop: list.IsDesktop == nil || *list.IsDesktop}
	if !a.botsMeta.layoutRead.Load() {
		r.Layout, r.LayoutRead = a.loadBotsSidebarLayout()
	}
	var sidebarIDs []string
	for _, rec := range list.Bots {
		b := bots.BotFromRecord(rec)
		if strings.HasPrefix(b.Avatar, "upload:") && bots.Picture(b.Avatar) == nil {
			var img struct{ Avatar, PNG string }
			if a.botsCall(botsCallTimeout, "bots.avatar.read", map[string]string{"botId": b.ID}, &img) == nil && img.Avatar == b.Avatar {
				if data, err := base64.StdEncoding.DecodeString(img.PNG); err == nil {
					bots.CachePicture(b.Avatar, data)
				}
			}
		}
		r.Bots = append(r.Bots, b)
		if !pages && list.BotsEnabled && b.Status != "imported" && b.Status != "home_missing" {
			sidebarIDs = append(sidebarIDs, b.ID)
		}
	}
	if pages && list.BotsEnabled && len(r.Bots) > 0 {
		r.Details = map[string]*bots.Detail{}
		for _, b := range r.Bots {
			if only == "" || only == b.ID {
				r.Details[b.ID] = a.loadBotPage(b)
			}
		}
		// What is the same for every bot is read once, not once per bot.
		r.Automations, r.Listener = a.loadBotsShared()
	}
	a.postUI(func() {
		if seq <= a.Bots.Applied {
			return
		}
		a.botsMeta.enabled.Store(list.BotsEnabled)
		a.Bots.Groups = rooms.Groups
		a.Bots.Loading, a.Bots.Err, a.Bots.Unavailable = false, "", ""
		if !list.BotsEnabled {
			a.Bots.Unavailable = "Bots are disabled for this profile."
		}
		if a.Bots.Apply(r) && r.LayoutRead {
			a.botsMeta.layoutRead.Store(true)
		}
		a.InvalidateViews()
	})
	// Publish the bot list first so a slow chat read never holds up the sidebar.
	for _, id := range sidebarIDs {
		if a.botsMeta.seq.Load() != seq {
			break
		}
		if chats, err := a.botChats(id); err == nil {
			a.postUI(func() {
				if d := a.Bots.Details[id]; d != nil && a.Bots.Applied == seq {
					d.Chats = chats
					a.InvalidateViews()
				}
			})
		}
	}
}

func (a *App) botChats(id string) ([]bots.Chat, error) {
	var out struct{ Chats []bots.Chat }
	err := a.botsCall(botsCallTimeout, "bots.chats", map[string]any{"botId": id}, &out)
	return out.Chats, err
}

// loadBotPage reads what one bot's page holds that is its own.
func (a *App) loadBotPage(b bots.Bot) *bots.Detail {
	d := &bots.Detail{}
	target := map[string]any{"botId": b.ID}
	var history struct{ Rows []bots.MemoryRow }
	if a.botsCall(botsCallTimeout, "bots.memory.history", target, &history) == nil {
		d.Memory = history.Rows
	}
	d.Chats, _ = a.botChats(b.ID)
	var activity struct {
		UpNext struct{ Items []bots.Suggestion }
	}
	if b.LookAroundOn && a.botsCall(botsCallTimeout, "bots.activity", target, &activity) == nil {
		d.Suggestions = activity.UpNext.Items
	}
	var work struct{ Work []bots.Work }
	if a.botsCall(botsCallTimeout, "bots.work.list", target, &work) == nil {
		d.Work = work.Work
	}

	a.loadChatActivity(b.ID, d)
	var items struct {
		Items []bots.Item `json:"items"`
	}
	if a.botsCall(botsCallTimeout, "bots.items.owner.list", map[string]any{"botId": b.ID}, &items) == nil {
		d.Items = items.Items
	}
	var tools struct {
		Own            []bots.Tool `json:"own"`
		Inherited      []bots.InheritedTool
		HostMcpServers *bool
		Problems       map[string]struct{ Kind, Detail string }
	}
	if err := a.botsCall(botsCallTimeout, "bots.tools.list", target, &tools); err == nil {
		d.Tools, d.Inherited, d.HostServers = tools.Own, tools.Inherited, tools.HostMcpServers
		for i, tool := range d.Tools {
			if problem := tools.Problems[tool.Name]; problem.Kind == "start" || problem.Kind == "unconfirmed" {
				d.Tools[i].Problem = problem.Detail
			}
		}
	} else {
		d.ToolsError = err.Error()
	}
	var hooks struct {
		Hooks []bots.Hook `json:"hooks"`
	}
	if a.botsCall(botsCallTimeout, "webhooks.list", map[string]any{"botId": b.ID}, &hooks) == nil {
		d.Hooks = hooks.Hooks
	}
	return d
}

// loadBotsShared reads the automations (sorted by bot) and the webhook listener: two calls, however
// many bots there are.
func (a *App) loadBotsShared() (map[string][]bots.Automation, *bots.Listener) {
	var listener *bots.Listener
	var l bots.Listener
	if a.botsCall(botsCallTimeout, "webhooks.listener", map[string]any{}, &l) == nil {
		listener = &l
	}
	var autos struct {
		Automations []map[string]any `json:"automations"`
	}
	if a.botsCall(botsCallTimeout, "automation.list", map[string]any{}, &autos) != nil {
		return nil, listener
	}
	return botsAutomationsOf(autos.Automations), listener
}

// botsAutomationsOf groups automation.list's records by the bot they belong to.
func botsAutomationsOf(records []map[string]any) map[string][]bots.Automation {
	out := map[string][]bots.Automation{}
	for _, au := range records {
		bot, _ := au["bot"].(map[string]any)
		id, _ := bot["botId"].(string)
		if id == "" {
			continue
		}
		aid, _ := au["id"].(string)
		name, _ := au["name"].(string)
		pre := ""
		if pc, ok := au["precheck"].(map[string]any); ok {
			pre, _ = pc["command"].(string)
		}
		enabled, _ := au["enabled"].(bool)
		next, _ := au["nextRunAt"].(float64)
		prompt, _ := au["prompt"].(string)
		out[id] = append(out[id], bots.Automation{Prompt: prompt, ID: aid, Name: name, Precheck: pre, Enabled: enabled, NextRunAt: int64(next)})
	}
	return out
}

// showBotKey keeps a webhook key on screen for bots.KeyShownFor, then takes it off.
func (a *App) showBotKey(hookID, key string, fresh bool) {
	a.Bots.ShowKey(hookID, key, fresh, time.Now())
	time.AfterFunc(bots.KeyShownFor+time.Second, func() {
		a.postUI(func() {
			if a.Bots.ExpireKeys(time.Now()) {
				a.InvalidateViews()
			}
		})
	})
}

func (a *App) botsAttention() bool {
	if a.Bots == nil {
		return false
	}
	for _, b := range a.Bots.Bots {
		if a.Bots.NeedsYou(b.ID)+a.Bots.PendingTools(b.ID) > 0 {
			return true
		}
	}
	return false
}

// botsDo runs an owner action off the UI thread, then reloads bot's page (every bot's when bot is
// empty); a failure is a toast.
func (a *App) botsDo(what, bot, busyKey string, timeout time.Duration, method string, params any, after func(out map[string]any)) {
	go func() {
		var out map[string]any
		err := a.botsCall(timeout, method, params, &out)
		a.postUI(func() {
			if busyKey != "" {
				delete(a.Bots.Busy, busyKey)
			}
			if err != nil {
				a.Bots.ActionError = err.Error()
				a.PostToast(what + " failed: " + err.Error())
			} else if after != nil {
				after(out)
			}
			a.InvalidateViews()
		})
		if err == nil {
			a.refreshBots(false, bot)
		}
	}()
}

func (a *App) botsCallbacks(pal theme.Palette) bots.Callbacks {
	upd := func(b bots.Bot, updates map[string]any) {
		a.Bots.ActionError = ""
		a.botsDo("Saving "+b.Name, b.ID, "", botsCallTimeout, "bots.update", map[string]any{"botId": b.ID, "updates": updates}, nil)
	}
	listHome := func(dir string) func(bots.Bot, func([]string, error)) {
		return func(b bots.Bot, finish func([]string, error)) {
			cl := a.Client()
			if cl == nil || b.WorkspaceID == "" {
				finish(nil, errBotsNotHere)
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
				defer cancel()
				entries, err := cl.FilesReadDir(ctx, b.WorkspaceID, dir)
				var rpcErr *orcarpc.RPCError
				if errors.As(err, &rpcErr) && rpcErr.Message == "file_not_found" {
					err = nil
				}
				var names []string
				for _, entry := range entries {
					if entry.IsSymlink || entry.Name == "" || entry.Name == "." || entry.Name == ".." || strings.ContainsAny(entry.Name, "/\\") {
						continue
					}
					if dir == "skills" && entry.Directory() || dir == "memory" && !entry.Directory() && strings.HasSuffix(entry.Name, ".md") {
						names = append(names, entry.Name)
					}
				}
				slices.Sort(names)
				a.postUI(func() {
					if cl == a.Client() {
						finish(names, err)
					} else {
						finish(nil, errors.New("Connection changed. Refresh the list."))
					}
					a.InvalidateViews()
				})
			}()
		}
	}
	return bots.Callbacks{
		RenderCloudWebhook: a.renderCloudWebhook,
		SearchChats:        a.searchBotChats,
		LoadItemEvents:     a.loadItemEvents,
		Mentions:           a.itemMentions(pal),
		LocalActions:       a.localBotActions(),
		Palette:            pal,
		RailVisible:        a.railVisible,
		OnRefresh:          func() { go a.refreshBots(true, "") },
		OnBack:             func() { a.SetActiveSection(apprail.SectionWorkspaces) },
		LiveChat: func(ch bots.Chat) bots.Chat {
			a.rev.Track()
			if sess := a.chatSession(ch.ID); sess != nil {
				if ask, at, working, ok := sess.SidebarActivity(); ok {
					ch.Status = "idle"
					if working {
						ch.Status = "running"
					}
					if ask != "" {
						ch.LastAsk = ask
					}
					ch.UpdatedAt = max(ch.UpdatedAt, at)
				}
			}
			return ch
		},
		OnSelect:    a.selectBot,
		OnTab:       func(tab int) { a.botsMeta.editorSeq++; a.Bots.ClearKeys(); a.Bots.Tab = tab; a.InvalidateViews() },
		RenderFiles: func(b bots.Bot) { a.renderBotFiles(b, pal) },
		RenderRoom:  func(g bots.Group) { a.renderBotRoom(g, pal) },
		RenderChat: func(b bots.Bot) {
			a.renderBotChat(b, pal)
		},
		RenderEditor: func(b bots.Bot, file string) {
			a.renderBotEditor(b, file, pal)
		},
		OnAnswer: func(b bots.Bot, it bots.Item, ask int, option, key string) {
			a.botsDo("Answering", b.ID, key, botsCallTimeout, "bots.items.owner.comment", map[string]any{
				"botId": b.ID, "item": it.Number, "text": option,
				"answer": map[string]any{"ask": ask, "option": option}, "questionEvent": it.QuestionEvent,
			}, nil)
		},
		OnApproveTool: func(b bots.Bot, t bots.Tool) {
			a.botsDo("Approving "+t.Name, b.ID, "approve-"+b.ID+"-"+t.Name, botsConfirmTimeout, "bots.tools.update", map[string]any{"botId": b.ID, "name": t.Name, "version": t.Version, "approve": true}, nil)
		},
		OnRemoveTool: func(b bots.Bot, t bots.Tool) {
			a.botsDo("Removing "+t.Name, b.ID, "", botsCallTimeout, "bots.tools.remove", map[string]any{"botId": b.ID, "name": t.Name}, nil)
		},
		OnRevealKey: func(b bots.Bot, h bots.Hook) {
			a.botsDo("Showing the key", b.ID, "reveal-"+h.HookID, botsConfirmTimeout, "webhooks.reveal", map[string]any{"hookId": h.HookID}, func(out map[string]any) {
				if k, _ := out["key"].(string); k != "" {
					a.showBotKey(h.HookID, k, false)
				}
			})
		},
		OnNewKey: func(b bots.Bot, h bots.Hook) {
			a.botsDo("Making a new key", b.ID, "newkey-"+h.HookID, botsConfirmTimeout, "webhooks.secret", map[string]any{"hookId": h.HookID, "generate": true}, func(out map[string]any) {
				if k, _ := out["secret"].(string); k != "" {
					a.showBotKey(h.HookID, k, true)
				}
			})
		},
		OnSetListener: func(bind string) {
			// allowOtherAddress only says the owner may ask for a non-loopback bind: orcad still
			// confirms such a bind itself (its own dialog) before it moves the listener.
			a.botsDo("Moving the listener", "", "listener", botsConfirmTimeout, "webhooks.listener", map[string]any{"bind": strings.TrimSpace(bind), "allowOtherAddress": true, "plainKeys": false}, func(map[string]any) {
				a.Bots.ListenerDraft = ""
			})
		},
		OnSetPrecheck: func(b bots.Bot, au bots.Automation, command string) {
			var pre any
			if strings.TrimSpace(command) != "" {
				pre = map[string]any{"command": strings.TrimSpace(command), "timeoutSeconds": 30}
			}
			a.botsDo("Setting the precheck", b.ID, "precheck-set-"+au.ID, botsConfirmTimeout, "automation.update", map[string]any{"id": au.ID, "updates": map[string]any{"precheck": pre}}, func(map[string]any) {
				delete(a.Bots.PrecheckDrafts, au.ID)
			})
		},
		OnLookAround: func(b bots.Bot, on bool) {
			a.botsDo("Look around", b.ID, "", botsCallTimeout, "bots.lookAround.set", map[string]any{"botId": b.ID, "on": on, "off": !on}, nil)
		},
		OnRename:      func(b bots.Bot, name string) { upd(b, map[string]any{"name": name}) },
		OnSetAgent:    func(b bots.Bot, agent string) { upd(b, map[string]any{"agent": agent}) },
		OnSetPermMode: a.setBotPermission,
		OnPause:       func(b bots.Bot, paused bool) { upd(b, map[string]any{"paused": paused}) },
		OnItemsStale: func(b bots.Bot, days string) {
			var v any = days
			if n, err := strconv.Atoi(days); err == nil {
				v = n
			}
			upd(b, map[string]any{"itemsStale": v})
		},
		OnNotification: func(b bots.Bot, key string, on bool) {
			n := map[string]any{}
			for k, v := range b.Notifications {
				n[k] = v
			}
			n[key] = on
			upd(b, map[string]any{"notifications": n})
		},
		OnTidyUp: func(b bots.Bot, on bool, every, at string) {
			upd(b, map[string]any{"tidyUp": map[string]any{"on": on, "every": every, "at": at}})
		},
		OnLookOptions: func(b bots.Bot, updates map[string]any) { upd(b, map[string]any{"lookAround": updates}) },
		OnUpkeepNow: func(b bots.Bot) {
			a.Bots.Busy["upkeep"] = true
			a.botsDo("Memory upkeep", b.ID, "upkeep", botsCallTimeout, "bots.tidyUp.now", map[string]any{"botId": b.ID}, func(out map[string]any) {
				if refused, _ := out["refused"].(string); refused != "" {
					a.PostToast("Memory upkeep: " + refused)
				}
			})
		},
		SettingsAgents: func() map[string]bool { return a.chatInventory(a.trackedClient()).runnable },
		FolderPath:     func(b bots.Bot) string { return a.snapshot().WorktreeByID[b.WorkspaceID].Path },
		LoadConnectors: func(b bots.Bot, refresh bool, finish func(bots.ConnectorStatus, error)) {
			cl := a.Client()
			if cl == nil {
				finish(bots.ConnectorStatus{}, errBotsNotHere)
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
				defer cancel()
				var status bots.ConnectorStatus
				err := a.callBotRPC(ctx, cl, "bots.connectors", map[string]any{"botId": b.ID, "refresh": refresh}, &status)
				a.postUI(func() {
					if cl == a.Client() {
						finish(status, err)
						a.InvalidateViews()
					}
				})
			}()
		},
		OnAddConnector: func(b bots.Bot, name, prompt, trigger string, done func()) {
			key := "connector-" + b.ID
			if a.Bots.Busy[key] {
				return
			}
			a.Bots.Busy[key] = true
			a.Bots.ActionError = ""
			a.botsDo("Adding connector", "", key, botsCallTimeout, "automation.create", map[string]any{
				"name": name, "prompt": prompt, "on": []string{trigger},
				"bot": map[string]string{"botId": b.ID, "runsIn": "chat", "resultsTo": "chat"},
			}, func(_ map[string]any) { done() })
		},
		LoadSkills: listHome("skills"), LoadTopics: listHome("memory"),
		LoadSkillScan: func(b bots.Bot, finish func(bots.SkillScan, error)) {
			cl := a.Client()
			local, err := a.botsLocal()
			if err != nil {
				finish(bots.SkillScan{}, err)
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
				defer cancel()
				var scan bots.SkillScan
				err := local.Call(ctx, "bots.skillProjects.scan", map[string]any{"botId": b.ID}, &scan)
				a.postUI(func() {
					if cl == a.Client() {
						finish(scan, err)
						a.InvalidateViews()
					}
				})
			}()
		},
		OnReviewSkillProject: func(b bots.Bot, repoID string, finish func(*bots.SkillProjectReview, error)) {
			go func() {
				var out struct{ Review *bots.SkillProjectReview }
				err := a.botsCall(botsCallTimeout, "bots.skillProjects.scan", map[string]any{"botId": b.ID, "reviewRepoId": repoID}, &out)
				a.postUI(func() { finish(out.Review, err); a.InvalidateViews() })
			}()
		},
		OnChangeSkillProject: func(b bots.Bot, repoID, digest string, finish func(error)) {
			updates := map[string]any{"skillProjectUnlink": repoID}
			if digest != "" {
				updates = map[string]any{"skillProjectReview": map[string]any{"repoId": repoID, "digest": digest}}
			}
			go func() {
				var out map[string]any
				err := a.botsCall(botsCallTimeout, "bots.update", map[string]any{"botId": b.ID, "updates": updates}, &out)
				a.postUI(func() { finish(err); a.InvalidateViews() })
				if err == nil {
					a.refreshBots(false, b.ID)
				}
			}()
		},
		OnDiscord: func(b bots.Bot, method string, params map[string]any, finish func(map[string]any, error)) {
			p := map[string]any{"botId": b.ID}
			for k, v := range params {
				p[k] = v
			}
			go func() {
				var out map[string]any
				err := a.botsCall(botsCallTimeout, "bots.discord."+method, p, &out)
				a.postUI(func() { finish(out, err); a.InvalidateViews() })
				if err == nil && method != "guilds" && method != "people" && method != "install" {
					a.refreshBots(false, b.ID)
				}
			}()
		},
		OnMembers: func(b bots.Bot, members []bots.Member) {
			list := make([]map[string]string, len(members))
			for i, m := range members {
				list[i] = map[string]string{"id": m.ID, "name": m.Name, "source": m.Source}
			}
			upd(b, map[string]any{"members": list})
		},
		OpenURL:         a.openSystemURL,
		OnSidebarLayout: a.saveSidebarLayout,
		OnBindProject: func(b bots.Bot, projectID string) {
			var v any
			if projectID != "" {
				v = projectID
			}
			upd(b, map[string]any{"projectId": v})
		},
		RevealFolder: mygo.Shell.ShowItemInFolder,
		FileDirty: func(b bots.Bot, file string) bool {
			a.rev.Track()
			if d := a.botsMeta.editorDoc; d != nil && d.WorktreeID == b.WorkspaceID && d.FilePath == file {
				return d.WatchDirty()
			}
			return a.botsMeta.drafts[botFileKey{b.WorkspaceID, file}].doc.Dirty()
		},
		OnHostMcp: func(b bots.Bot, on bool) {
			a.botsDo("Saving "+b.Name, b.ID, "", botsCallTimeout, "bots.tools.setHostMcpServers", map[string]any{"botId": b.ID, "on": on}, nil)
		},
		OnOpenFile: func(b bots.Bot, file string) { a.openBotFile(b, file) },
		OnCloseFile: func() {
			a.botsMeta.editorSeq++
			a.Bots.Editing = ""
			a.botsMeta.stashEditor()
			a.InvalidateViews()
		},
	}
}

// selectBot shows the bot's own chat in the centre, leaving a group.
func (a *App) selectBot(id string) {
	a.botsMeta.stashEditor()
	a.botsMeta.editorSeq++
	a.Bots.ClearKeys()
	a.Bots.OpenFailure = ""
	a.Bots.GroupID, a.Bots.ChatID, a.Bots.Confirm, a.Bots.ActionError = "", "", "", ""
	a.Bots.SelectedID, a.Bots.Editing, a.Bots.Tab = id, "", bots.TabChat
	a.InvalidateViews()
}

// Bot homes still back file and chat operations, but have their own sidebar rows.
func (a *App) botHomeIDs() map[string]bool {
	if a.Bots == nil || !a.botsMeta.enabled.Load() {
		return nil
	}
	homes := make(map[string]bool, len(a.Bots.Bots)+len(a.Bots.Groups))
	for _, b := range a.Bots.Bots {
		if b.WorkspaceID != "" {
			homes[b.WorkspaceID] = true
		}
	}
	for _, g := range a.Bots.Groups {
		if g.FolderWorkspaceID != "" {
			homes["folder:"+strings.TrimPrefix(g.FolderWorkspaceID, "folder:")] = true
		}
	}
	return homes
}

// renderBotChat is the bot's Home Chat in the shell's chat pane, opened on first view.
func (a *App) renderBotChat(b bots.Bot, pal theme.Palette) {
	type shown struct {
		session *chatpane.SessionState
		opening bool
		failure string
	}
	ui.DynamicOn(func() shown {
		a.rev.Track()
		a.Bots.Rev.Track()
		id := b.ChatSessionID
		if now := a.botByID(b.ID); id == "" && now != nil {
			id = now.ChatSessionID
		}
		switch {
		case id != "":
			return shown{session: a.chatSession(id), opening: true}
		case a.Bots.OpenFailure == b.ID:
			return shown{failure: a.Bots.ActionError}
		}
		return shown{opening: true}
	}, func(at shown) {
		switch {
		case at.session != nil:
			a.renderBotSession(b, at.session, pal)
		case at.opening:
			uikit.EmptyState(icons.LoaderCircle, "Opening chat…", "", "", pal, nil)
		default:
			uikit.EmptyState(icons.Bot, "Couldn’t open chat", at.failure, "Try again", pal, func() {
				a.Bots.OpenFailure = ""
				a.touchBots()
			})
		}
	})
	a.followBots(func() { a.openBotChat(b) })
}

// openBotChat has the bot's chat ready to show: hydrated, or opened when the bot has none yet.
func (a *App) openBotChat(b bots.Bot) {
	if b.ChatSessionID == "" {
		if now := a.botByID(b.ID); now != nil {
			b = *now
		}
	}
	if b.ChatSessionID != "" {
		if a.chatSession(b.ChatSessionID) == nil {
			defer a.touch()
		}
		a.ensureChatSession(splittree.Tab{SessionID: b.ChatSessionID, WorktreeID: b.WorkspaceID, Agent: b.Agent}, 0)
		a.markChatSeen(b)
		return
	}
	if a.Bots.OpenFailure == b.ID || !a.botsMeta.opening.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer func() { a.postUI(func() { a.botsMeta.opening.Store(false); a.InvalidateViews() }) }()
		var out map[string]any
		if err := a.botsCall(botsCallTimeout, "bots.chat.open", map[string]any{"botId": b.ID}, &out); err != nil {
			a.postUI(func() { a.Bots.OpenFailure = b.ID; a.Bots.ActionError = err.Error(); a.InvalidateViews() })
			return
		}
		a.refreshBots(false, b.ID)
	}()
}

// touchBots has the views read the bots again, after a change made on the UI thread.
func (a *App) touchBots() {
	a.Bots.Rev.Touch()
	a.touch()
}

// followBots is follow for changes of the bots too.
func (a *App) followBots(fn func()) {
	type none = struct{}
	ui.WatchFunc(func() none {
		a.rev.Track()
		a.Bots.Rev.Track()
		return none{}
	}, func(_, _ none) { fn() }, nil)
}

func (a *App) renderBotSession(b bots.Bot, sess *chatpane.SessionState, pal theme.Palette) {
	bot := func() bots.Bot {
		a.Bots.Rev.Track()
		if now := a.botByID(b.ID); now != nil {
			return *now
		}
		return b
	}
	cb := a.chatCallbacks(b.WorkspaceID, pal)
	cb.BotName = func() string { return bot().Name }
	cb.BotPurpose = func() string { return bot().Specialty }
	cb.BotPicture = func() *ui.Bitmap { return bots.Picture(bot().Avatar) }
	inventory := cb.Agents
	cb.Agents = func() []orcarpc.RegisteredAgent { return bots.ChatAgents(inventory()) }
	// The bot's own machine and home folder, never a branch or another machine's name.
	home := cb.Context
	cb.Context = func() chatpane.Context {
		a.rev.Track()
		return chatpane.Context{Machine: a.localMachineName(), Folder: bot().Name, FolderPath: home().FolderPath}
	}
	cb.OnPickFiles = a.pickChatFiles
	cb.RenderFork = a.renderBotFork(b)
	cb.RenderBarStart = func(p theme.Palette, enabled func() bool) {
		bots.RenderPermissionPicker(a.Bots, b, enabled, sess.TurnPermissionMode, p, func(mode string) { a.setBotPermission(bot(), mode) })
	}
	cb.OnRetryKickoff = func(string) {
		a.botsDo("Trying again", b.ID, "retry-kickoff", botsCallTimeout, "bots.kickoff.retry", map[string]any{"botId": b.ID}, nil)
	}
	chatpane.Render(sess, cb)
	a.followBots(func() {
		if a.Bots.ChatID != "" {
			return
		}
		if a.botsMeta.focusNewBot == b.ID {
			a.botsMeta.focusNewBot = ""
			sess.FocusComposer()
		}
		if a.Bots.AskFor == b.ID && a.Bots.PendingAsk != "" {
			ask := a.Bots.PendingAsk
			a.Bots.AskFor, a.Bots.PendingAsk = "", ""
			sess.AddDraft(ask)
		}
	})
}

type (
	botFileKey   struct{ workspace, file string }
	botFileDraft struct {
		doc    *editorpane.DocState
		memory string
	}
)

// Keep unsaved buffers when the chat takes focus or another file replaces the editor.
func (m *botsMeta) stashEditor() {
	if d := m.editorDoc; d.Dirty() {
		if m.drafts == nil {
			m.drafts = make(map[botFileKey]botFileDraft)
		}
		m.drafts[botFileKey{d.WorktreeID, d.FilePath}] = botFileDraft{d, m.memOrig}
	}
	m.editorDoc = nil
	m.memOrig = ""
}

func (a *App) showBotFile(doc *editorpane.DocState, memory string) {
	a.botsMeta.stashEditor()
	a.botsMeta.editorDoc = doc
	a.botsMeta.memOrig = memory
	a.Bots.Editing, a.Bots.Tab = doc.FilePath, bots.TabChat
	a.InvalidateViews()
}

// openBotFile loads a file from the selected bot's folder workspace.
func (a *App) openBotFile(b bots.Bot, file string) {
	a.openBotFileAt(b, file, -1, 0)
}

func (a *App) openBotFileAt(b bots.Bot, file string, line, col int) {
	position := func(doc *editorpane.DocState) {
		if line >= 0 {
			doc.GoTo(line, col)
		}
	}
	cl := a.Client()
	if cl == nil || b.WorkspaceID == "" {
		a.PostToast("This bot's home is not reachable from here")
		return
	}
	if a.Bots.GroupID != "" {
		a.selectBot(b.ID) // a group has no editor: its member's files open beside its own chat
	}
	a.botsMeta.editorSeq++
	seq := a.botsMeta.editorSeq
	key := botFileKey{b.WorkspaceID, file}
	if d := a.botsMeta.editorDoc; d.Dirty() && d.WorktreeID == b.WorkspaceID && d.FilePath == file {
		a.Bots.Editing, a.Bots.Tab = file, bots.TabChat
		position(d)
		a.InvalidateViews()
		return
	}
	if draft, ok := a.botsMeta.drafts[key]; ok {
		delete(a.botsMeta.drafts, key)
		if draft.doc.Dirty() {
			position(draft.doc)
			a.showBotFile(draft.doc, draft.memory)
			return
		}
	}
	go func() {
		doc := a.loadWorkspaceDoc(cl, b.WorkspaceID, file)
		a.postUI(func() {
			if a.Client() != cl || seq != a.botsMeta.editorSeq || a.Bots.SelectedID != b.ID || a.Bots.GroupID != "" || a.Bots.Page != "" {
				return
			}
			if doc == nil {
				a.PostToast("Opening " + file + " failed")
				return
			}
			var memory string
			if file == "MEMORY.md" && doc.State.Buffer != nil {
				memory = doc.FileText()
			}
			position(doc)
			a.showBotFile(doc, memory)
		})
	}()
}

func (a *App) renderBotEditor(b bots.Bot, file string, pal theme.Palette) {
	doc := func() *editorpane.DocState { a.rev.Track(); return a.botsMeta.editorDoc }
	a.inCodeFont(pal, func() {
		ui.DynamicOn(doc, func(doc *editorpane.DocState) {
			editorpane.Render(doc, editorpane.Callbacks{
				Palette: pal,
				OnSave: func(d *editorpane.DocState, force bool) {
					if file == "MEMORY.md" {
						a.saveBotMemory(b, d)
						return
					}
					go a.saveEditorDoc(d, force)
				},
			})
		})
	})
}

// saveBotMemory saves MEMORY.md through the bot's memory record: each removed line is forgotten,
// each new line added, so the history holds the owner's change and the bot's turn ends never
// put back a line the owner took out.
func (a *App) saveBotMemory(b bots.Bot, d *editorpane.DocState) {
	saved := d.FileText()
	removed, added := memoryLineChanges(a.botsMeta.memOrig, saved)
	if len(removed) == 0 && len(added) == 0 {
		return
	}
	go func() {
		for _, line := range removed {
			if err := a.botsCall(botsCallTimeout, "bots.memory.forget", map[string]any{"botId": b.ID, "fact": line}, nil); err != nil {
				a.PostToast("Removing a memory line failed: " + err.Error())
				return
			}
		}
		for _, line := range added {
			if err := a.botsCall(botsCallTimeout, "bots.memory.edit", map[string]any{"botId": b.ID, "text": line}, nil); err != nil {
				a.PostToast("Adding a memory line failed: " + err.Error())
				return
			}
		}
		a.postUI(func() {
			key := botFileKey{d.WorktreeID, d.FilePath}
			if d.FileText() != saved {
				if a.botsMeta.editorDoc == d {
					a.botsMeta.memOrig = saved
				} else if a.botsMeta.drafts[key].doc == d {
					a.botsMeta.drafts[key] = botFileDraft{d, saved}
				}
				return
			}
			d.MarkSaved(d.ExpectedHash, d.ExpectedMtm)
			if a.botsMeta.drafts[key].doc == d {
				delete(a.botsMeta.drafts, key)
			}
			if a.botsMeta.editorDoc == d && a.Bots.Editing == "MEMORY.md" && a.Bots.SelectedID == b.ID {
				a.openBotFile(b, "MEMORY.md")
			}
		})
		a.refreshBots(false, b.ID)
	}()
}

// memoryLineChanges: the memory lines ("- ..." bullets) taken out of old and put in new.
func memoryLineChanges(old, next string) (removed, added []string) {
	lines := func(s string) map[string]int {
		m := map[string]int{}
		for _, l := range strings.Split(s, "\n") {
			if t := strings.TrimSpace(l); strings.HasPrefix(t, "- ") {
				m[strings.TrimSpace(strings.TrimPrefix(t, "- "))]++
			}
		}
		return m
	}
	o, n := lines(old), lines(next)
	for l, c := range o {
		for i := n[l]; i < c; i++ {
			removed = append(removed, l)
		}
	}
	for l, c := range n {
		for i := o[l]; i < c; i++ {
			added = append(added, l)
		}
	}
	return removed, added
}

func (a *App) botsSectionEntered() {
	if a.Bots.GroupID != "" {
		a.openBotRoom(a.Bots.GroupID, a.Bots.ThreadID, 0)
	}
	if a.Client() != nil {
		go a.refreshBots(true, "")
	}
}

// botsSectionLeft: what was shown once is not kept when the owner goes elsewhere.
func (a *App) botsSectionLeft() {
	a.botsMeta.roomSeq++
	a.Bots.ClearKeys()
}

// The terminal inventory includes CLIs without a bot driver. Chat availability
// also accounts for custom agent commands configured on this host.
func (a *App) renderNewBot(p theme.Palette) {
	cb := a.botsCallbacks(p)
	type inventory struct {
		agents agentInventory
		chat   chatAgentInventory
	}
	found := func() inventory {
		a.rev.Track()
		cl, agents := a.installedAgentInventory("")
		return inventory{agents, a.chatInventory(cl)}
	}
	cb.ScanningAgents = func() bool {
		a.Bots.Rev.Track()
		at := found()
		return at.agents.loading || at.chat.loading || a.Bots.Busy["rescan"]
	}
	cb.ScanFailed = func() bool {
		at := found()
		return at.agents.failed || (!at.chat.checked.IsZero() && len(at.chat.agents) == 0)
	}
	cb.OtherAgents = func() []string { return bots.OtherInstalledAgents(found().agents.agents) }
	if cl := a.Client(); cl != nil {
		cb.OnRescan = a.rescanBotAgents
	}
	bots.RenderNewBot(a.Bots, cb, func() map[string]bool { return found().chat.runnable })
}

// rescanBotAgents has the host look for its agents again.
func (a *App) rescanBotAgents() {
	cl := a.Client()
	if cl == nil || a.Bots.Busy["rescan"] {
		return
	}
	a.Bots.Busy["rescan"] = true
	a.touchBots()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentRescanTimeout)
		defer cancel()
		err := cl.RefreshAgents(ctx)
		a.postUI(func() {
			delete(a.Bots.Busy, "rescan")
			a.InvalidateViews()
			if a.Client() != cl {
				return
			}
			if err != nil {
				a.PostToast("Agent scan failed: " + err.Error())
			}
			a.mu.Lock()
			delete(a.launcher.inventory, "")
			a.launcher.chat = chatAgentInventory{}
			a.mu.Unlock()
		})
	}()
}
