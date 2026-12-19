package shell

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The Bots area talks to this computer's orcad over the local socket (there orcad knows the
// desktop by the file it runs from, and so takes it as the owner's app), and to paired computers
// through the existing machine clients: every bots.* call routes through botsCallForHost to the
// machine that owns the bot. Bots created on a paired host are managed remotely when the host's
// bot access switch allows it; paired windows and phones stay read-only in groups with remote
// members.

var errBotsNotHere = errors.New("Bots on another computer are managed on that computer, or from your paired phone.")

const (
	botsCallTimeout    = 20 * time.Second
	botsConfirmTimeout = 3 * time.Minute // orcad may be waiting on its own confirmation dialog
	botsMetaEvery      = time.Minute
	botsMetaOffScreen  = 5 * time.Minute
)

type botsMeta struct {
	enabled   atomic.Bool
	lastPoll  atomic.Int64
	polling   atomic.Bool
	opening   atomic.Bool
	seq       atomic.Uint64 // numbers each reload in the order started
	memOrig   string        // MEMORY.md as loaded, to tell what the owner changed
	editorDoc *editorpane.DocState
	roster    atomic.Value // botMentionRoster: bots.roster targets for @bot mentions
}

// botMentionRoster is the bots.roster answer kept for the composer's @bot mention picker.
type botMentionRoster struct {
	targets []chatpane.BotMentionTarget
}

// botsLocal is this computer's local owner-socket client (used for hostId "local").
func (a *App) botsLocal() (*orcarpc.LocalClient, error) {
	cl := a.Client()
	if cl == nil || cl.Local == nil {
		return nil, errBotsNotHere
	}
	return cl.Local, nil
}

// botsCall routes one bots RPC: to the bot's paired host when botId/hostId names one seen in the
// last bots list, else to this computer's local owner socket (the existing behavior).
func (a *App) botsCall(timeout time.Duration, method string, params any, out any) error {
	return a.botsCallForHost(a.botHostForParams("", params), timeout, method, params, out)
}

// pollBotsMeta keeps the rail's Bots entry current (shown when bots are on; a dot when one needs
// the owner), off the UI thread. On the Bots screen it reloads everything once a minute; off it,
// only the bot list, and rarely: the dot then shows what was last loaded. A client with no local
// connection has nothing to poll.
func (a *App) pollBotsMeta(onScreen bool) {
	m := &a.botsMeta
	if a.Client() == nil {
		return // not connected yet: ask once it is
	}
	if _, err := a.botsLocal(); err != nil {
		return // bots are managed on the computer orcad runs on
	}
	every := botsMetaOffScreen
	if onScreen {
		every = botsMetaEvery
	}
	if time.Since(time.UnixMilli(m.lastPoll.Load())) < every || !m.polling.CompareAndSwap(false, true) {
		return
	}
	m.lastPoll.Store(time.Now().UnixMilli())
	go func() {
		defer m.polling.Store(false)
		if onScreen {
			a.refreshBots(false, "")
		} else {
			a.refreshBotsList()
		}
	}()
}

// refreshBots reloads the bots and the bots' page data: every bot's, or only bot only's.
func (a *App) refreshBots(showLoading bool, only string) { a.reloadBots(showLoading, only, true) }

// refreshBotsList reloads the bot list alone.
func (a *App) refreshBotsList() { a.reloadBots(false, "", false) }

func (a *App) reloadBots(showLoading bool, only string, pages bool) {
	seq := a.botsMeta.seq.Add(1) // taken in the order started: an older answer never overwrites a newer one
	if showLoading {
		a.postUI(func() { a.Bots.Loading = true; a.InvalidateViews() })
	}
	var list struct {
		Bots           []map[string]any `json:"bots"`
		BotsEnabled    bool             `json:"botsEnabled"`
		IsDesktop      *bool            `json:"isDesktop"`
		GlobalSettings any              `json:"globalSettings"`
	}
	err := a.botsCallForHost("local", botsCallTimeout, "bots.list", map[string]any{}, &list)
	if err != nil {
		if !errors.Is(err, errBotsNotHere) {
			log.Printf("gorca: bots: %v", err)
		}
		a.postUI(func() {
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
	a.botsMeta.enabled.Store(list.BotsEnabled)
	if list.BotsEnabled {
		a.loadBotMentionRoster()
	} else {
		a.botsMeta.roster.Store(botMentionRoster{})
	}
	r := bots.Refresh{Seq: seq, IsDesktop: list.IsDesktop == nil || *list.IsDesktop, GlobalSettings: bots.ParseGlobalSettings(list.GlobalSettings)}
	if list.BotsEnabled {
		r.AgentChoices = a.loadAgentChoices()
		r.Templates = a.loadTemplates()
		r.AccessRequests = a.loadAccessRequests()
		r.Shares = a.loadShares()
	}
	// Bots across this computer and every paired host, stamped with the host that listed them.
	listBots, hosts, hostStatus := a.loadBotHostViews(list.Bots)
	r.Bots, r.Hosts, r.HostStatus = listBots, hosts, hostStatus
	a.setBotHostsMap(r.Bots)
	if pages && len(r.Bots) > 0 {
		r.Details = map[string]*bots.Detail{}
		for _, b := range r.Bots {
			if only == "" || only == b.ID {
				r.Details[b.ID] = a.loadBotPage(b)
			}
		}
		// What is the same for every bot is read once, not once per bot.
		r.Automations, r.Listener = a.loadBotsShared()
		r.Unseen = a.loadUpNextUnseen()
		r.Layout = a.loadBotsSidebarLayout()
	}
	avatars := a.loadBotAvatars(r.Bots)
	a.postUI(func() {
		a.Bots.Loading, a.Bots.Err, a.Bots.Unavailable = false, "", ""
		if !list.BotsEnabled {
			a.Bots.Unavailable = "Bots are off. Turn them on with the gorcaBotsEnabled setting."
		}
		a.Bots.Apply(r)
		for id, png := range avatars {
			a.Bots.SetBotAvatar(id, png)
		}
		a.InvalidateViews()
	})
}

// botsSidebarUIKey is the profile ui setting that keeps the Bots sidebar order and folded rows.
const botsSidebarUIKey = "gorcaBotsSidebar"

// loadBotsSidebarLayout reads the saved sidebar order and folds; nil when none were saved.
func (a *App) loadBotsSidebarLayout() *bots.SidebarLayout {
	var out struct {
		UI map[string]any `json:"ui"`
	}
	if a.botsCall(botsCallTimeout, "ui.get", map[string]any{}, &out) != nil {
		return nil
	}
	return bots.ParseSidebarLayout(out.UI[botsSidebarUIKey])
}

// loadAgentChoices reads bots.agentChoices once per refresh: the agents, default agent and each
// agent's offered permission modes.
func (a *App) loadAgentChoices() *bots.AgentChoices {
	var out map[string]any
	if a.botsCall(botsCallTimeout, "bots.agentChoices", map[string]any{}, &out) != nil {
		return nil
	}
	return bots.AgentChoicesFrom(out)
}

// loadTemplates reads the built-in template catalog once per refresh.
func (a *App) loadTemplates() []bots.BotTemplateGroup {
	var out map[string]any
	if a.botsCall(botsCallTimeout, "bots.templates.list", map[string]any{}, &out) != nil {
		return nil
	}
	return bots.TemplateGroupsFrom(out)
}

// loadBotAvatars reads the uploaded picture of each bot that has one, off the UI thread.
func (a *App) loadBotAvatars(list []bots.Bot) map[string][]byte {
	var out map[string][]byte
	for _, b := range list {
		if !strings.HasPrefix(b.Avatar, "upload:") {
			continue
		}
		var res struct {
			PNG string `json:"png"`
		}
		if a.botsCall(botsCallTimeout, "bots.avatar.read", map[string]any{"botId": b.ID}, &res) != nil || res.PNG == "" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(res.PNG)
		if err != nil {
			continue
		}
		if out == nil {
			out = map[string][]byte{}
		}
		out[b.ID] = raw
	}
	return out
}

// loadBotPage reads what one bot's page holds that is its own.
func (a *App) loadBotPage(b bots.Bot) *bots.Detail {
	d := &bots.Detail{Loaded: map[string]bool{}}
	var items struct {
		Items []bots.Item `json:"items"`
	}
	if a.botsCall(botsCallTimeout, "bots.items.owner.list", map[string]any{"botId": b.ID}, &items) == nil {
		d.Items = items.Items
		d.MarkTabLoaded(bots.TabItems)
	}
	var tools struct {
		Own         []bots.Tool    `json:"own"`
		HostMcpNote string         `json:"hostMcpNote"`
		Problems    map[string]any `json:"problems"`
		Inherited   []struct {
			Name string `json:"name"`
		} `json:"inherited"`
	}
	if a.botsCall(botsCallTimeout, "bots.tools.list", map[string]any{"botId": b.ID}, &tools) == nil {
		d.Tools, d.HostMcpNote = tools.Own, tools.HostMcpNote
		d.ToolProblems = bots.ParseToolProblems(tools.Problems)
		for _, in := range tools.Inherited {
			if in.Name != "" {
				d.InheritedTools = append(d.InheritedTools, in.Name)
			}
		}
	}
	var hooks struct {
		Hooks []bots.Hook `json:"hooks"`
	}
	if a.botsCall(botsCallTimeout, "webhooks.list", map[string]any{"botId": b.ID}, &hooks) == nil {
		d.Hooks = hooks.Hooks
		d.MarkTabLoaded(bots.TabApprovals)
	}
	a.loadConnectorsTab(b, d)
	var offersOut map[string]any
	if a.botsCall(botsCallTimeout, "bots.offer.list", map[string]any{"botId": b.ID}, &offersOut) == nil {
		d.Offers = bots.OffersFrom(offersOut)
	}
	a.loadChatsTab(b, d)
	a.loadBotsPageExtras(b, d)
	return d
}

// loadAccessRequests reads every bot's waiting Request access asks once per refresh.
func (a *App) loadAccessRequests() []bots.AccessRequest {
	var out map[string]any
	if a.botsCall(botsCallTimeout, "bots.access.list", map[string]any{}, &out) != nil {
		return []bots.AccessRequest{}
	}
	return bots.AccessRequestsFrom(out)
}

// loadShares reads the owner's live local share links once per refresh.
func (a *App) loadShares() []bots.OwnedShare {
	var out map[string]any
	if a.botsCall(botsCallTimeout, "bots.share.status", map[string]any{}, &out) != nil {
		return nil
	}
	return bots.SharesFrom(out)
}

// Per-tab loaders filled by later phases (Chats: phase 5, Automations: phase 7, Connectors:
// phase 3). They are idempotent through Detail.Loaded so a refresh only loads what is missing.
func (a *App) loadChatsTab(b bots.Bot, d *bots.Detail) {
	if d.TabLoaded(bots.TabChats) {
		return
	}
	var tree map[string]any
	if a.botsCall(botsCallTimeout, "bots.chatTree", map[string]any{"botId": b.ID}, &tree) != nil {
		return
	}
	d.ChatTree = bots.ParseChatTree(tree)
	var rows map[string]any
	if a.botsCall(botsCallTimeout, "bots.chats.own", map[string]any{"botIds": []string{b.ID}}, &rows) == nil {
		d.ChatRows = bots.ParseChatRows(rows)
	}
	var unseen map[string]any
	if a.botsCall(botsCallTimeout, "bots.chats.unseen", map[string]any{}, &unseen) == nil {
		d.Unseen = bots.ParseUnseen(unseen)
	}
	d.MarkTabLoaded(bots.TabChats)
}

func (a *App) loadAutomationsTab(b bots.Bot, d *bots.Detail) {}

func (a *App) loadConnectorsTab(b bots.Bot, d *bots.Detail) {
	if d.TabLoaded(bots.TabConnectors) {
		return
	}
	var raw map[string]any
	if a.botsCall(botsCallTimeout, "bots.connectors", map[string]any{"botId": b.ID}, &raw) != nil {
		return
	}
	d.Connectors = bots.ParseConnectorEntries(raw, b)
	d.MarkTabLoaded(bots.TabConnectors)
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
		out[id] = append(out[id], bots.ParseAutomationRecord(au))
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
// botsCallAsync runs one owner RPC off the UI thread, toasts failures, and reloads the bot's page.
func (a *App) botsCallAsync(what, bot, busyKey string, timeout time.Duration, method string, params any) {
	a.botsDo(what, bot, busyKey, timeout, method, params, nil)
}

func (a *App) botsDo(what, bot, busyKey string, timeout time.Duration, method string, params any, after func(out map[string]any)) {
	host := a.botHostForParams(bot, params)
	go func() {
		var out map[string]any
		err := a.botsCallForHost(host, timeout, method, params, &out)
		a.postUI(func() {
			if busyKey != "" {
				delete(a.Bots.Busy, busyKey)
			}
			if err != nil {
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

func (a *App) botsCallbacks(pal theme.Palette, railVisible bool) bots.Callbacks {
	upd := func(b bots.Bot, updates map[string]any) {
		a.botsDo("Saving "+b.Name, b.ID, "", botsCallTimeout, "bots.update", map[string]any{"botId": b.ID, "updates": updates}, nil)
	}
	cb := bots.Callbacks{
		Palette:     pal,
		RailVisible: railVisible,
		OnRefresh:   func() { go a.refreshBots(true, ""); a.reloadBotGroups() },
		OnSelect: func(id string) {
			a.Bots.ClearKeys()
			a.Bots.SelectedID, a.Bots.Editing = id, ""
			if b := a.Bots.Selected(); b != nil {
				a.Bots.NameDraft, a.Bots.NameDraftFor = b.Name, b.ID
				a.Bots.PurposeDraft, a.Bots.PurposeDraftFor = b.Specialty, b.ID
			}
			a.InvalidateViews()
		},
		OnTab: func(tab int) { a.Bots.ClearKeys(); a.Bots.Tab = tab; a.InvalidateViews() },
		RenderChat: func(c *ui.Context, b bots.Bot) {
			a.renderBotChat(c, b, pal)
		},
		RenderEditor: func(c *ui.Context, b bots.Bot, file string) {
			a.renderBotEditor(c, b, file, pal)
		},
		OnAnswer: func(b bots.Bot, it bots.Item, ask int, option string) {
			key := ""
			a.botsDo("Answering", b.ID, key, botsCallTimeout, "bots.items.owner.comment", map[string]any{
				"botId": b.ID, "item": it.Number, "text": option,
				"answer": map[string]any{"ask": ask, "option": option}, "questionEvent": it.QuestionEvent,
			}, nil)
		},
		OnApproveTool: func(b bots.Bot, t bots.Tool) {
			a.botsDo("Approving "+t.Name, b.ID, "approve-"+b.ID+"-"+t.Name, botsConfirmTimeout, "bots.tools.update", map[string]any{"botId": b.ID, "name": t.Name, "approve": true}, nil)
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
		OnSetPermMode: func(b bots.Bot, mode string) { upd(b, map[string]any{"permissionMode": mode}) },
		OnPause:       func(b bots.Bot, paused bool) { upd(b, map[string]any{"paused": paused}) },
		OnItemsStale: func(b bots.Bot, days string) {
			var v any = days
			if n, err := strconv.Atoi(days); err == nil {
				v = n
			}
			upd(b, map[string]any{"itemsStale": v})
		},
		OnSidebarLayout: func(layout bots.SidebarLayout) {
			// Off the UI thread: the order and folds are kept in the profile's ui settings.
			go func() {
				var out map[string]any
				_ = a.botsCall(botsCallTimeout, "ui.set", map[string]any{botsSidebarUIKey: layout}, &out)
			}()
		},
		OnBindProject: func(b bots.Bot, projectID string) {
			var v any
			if projectID != "" {
				v = projectID
			}
			upd(b, map[string]any{"projectId": v})
		},
		OnNotification: func(b bots.Bot, key string, on bool) {
			n := map[string]any{}
			for k, v := range b.Notifications {
				n[k] = v
			}
			n[key] = on
			upd(b, map[string]any{"notifications": n})
		},
		OnTidyUp: func(b bots.Bot, on bool) { upd(b, map[string]any{"tidyUp": map[string]any{"on": on}}) },
		OnHostMcp: func(b bots.Bot, on bool) {
			a.botsDo("Saving "+b.Name, b.ID, "", botsCallTimeout, "bots.tools.setHostMcpServers", map[string]any{"botId": b.ID, "on": on}, nil)
		},
		OnOpenFile: func(b bots.Bot, file string) { a.openBotFile(b, file) },
		OnCloseFile: func() {
			a.Bots.Editing = ""
			a.botsMeta.editorDoc = nil
			a.InvalidateViews()
		},
		OnReconnectHost: func(hostID string) { go a.reconnectBotHost(hostID) },
		OnNewBot:        func() { a.openNewBot() },
		OnCreateBot: func(draft bots.NewBotDraft) {
			a.createBotFromDraft(draft)
		},
		OnPickNewBotAvatar: func() { a.pickNewBotAvatar() },
		OnListTemplates:    func() { a.reloadTemplates() },
		OnSuggestTemplate:  func(query string) { a.suggestTemplates(query) },
		OnImport:           func() { a.openImport() },
		OnImportSources:    func() { a.reloadImportSources() },
		OnConfirmImport:    func(pick bots.ImportPick, name string) { a.importBotFromPick(pick, name) },
		OnDeleteBot:        func(b bots.Bot, deleteFolder bool) { a.deleteBot(b, deleteFolder) },
		OnRestoreHome: func(b bots.Bot) {
			a.botsDo("Restoring "+b.Name+"'s home", b.ID, "", botsCallTimeout, "bots.home.restore", map[string]any{"botId": b.ID}, nil)
		},
		OnRevealHome: func(b bots.Bot) {
			if b.HomePath != "" {
				mygo.Shell.ShowItemInFolder(b.HomePath)
			}
		},
		OnOpenHome: func(b bots.Bot) {
			if b.HomePath != "" {
				if err := mygo.Shell.OpenPath(b.HomePath); err != nil {
					a.PostToast("Opening the bot's folder failed: " + err.Error())
				}
			}
		},
		OnUploadAvatar: func(b bots.Bot) { a.uploadBotAvatar(b) },
		OnSetAvatar: func(b bots.Bot, avatar, color, outfit string) {
			updates := map[string]any{"avatar": avatar, "avatarColor": nil, "avatarOutfit": nil}
			if color != "" {
				updates["avatarColor"] = color
			}
			if outfit != "" {
				updates["avatarOutfit"] = outfit
			}
			a.botsDo("Saving picture", b.ID, "", botsCallTimeout, "bots.update", map[string]any{
				"botId": b.ID, "updates": updates,
			}, nil)
		},
		OnSetPurpose: func(b bots.Bot, purpose string) {
			a.botsDo("Saving purpose", b.ID, "", botsCallTimeout, "bots.update", map[string]any{
				"botId": b.ID, "updates": map[string]any{"purpose": purpose},
			}, func(map[string]any) {
				a.Bots.PurposeDraftFor = ""
			})
		},
		OnConnectorAddOpen: func(b bots.Bot, open bool) {
			a.postUI(func() { a.Bots.AddConnectorOpen = open; a.InvalidateViews() })
		},
		OnConnectorCall: func(b bots.Bot, method string, params map[string]any) {
			switch method {
			case "connectors.setup":
				kind, _ := params["kind"].(string)
				a.postUI(func() {
					if a.Bots.ConnectorDrafts == nil {
						a.Bots.ConnectorDrafts = map[string]string{}
					}
					a.Bots.ConnectorDrafts[bots.ConnectorOpenKey(b, kind)] = "1"
					a.InvalidateViews()
				})
			default:
				a.botsCallAsync("Connector", b.ID, "", botsCallTimeout, method, params)
			}
		},
		OnConnectorStep: func(b bots.Bot, method string, params map[string]any, result any, done func(error)) {
			go func() {
				err := a.botsCallForHost(b.HostID, botsCallTimeout, method, params, result)
				a.postUI(func() {
					done(err)
					a.InvalidateViews()
				})
			}()
		},
		OnChooseGoogleClient: func(done func(string, error)) {
			go func() {
				file, err := pickGoogleOAuthClient()
				a.postUI(func() { done(file, err); a.InvalidateViews() })
			}()
		},
		OnConnectorToggle: func(b bots.Bot, kind string, on bool) {
			a.botsCallAsync("Connector", b.ID, "", botsCallTimeout, "bots.connector.setEnabled", map[string]any{"botId": b.ID, "kind": kind, "enabled": on})
		},
		OnConnectorRemove: func(b bots.Bot, kind string) {
			a.botsCallAsync("Removing connector", b.ID, "", botsCallTimeout, "bots.connector.remove", map[string]any{"botId": b.ID, "kind": kind})
		},
		OnAddMember: func(b bots.Bot, member bots.BotMember) {
			members := membersJSON(append(append([]bots.BotMember{}, b.Members...), member))
			a.botsDo("Adding "+member.ID, b.ID, "", botsCallTimeout, "bots.update", map[string]any{
				"botId": b.ID, "updates": map[string]any{"members": members},
			}, nil)
		},
		OnRemoveMember: func(b bots.Bot, member bots.BotMember) {
			kept := make([]bots.BotMember, 0, len(b.Members))
			for _, m := range b.Members {
				if m.ID == member.ID && m.Source == member.Source && m.WorkspaceID == member.WorkspaceID {
					continue
				}
				kept = append(kept, m)
			}
			a.botsDo("Removing "+member.ID, b.ID, "", botsCallTimeout, "bots.update", map[string]any{
				"botId": b.ID, "updates": map[string]any{"members": membersJSON(kept)},
			}, nil)
		},
		OnKeepOnlyMe: func(b bots.Bot) {
			a.botsDo("Keeping only you", b.ID, "", botsCallTimeout, "bots.update", map[string]any{
				"botId": b.ID, "updates": map[string]any{"members": []any{}},
			}, nil)
		},
		OnDecideAccessRequest: func(req bots.AccessRequest, decision string) {
			go func() {
				var out map[string]any
				err := a.botsCall(botsCallTimeout, "bots.access.decide", map[string]any{"requestId": req.RequestID, "decision": decision}, &out)
				a.postUI(func() {
					if err != nil {
						a.Bots.AccessErr = err.Error()
						a.PostToast("Answering the access request failed: " + err.Error())
					} else if ok, _ := out["ok"].(bool); !ok {
						code := fmt.Sprint(out["error"])
						a.Bots.AccessErr = "This request was already answered or expired (" + code + ")."
					} else {
						a.Bots.AccessErr = ""
						a.Bots.AccessConfirmID = ""
					}
					a.InvalidateViews()
				})
				if err == nil {
					a.refreshBots(false, req.BotID)
				}
			}()
		},
		OnPrepareShare: func(b bots.Bot) { a.prepareShare(b) },
		OnPublishShare: func(b bots.Bot, candidateID, setupNote string) {
			a.publishShare(b, map[string]any{"botId": b.ID, "candidateId": candidateID, "setupNote": setupNote})
		},
		OnUpdateShare: func(b bots.Bot, sh bots.OwnedShare) { a.updateShare(b, sh) },
		OnStopShare: func(b bots.Bot, shareID string) {
			a.botsPhase4Action("Stopping sharing", b.ID, "bots.share.stop", map[string]any{"shareId": shareID, "botId": b.ID},
				func(msg string) { a.Bots.ShareErr = msg }, nil)
		},
		OnAcceptOffer: func(b bots.Bot, offer bots.BotOffer) {
			a.botsPhase4Action("Creating the bot", "", "bots.create", map[string]any{
				"fromOffer": map[string]any{"botId": offer.BotID, "offerId": offer.OfferID},
			}, func(msg string) { a.Bots.OfferErr = msg }, nil)
		},
		OnDismissOffer: func(b bots.Bot, offer bots.BotOffer) {
			a.botsPhase4Action("Dismissing the offer", b.ID, "bots.offer.answer", map[string]any{"botId": offer.BotID, "text": "Dismiss"},
				func(msg string) { a.Bots.OfferErr = msg }, nil)
		},
	}
	a.wireBotsPhase6Callbacks(&cb)
	a.wireBotsPhase7Callbacks(&cb)
	return cb
}

func membersJSON(members []bots.BotMember) []any {
	out := make([]any, 0, len(members))
	for _, m := range members {
		entry := map[string]any{"id": m.ID, "name": m.Name, "source": m.Source}
		if m.WorkspaceID != "" {
			entry["workspaceId"] = m.WorkspaceID
		}
		out = append(out, entry)
	}
	return out
}

// botsPhase4Action runs a phase-4 owner action off the UI thread, surfaces a failure in the
// section that asked (falling back to a toast), and reloads the bot page on success.
func (a *App) botsPhase4Action(what, botID, method string, params map[string]any, fail func(string), ok func(map[string]any)) {
	go func() {
		var out map[string]any
		err := a.botsCall(botsCallTimeout, method, params, &out)
		a.postUI(func() {
			if err != nil {
				if fail != nil {
					fail(err.Error())
				} else {
					a.PostToast(what + " failed: " + err.Error())
				}
			} else if ok != nil {
				ok(out)
			}
			a.InvalidateViews()
		})
		if err == nil {
			a.refreshBots(false, botID)
		}
	}()
}

func (a *App) prepareShare(b bots.Bot) {
	go func() {
		var out map[string]any
		err := a.botsCall(botsCallTimeout, "bots.share.prepare", map[string]any{"botId": b.ID}, &out)
		a.postUI(func() {
			if err != nil {
				a.Bots.ShareErr = err.Error()
			} else if cand := bots.ShareCandidateFrom(out); cand != nil {
				a.Bots.ShareErr = ""
				d := a.Bots.Details[b.ID]
				if d == nil {
					d = &bots.Detail{Loaded: map[string]bool{}}
					if a.Bots.Details == nil {
						a.Bots.Details = map[string]*bots.Detail{}
					}
					a.Bots.Details[b.ID] = d
				}
				d.ShareCandidate = cand
			} else {
				a.Bots.ShareErr = "The share preview could not be read."
			}
			a.InvalidateViews()
		})
	}()
}

func (a *App) publishShare(b bots.Bot, params map[string]any) {
	go func() {
		var out map[string]any
		err := a.botsCall(botsCallTimeout, "bots.share.publish", params, &out)
		a.postUI(func() {
			if err != nil {
				a.Bots.ShareErr = err.Error()
			} else {
				a.Bots.ShareErr = ""
				if d := a.Bots.Details[b.ID]; d != nil {
					d.ShareCandidate = nil
				}
			}
			a.InvalidateViews()
		})
		if err == nil {
			a.refreshBots(false, b.ID)
		}
	}()
}

// updateShare prepares a fresh candidate and updates the bot's existing link from the version it
// showed the owner, never creating a second link.
func (a *App) updateShare(b bots.Bot, sh bots.OwnedShare) {
	go func() {
		var prep map[string]any
		if err := a.botsCall(botsCallTimeout, "bots.share.prepare", map[string]any{"botId": b.ID}, &prep); err != nil {
			a.postUI(func() { a.Bots.ShareErr = err.Error(); a.InvalidateViews() })
			return
		}
		cand := bots.ShareCandidateFrom(prep)
		if cand == nil {
			a.postUI(func() { a.Bots.ShareErr = "The share preview could not be read."; a.InvalidateViews() })
			return
		}
		params := map[string]any{"botId": b.ID, "candidateId": cand.CandidateID, "setupNote": cand.Bot.SetupNote}
		if sh.PinnedVersionID != "" {
			params["link"] = map[string]any{"shareId": sh.ID, "expectedVersionId": sh.PinnedVersionID}
		}
		a.publishShare(b, params)
	}()
}

// ---------- Phase 2: New bot, templates, avatar, import, delete ----------

// openNewBot opens the New bot dialog and loads the template gallery if it is not loaded yet.
func (a *App) openNewBot() {
	a.postUI(func() {
		a.Bots.OpenNewBot()
		a.InvalidateViews()
	})
	a.reloadTemplates()
}

func (a *App) reloadTemplates() {
	if a.Client() == nil || a.Client().Local == nil {
		return
	}
	go func() {
		groups := a.loadTemplates()
		a.postUI(func() {
			if groups != nil {
				a.Bots.SetTemplates(groups, "")
			} else if len(a.Bots.Templates) == 0 {
				a.Bots.SetTemplates(nil, "Templates could not be loaded.")
			}
			a.InvalidateViews()
		})
	}()
}

func (a *App) suggestTemplates(query string) {
	go func() {
		var out map[string]any
		err := a.botsCall(botsCallTimeout, "bots.templates.suggest", map[string]any{"query": query}, &out)
		tpls := bots.TemplatesFrom(out)
		a.postUI(func() {
			if err != nil {
				a.Bots.TemplatesErr = err.Error()
			} else {
				a.Bots.SetSuggested(tpls)
			}
			a.InvalidateViews()
		})
	}()
}

func pickGoogleOAuthClient() (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:   "Import Google OAuth client JSON",
		Filters: []mygo.FileFilter{{Name: "OAuth client JSON", Extensions: []string{"json"}, MIMETypes: []string{"application/json"}}},
	})
	if err != nil {
		return "", errors.New("Could not open the OAuth client file picker")
	}
	if len(paths) == 0 {
		return "", nil
	}
	f, err := os.Open(paths[0])
	if err != nil {
		return "", errors.New("Could not open the selected OAuth client file")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("Choose a regular OAuth client JSON file")
	}
	const maxSize = 64 * 1024
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return "", errors.New("Could not read the selected OAuth client file")
	}
	if len(raw) > maxSize {
		return "", errors.New("The OAuth client JSON file must be at most 64 KB")
	}
	return string(raw), nil
}

// pickImageFile asks for one picture and returns it as base64 and raw bytes. An empty string
// means the owner cancelled the dialog.
func pickImageFile(title string) (string, []byte, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:   title,
		Filters: []mygo.FileFilter{{Name: "Images", Extensions: []string{"png", "jpg", "jpeg", "webp"}, MIMETypes: []string{"image/png", "image/jpeg", "image/webp"}}},
	})
	if err != nil {
		return "", nil, err
	}
	if len(paths) == 0 {
		return "", nil, nil
	}
	f, err := os.Open(paths[0])
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 2*1024*1024+1))
	if err != nil {
		return "", nil, err
	}
	if len(raw) > 2*1024*1024 {
		return "", nil, errors.New("pictures are at most 2 MB")
	}
	return base64.StdEncoding.EncodeToString(raw), raw, nil
}

func (a *App) pickNewBotAvatar() {
	go func() {
		b64, raw, err := pickImageFile("Choose a bot picture")
		if err != nil {
			a.postUI(func() {
				a.Bots.NewBotErr = "Picture: " + err.Error()
				a.InvalidateViews()
			})
			return
		}
		if b64 == "" {
			return
		}
		a.postUI(func() {
			a.Bots.NewBot.AvatarBase64 = b64
			a.Bots.NewBot.Avatar = ""
			a.Bots.NewBotAvatar = nil
			if src, decErr := ui.DecodeImage(raw); decErr == nil {
				a.Bots.NewBotAvatar = src
			}
			a.Bots.NewBotErr = ""
			a.InvalidateViews()
		})
	}()
}

func (a *App) createBotFromDraft(draft bots.NewBotDraft) {
	host := strings.TrimSpace(draft.HostID)
	if host == "" {
		host = "local"
	}
	go func() {
		payload := map[string]any{
			"name":           strings.TrimSpace(draft.Name),
			"agent":          draft.Agent,
			"permissionMode": draft.PermissionMode,
		}
		if p := strings.TrimSpace(draft.Purpose); p != "" {
			payload["purpose"] = p
		}
		if draft.Avatar != "" {
			payload["avatar"] = draft.Avatar
			if draft.AvatarColor != "" {
				payload["avatarColor"] = draft.AvatarColor
			}
			if draft.AvatarOutfit != "" {
				payload["avatarOutfit"] = draft.AvatarOutfit
			}
		}
		if draft.TemplateID != "" {
			payload["templateId"] = draft.TemplateID
			ft := map[string]any{"id": draft.TemplateID}
			if draft.Skills != nil {
				ft["skills"] = draft.Skills
			}
			payload["fromTemplate"] = ft
		}
		// The bot is created on the computer the owner picked (this server owns it as "local").
		var out map[string]any
		if err := a.botsCallForHost(host, botsCallTimeout, "bots.create", payload, &out); err != nil {
			msg := err.Error()
			if strings.Contains(strings.ToLower(msg), "unknown method") || strings.Contains(strings.ToLower(msg), "method_not_found") {
				msg = "Update the paired computer to add its bots."
			}
			a.postUI(func() {
				a.Bots.NewBotBusy = false
				a.Bots.NewBotErr = msg
				a.InvalidateViews()
			})
			return
		}
		bot, _ := out["bot"].(map[string]any)
		id, _ := bot["id"].(string)
		if id != "" && host != "local" {
			a.mu.Lock()
			if a.botHostByID == nil {
				a.botHostByID = map[string]string{}
			}
			a.botHostByID[id] = host
			a.mu.Unlock()
		}
		if draft.Avatar == "" && draft.AvatarBase64 != "" && id != "" {
			var up map[string]any
			if err := a.botsCallForHost(host, botsCallTimeout, "bots.avatar.upload", map[string]any{"botId": id, "png": draft.AvatarBase64}, &up); err != nil {
				a.PostToast("Bot created, but its picture could not be uploaded: " + err.Error())
			}
		}
		a.postUI(func() {
			a.Bots.NewBotOpen = false
			a.Bots.ResetNewBot()
			if id != "" {
				a.Bots.SelectedID = id
			}
			a.InvalidateViews()
		})
		a.refreshBots(false, "")
	}()
}

func (a *App) openImport() {
	a.postUI(func() {
		a.Bots.OpenImport()
		a.Bots.ImportBusy = true
		a.InvalidateViews()
	})
	a.reloadImportSources()
}

func (a *App) reloadImportSources() {
	go func() {
		var out struct {
			Sources []bots.ImportSource `json:"sources"`
		}
		err := a.botsCall(botsCallTimeout, "bots.import.sources", map[string]any{}, &out)
		a.postUI(func() {
			if err != nil {
				a.Bots.SetImportSources(nil, err.Error())
			} else {
				a.Bots.SetImportSources(out.Sources, "")
			}
			a.InvalidateViews()
		})
	}()
}

func stringsFromAny(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (a *App) importBotFromPick(pick bots.ImportPick, name string) {
	go func() {
		from := map[string]any{"app": pick.App, "path": pick.Path}
		if pick.App != "orca" && pick.Agent != "" {
			from["agent"] = pick.Agent
		}
		var out map[string]any
		err := a.botsCall(botsCallTimeout, "bots.create", map[string]any{"name": name, "importedFrom": from}, &out)
		if err != nil {
			a.postUI(func() {
				a.Bots.ImportBusy = false
				a.Bots.ImportErr = err.Error()
				a.InvalidateViews()
			})
			return
		}
		bot, _ := out["bot"].(map[string]any)
		res := bots.ImportResult{BotID: fmt.Sprint(bot["id"]), BotName: fmt.Sprint(bot["name"])}
		if imp, ok := out["imported"].(map[string]any); ok {
			res.Copied = stringsFromAny(imp["copied"])
			res.Skipped = stringsFromAny(imp["skipped"])
			res.SkillFiles = stringsFromAny(imp["skillFiles"])
		} else {
			res.Message = fmt.Sprintf("%s was created. Its first chat brings its setup over and refuses key and login files.", res.BotName)
		}
		a.postUI(func() {
			a.Bots.SetImportResult(res)
			a.InvalidateViews()
		})
		a.refreshBots(false, "")
	}()
}

func (a *App) deleteBot(b bots.Bot, deleteFolder bool) {
	go func() {
		var out map[string]any
		err := a.botsCall(botsCallTimeout, "bots.delete", map[string]any{"botId": b.ID, "deleteFolder": deleteFolder}, &out)
		a.postUI(func() {
			if err != nil {
				a.PostToast("Deleting " + b.Name + " failed: " + err.Error())
			} else if removed, _ := out["folderRemoved"].(bool); deleteFolder && !removed {
				a.PostToast("Bot deleted; its home folder could not be removed")
			}
			a.Bots.DeleteBusy = false
			a.Bots.DeleteTargetID = ""
			a.Bots.DeleteFolder = false
			a.Bots.DeleteConfirmOpen = false
			a.InvalidateViews()
		})
		if err == nil {
			a.refreshBots(false, "")
		}
	}()
}

func (a *App) uploadBotAvatar(b bots.Bot) {
	go func() {
		b64, _, err := pickImageFile("Choose a picture for " + b.Name)
		if err != nil || b64 == "" {
			if err != nil {
				a.PostToast("Choosing a picture failed: " + err.Error())
			}
			return
		}
		var out map[string]any
		if err := a.botsCall(botsCallTimeout, "bots.avatar.upload", map[string]any{"botId": b.ID, "png": b64}, &out); err != nil {
			a.PostToast("Uploading the picture failed: " + err.Error())
			return
		}
		a.refreshBots(false, b.ID)
	}()
}

// renderBotChat is the bot's Home Chat in the shell's chat pane, opened on first view.
func (a *App) renderBotChat(c *ui.Context, b bots.Bot, pal theme.Palette) {
	if b.ChatSessionID == "" {
		if a.botsMeta.opening.CompareAndSwap(false, true) {
			go func() {
				defer a.botsMeta.opening.Store(false)
				var out map[string]any
				if err := a.botsCall(botsCallTimeout, "bots.chat.open", map[string]any{"botId": b.ID}, &out); err != nil {
					a.PostToast("Opening " + b.Name + "'s chat failed: " + err.Error())
					return
				}
				a.refreshBots(false, b.ID)
			}()
		}
		ui.Column(c).Fill().Children(func() {})
		return
	}
	a.ensureChatSession(splittree.Tab{SessionID: b.ChatSessionID, WorktreeID: b.WorkspaceID, Agent: b.Agent}, 0)
	sess := a.chatSession(b.ChatSessionID)
	if sess == nil {
		sess = chatpane.NewSessionState(b.ChatSessionID, b.WorkspaceID, b.Agent)
	}
	cb := a.chatCallbacks(pal)
	cb.AssistantName = b.Name
	cb.Placeholder = "Ask anything, @ or /"
	cb.RenderAssistantAvatar = func(ctx *ui.Context, size float32) {
		bots.RenderBotAvatar(ctx, a.Bots, b, size, pal)
	}
	chatpane.Render(c, sess, cb)
}

// openBotFile loads SOUL.md or MEMORY.md from the bot's home (its folder workspace).
func (a *App) openBotFile(b bots.Bot, file string) {
	go func() {
		var doc *editorpane.DocState
		err := a.withBotHomeClient(b, func(ctx context.Context, cl *orcarpc.Client) error {
			text, err := readBotHomeText(ctx, cl, b.WorkspaceID, file)
			if err != nil {
				return err
			}
			doc = editorpane.NewDocState(b.WorkspaceID, file, text, orcarpc.DiskBaselineSignature(text), 0, false, int64(len(text)))
			if b.HostID != "" && b.HostID != "local" && file != "MEMORY.md" {
				doc.SetReadOnly()
			}
			return nil
		})
		a.postUI(func() {
			if a.Bots.SelectedID != b.ID {
				return
			}
			if err != nil {
				a.PostToast("Opening " + file + " failed: " + err.Error())
				return
			}
			a.botsMeta.editorDoc = doc
			a.botsMeta.memOrig = doc.FileText()
			a.Bots.Editing, a.Bots.Tab = file, bots.TabChat
			a.InvalidateViews()
		})
	}()
}

func (a *App) renderBotEditor(c *ui.Context, b bots.Bot, file string, pal theme.Palette) {
	doc := a.botsMeta.editorDoc
	c.SetTheme(pal.UIThemeForCode(a.settings.FontSize))
	editorpane.Render(c, doc, editorpane.Callbacks{
		Palette: pal,
		OnSave: func(d *editorpane.DocState, force bool) {
			if file == "MEMORY.md" {
				a.saveBotMemory(b, d)
				return
			}
			go a.saveEditorDoc(d, force)
		},
	})
}

// saveBotMemory saves MEMORY.md through the bot's memory record: each removed line is forgotten,
// each new line added, so the history holds the owner's change and the bot's turn ends never
// put back a line the owner took out.
func (a *App) saveBotMemory(b bots.Bot, d *editorpane.DocState) {
	removed, added := memoryLineChanges(a.botsMeta.memOrig, d.FileText())
	if len(removed) == 0 && len(added) == 0 {
		a.PostToast("To change MEMORY.md here, add, edit, or remove a bullet.")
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
			if err := a.botsCall(botsCallTimeout, "bots.memory.edit", map[string]any{"botId": b.ID, "text": "- " + line}, nil); err != nil {
				a.PostToast("Adding a memory line failed: " + err.Error())
				return
			}
		}
		a.postUI(func() {
			if a.Bots.SelectedID == b.ID && a.botsMeta.editorDoc == d && a.Bots.Editing == "MEMORY.md" {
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
	go func() {
		a.reloadBotGroups()
		a.refreshBots(true, "")
	}()
}

// botsSectionLeft: what was shown once is not kept when the owner goes elsewhere.
func (a *App) botsSectionLeft() {
	a.Bots.ClearKeys()
}

// ---------- @bot mentions ----------

// loadBotMentionRoster reads bots.roster for the composer's @bot mention picker; pushed bots are
// filtered out when offered (a paused bot cannot be asked).
func (a *App) loadBotMentionRoster() {
	if a.Client() == nil || a.Client().Local == nil {
		return
	}
	var out struct {
		Bots []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Paused bool   `json:"paused"`
		} `json:"bots"`
	}
	if err := a.botsCall(botsCallTimeout, "bots.roster", map[string]any{}, &out); err != nil {
		return
	}
	targets := make([]chatpane.BotMentionTarget, 0, len(out.Bots))
	for _, b := range out.Bots {
		if b.ID == "" {
			continue
		}
		targets = append(targets, chatpane.BotMentionTarget{ID: b.ID, Name: firstNonemptyUI(b.Name, b.ID), Paused: b.Paused})
	}
	a.botsMeta.roster.Store(botMentionRoster{targets: targets})
}

func firstNonemptyUI(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// botMentionTargets is the chatpane mention provider: no targets while bots are off, and only
// unpaused bots from the bots.roster answer (falling back to the loaded bot list until it lands).
func (a *App) botMentionTargets() []chatpane.BotMentionTarget {
	if !a.botsMeta.enabled.Load() {
		return nil
	}
	var list []chatpane.BotMentionTarget
	if v := a.botsMeta.roster.Load(); v != nil {
		list = v.(botMentionRoster).targets
	}
	if len(list) == 0 {
		for _, b := range a.Bots.Bots {
			list = append(list, chatpane.BotMentionTarget{ID: b.ID, Name: b.Name, Paused: b.Paused})
		}
	}
	out := make([]chatpane.BotMentionTarget, 0, len(list))
	for _, t := range list {
		if t.ID != "" && !t.Paused {
			out = append(out, t)
		}
	}
	return out
}

// mentionBot refuses a disabled or paused bot on the UI thread, then opens/creates its bot chat and
// sends the message text (the composer's remaining draft) there.
func (a *App) mentionBot(botID, text string) {
	if !a.botsMeta.enabled.Load() {
		a.PostToast("Bots are off. Turn them on with the gorcaBotsEnabled setting.")
		return
	}
	for _, b := range a.Bots.Bots {
		if b.ID == botID {
			if b.Paused {
				a.PostToast(b.Name + " is paused; resume it before asking.")
				return
			}
			break
		}
	}
	go func() {
		var out struct {
			SessionID string `json:"sessionId"`
		}
		if err := a.botsCall(botsCallTimeout, "bots.chat.open", map[string]any{"botId": botID}, &out); err != nil {
			a.PostToast("Opening the bot's chat failed: " + err.Error())
			return
		}
		if out.SessionID != "" && strings.TrimSpace(text) != "" {
			if cl := a.Client(); cl != nil {
				if err := cl.AgentSessionSend(context.Background(), out.SessionID, 1, text, nil); err != nil {
					a.PostToast("Sending to the bot failed: " + err.Error())
				}
			}
		}
		a.postUI(func() {
			a.Bots.SelectedID, a.Bots.Tab = botID, bots.TabChat
			if b := a.Bots.Selected(); b != nil {
				a.Bots.NameDraft, a.Bots.NameDraftFor = b.Name, b.ID
			}
			a.InvalidateViews()
		})
	}()
}
