package shell

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/automations"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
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
	workIntro   botWorkNotice
	files       botFilesPanel
	focusNewBot string
	roomSeq     uint64
	itemOpen    *itemOpen                         // the item link being opened
	itemMarks   map[itemMarkTarget]*itemMarkQueue // Activity writes on the UI thread, per host and bot
	deepLink    func()                            // opens the link that waits for the bots to be read
	answers     map[string]botsAnswer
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
	rooms     map[string]*chatpane.SessionState
	room      string
	responder string
	drafts    map[botFileKey]botFileDraft
	forks     map[string]*botForkIntent // "source session|reply id" -> its fork, until it is settled
	// layoutSaves are the sidebar layouts still to write, oldest first, one per client;
	// layoutSaving is set while their writer runs. layoutMu guards both.
	layoutMu     sync.Mutex
	layoutSaves  []sidebarLayoutSave
	layoutSaving bool
	// chatsRead is when the read of a bot's chats now shown began, for those read on their own;
	// rereads are the bots about to be read so. Both belong to the UI thread.
	chatsRead           map[string]time.Time
	rereads             map[string]bool
	ownerLockedMachines map[string]bool
	// lookPolls: bots whose running look has a reload on its way.
	lookPolls      sync.Map
	kickoffChecked sync.Map
}

// lookPollEvery is how often a bot is read while its look runs.
const lookPollEvery = 4 * time.Second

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

func isRPCError(err error) bool {
	var rpcErr *orcarpc.RPCError
	return errors.As(err, &rpcErr)
}

func (a *App) botDialMutex(machineID string) *sync.Mutex {
	a.botDialMu.Lock()
	defer a.botDialMu.Unlock()
	if a.botDialWait == nil {
		a.botDialWait = make(map[string]*sync.Mutex)
	}
	m := a.botDialWait[machineID]
	if m == nil {
		m = &sync.Mutex{}
		a.botDialWait[machineID] = m
	}
	return m
}

func (a *App) cachedBotClient(machineID string) *orcarpc.Client {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.client != nil && machineID == a.activeMachineID {
		return a.client
	}
	cl := a.botClients[machineID]
	if cl != nil && (cl.Local != nil || cl.WS != nil) {
		return cl
	}
	return nil
}

func (a *App) ensureBotClientAsync(machineID string) {
	if a.ConnectMachine == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
		defer cancel()
		if _, err := a.botClientFor(ctx, machineID); err == nil {
			a.InvalidateViews()
		}
	}()
}

func (a *App) dropBotClient(machineID string, bad *orcarpc.Client) {
	if bad == nil {
		return
	}
	a.mu.Lock()
	removed := a.botClients[machineID] == bad
	if removed {
		delete(a.botClients, machineID)
		delete(a.remoteLaunchers, bad)
		a.stopChatStreamsLocked(bad)
	}
	a.mu.Unlock()
	if removed {
		go bad.Close()
		a.InvalidateViews()
	}
}

func (a *App) botClientFor(ctx context.Context, machineID string) (*orcarpc.Client, error) {
	if cl := a.cachedBotClient(machineID); cl != nil {
		return cl, nil
	}
	if a.ConnectMachine == nil {
		return nil, errBotsNotHere
	}
	dialMu := a.botDialMutex(machineID)
	dialMu.Lock()
	defer dialMu.Unlock()
	if cl := a.cachedBotClient(machineID); cl != nil {
		return cl, nil
	}
	own, err := a.ConnectMachine(ctx, machineID)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.client != nil && machineID == a.activeMachineID {
		active := a.client
		a.mu.Unlock()
		go own.Close()
		return active, nil
	}
	if a.botClients == nil {
		a.botClients = make(map[string]*orcarpc.Client)
	}
	a.botClients[machineID] = own
	a.mu.Unlock()
	return own, nil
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

func (a *App) callBotRPCOn(ctx context.Context, machineID, method string, params any, out any) error {
	cl, err := a.botClientFor(ctx, machineID)
	if err != nil {
		return err
	}
	err = a.callBotRPC(ctx, cl, method, params, out)
	// After a lost response, another sample could start another run or consume a wait.
	if method == "webhooks.sample" || method == "webhooks.reveal" {
		return err
	}
	if err != nil && !isRPCError(err) && ctx.Err() == nil && !a.isActiveMachine(machineID) {
		a.dropBotClient(machineID, cl)
		if retryCl, retryErr := a.botClientFor(ctx, machineID); retryErr == nil {
			return a.callBotRPC(ctx, retryCl, method, params, out)
		}
	}
	return err
}

func (a *App) botsCallFor(machineID string, timeout time.Duration, method string, params any, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return a.callBotRPCOn(ctx, machineID, method, params, out)
}

func (a *App) botMachineID(botID string) string {
	if botID != "" {
		if b := a.botByID(botID); b != nil {
			return b.MachineID
		}
	}
	return a.currentActiveMachineID()
}

func (a *App) groupMachineID(groupID string) string {
	if groupID != "" && a.Bots != nil {
		if a.Bots.Room.Group.ID == groupID {
			return a.Bots.Room.Group.MachineID
		}
		for _, g := range a.Bots.Groups {
			if g.ID == groupID {
				return g.MachineID
			}
		}
	}
	return a.currentActiveMachineID()
}

func (a *App) botMachineName(machineID string) string {
	if machineID == "" {
		return a.localMachineName()
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if custom := a.machineNames[machineID]; custom != "" {
		return custom
	}
	if mc, ok := a.machineCatalogs[machineID]; ok && mc.Name != "" {
		return mc.Name
	}
	return "Remote machine"
}

// Resolve the folder in the view, not in reloadBots' workers: even reading
// a revision there can subscribe an unrelated memo running on the UI thread.
func (a *App) botWorkspacePath(b bots.Bot) string {
	if b.WorkspaceID == "" {
		return ""
	}
	a.rev.Track()
	if b.MachineID == a.currentActiveMachineID() {
		if p := a.Store.Snapshot().WorktreeByID[b.WorkspaceID].Path; p != "" {
			return p
		}
	}
	a.mu.RLock()
	spaces := a.machineCatalogs[b.MachineID].Spaces
	a.mu.RUnlock()
	for _, wt := range spaces {
		if wt.ID == b.WorkspaceID {
			return wt.Path
		}
	}
	return ""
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
		if a.ConnectMachine == nil {
			log.Printf("gorca: bots: saving the sidebar layout: %v", err)
			return
		}
		local = nil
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
		var err error
		if save.local != nil {
			err = save.local.Call(ctx, "ui.set", map[string]any{bots.SidebarUIKey: save.layout}, &out)
		} else {
			err = a.callBotRPCOn(ctx, "", "ui.set", map[string]any{bots.SidebarUIKey: save.layout}, &out)
		}
		if err != nil {
			log.Printf("gorca: bots: saving the sidebar layout: %v", err)
		}
		cancel()
	}
}

// pollBotsMeta keeps the sidebar's Bots section current, off the UI thread. On the Bots screen it
// reloads everything once a minute; off it, only the sidebar list and its chats, and rarely.
func (a *App) pollBotsMeta(onScreen bool) {
	m := &a.botsMeta
	if a.Client() == nil && a.ConnectMachine == nil {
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
	machineID := a.currentActiveMachineID()
	if a.ConnectMachine != nil {
		machineID = ""
	}
	if a.botsCallFor(machineID, botsCallTimeout, "ui.get", map[string]any{}, &out) != nil {
		return nil, false
	}
	return bots.ParseSidebarLayout(out.UI[bots.SidebarUIKey]), true
}

// refreshBots reloads the bots and the bots' page data: every bot's, or only bot only's.
func (a *App) refreshBots(showLoading bool, only string) { a.reloadBots(showLoading, only, true) }

// refreshBotsList reloads sidebar rows without opening settings, memory or tools.
func (a *App) refreshBotsList() { a.reloadBots(false, "", false) }

type botMachineTarget struct {
	id     string
	name   string
	active bool
}

func (a *App) botMachineTargets() []botMachineTarget {
	activeID := a.currentActiveMachineID()
	hasActive := a.Client() != nil
	if a.ConnectMachine == nil {
		return []botMachineTarget{{id: activeID, name: a.botMachineName(activeID), active: true}}
	}
	known := a.knownMachineIDsAndNames()
	a.mu.RLock()
	catalogs := make(map[string]sidebar.MachineCatalog, len(a.machineCatalogs))
	for k, v := range a.machineCatalogs {
		catalogs[k] = v
	}
	a.mu.RUnlock()
	var targets []botMachineTarget
	seen := map[string]bool{}
	for _, m := range known {
		mc, hasCatalog := catalogs[m.id]
		online := (!hasCatalog && m.id == "") || (hasCatalog && (mc.Status == "" || mc.Status == "Connected"))
		if (m.id == activeID && hasActive) || online {
			targets = append(targets, botMachineTarget{id: m.id, name: m.name, active: m.id == activeID})
			seen[m.id] = true
		}
	}
	if hasActive && !seen[activeID] {
		targets = append(targets, botMachineTarget{id: activeID, name: a.botMachineName(activeID), active: true})
	}
	return targets
}

// botMachineOrder is the saved machines in the order the app lists them, then any other machine
// that answered: the order the merged bot list keeps, so a machine dropping out moves nothing.
func (a *App) botMachineOrder(read map[string]bool) []string {
	var order []string
	seen := map[string]bool{}
	for _, m := range a.knownMachineIDsAndNames() {
		order, seen[m.id] = append(order, m.id), true
	}
	for id := range read {
		if !seen[id] {
			order = append(order, id)
		}
	}
	return order
}

// keepUnreadMachines is fresh, plus what prev holds of the machines in order that were not read
// this time, grouped by machine in that order. A machine that is no longer saved loses its rows.
func keepUnreadMachines[T any](prev, fresh []T, machineOf func(T) string, read map[string]bool, order []string) []T {
	by := make(map[string][]T, len(order))
	for _, item := range fresh {
		by[machineOf(item)] = append(by[machineOf(item)], item)
	}
	for _, item := range prev {
		if id := machineOf(item); !read[id] {
			by[id] = append(by[id], item)
		}
	}
	var out []T
	for _, id := range order {
		out = append(out, by[id]...)
	}
	return out
}

func (a *App) reloadBots(showLoading bool, only string, pages bool) {
	seq := a.botsMeta.seq.Add(1) // taken in the order started: an older answer never overwrites a newer one
	began := time.Now()
	if showLoading {
		a.postUI(func() { a.Bots.Loading = true; a.InvalidateViews() })
	}
	targets := a.botMachineTargets()
	if len(targets) == 0 {
		a.postUI(func() {
			if seq <= a.Bots.Applied {
				return
			}
			a.Bots.Loading = false
			a.Bots.Unavailable = errBotsNotHere.Error()
			a.InvalidateViews()
		})
		return
	}

	type machineBotsResult struct {
		intro       *botWorkIntro
		target      botMachineTarget
		botsEnabled bool
		isDesktop   bool
		bots        []bots.Bot
		groups      []bots.Group
		details     map[string]*bots.Detail
		automations map[string][]bots.Automation
		listener    *bots.Listener
		sidebarBots []bots.Bot
		err         error
	}

	results := make([]machineBotsResult, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func(idx int, tgt botMachineTarget) {
			defer wg.Done()
			var res machineBotsResult
			res.target = tgt
			var list struct {
				Bots         []map[string]any `json:"bots"`
				BotsEnabled  bool             `json:"botsEnabled"`
				BotWorkIntro *botWorkIntro    `json:"botWorkIntro"`
				IsDesktop    *bool            `json:"isDesktop"`
				IsOwnerApp   *bool            `json:"isOwnerApp"`
			}
			if err := a.botsCallFor(tgt.id, botsCallTimeout, "bots.list", map[string]any{"includeItemActivity": true}, &list); err != nil {
				res.err = err
				results[idx] = res
				return
			}
			res.botsEnabled = list.BotsEnabled
			if list.IsOwnerApp == nil || *list.IsOwnerApp {
				res.intro = list.BotWorkIntro
			}
			res.isDesktop = list.IsDesktop == nil || *list.IsDesktop
			if tgt.id == "" && (pages || a.botsMeta.machineName.Load() == nil) {
				var status orcarpc.StatusResult
				if a.botsCallFor(tgt.id, botsCallTimeout, "status.get", map[string]any{}, &status) == nil && status.MachineName != "" {
					a.botsMeta.machineName.Store(&status.MachineName)
				}
			}
			var rooms struct{ Groups []bots.Group }
			if list.BotsEnabled {
				if err := a.botsCallFor(tgt.id, botsCallTimeout, "bots.groups.list", map[string]any{}, &rooms); err != nil {
					log.Printf("gorca: loading groups (%s): %v", tgt.id, err)
				}
			}
			for _, g := range rooms.Groups {
				g.MachineID = tgt.id
				if tgt.id != "" {
					g.MachineName = tgt.name
				}
				res.groups = append(res.groups, g)
			}
			for _, rec := range list.Bots {
				b := bots.BotFromRecord(rec)
				b.MachineID = tgt.id
				if tgt.id != "" {
					b.MachineName = tgt.name
				}
				if list.IsDesktop != nil {
					desk := *list.IsDesktop
					b.IsDesktop = &desk
				}
				if list.IsOwnerApp != nil {
					ownerApp := *list.IsOwnerApp
					b.IsOwnerApp = &ownerApp
				}
				if strings.HasPrefix(b.Avatar, "upload:") && bots.Picture(b.Avatar) == nil {
					var img struct{ Avatar, PNG string }
					if a.botsCallFor(tgt.id, botsCallTimeout, "bots.avatar.read", map[string]string{"botId": b.ID}, &img) == nil && img.Avatar == b.Avatar {
						if data, err := base64.StdEncoding.DecodeString(img.PNG); err == nil {
							bots.CachePicture(b.Avatar, data)
						}
					}
				}
				res.bots = append(res.bots, b)
				if !pages && list.BotsEnabled && b.Status != "imported" && b.Status != "home_missing" {
					res.sidebarBots = append(res.sidebarBots, b)
				}
			}
			if pages && list.BotsEnabled && len(res.bots) > 0 {
				res.details = map[string]*bots.Detail{}
				for _, b := range res.bots {
					if only == "" || only == b.ID {
						res.details[b.ID] = a.loadBotPage(b)
					}
				}
				// What is the same for every bot on this host is read once, not once per bot.
				res.automations, res.listener = a.loadBotsSharedOn(tgt.id)
			}
			results[idx] = res
		}(i, target)
	}
	wg.Wait()

	var (
		succeeded   int
		firstErr    error
		activeErr   error
		anyEnabled  bool
		isDesktop   = true
		hasDesktop  bool
		allBots     []bots.Bot
		allGroups   []bots.Group
		allDetails  map[string]*bots.Detail
		allAutos    map[string][]bots.Automation
		listener    *bots.Listener
		sidebarBots []bots.Bot
		read        = map[string]bool{} // the machines that answered this time
		answers     = map[string]botsAnswer{}
		intros      = map[string]botWorkIntro{}
	)
	for _, res := range results {
		if res.err != nil {
			if firstErr == nil {
				firstErr = res.err
			}
			if res.target.active {
				activeErr = res.err
			}
			var refused *orcarpc.RPCError
			if errors.As(res.err, &refused) && refused.Code == "method_not_found" {
				answers[res.target.id] = botsNotListed
			}
			if !errors.Is(res.err, errBotsNotHere) {
				log.Printf("gorca: bots (%s): %v", res.target.id, res.err)
			}
			continue
		}
		succeeded++
		read[res.target.id], answers[res.target.id] = true, botsListed
		if res.intro != nil && res.botsEnabled {
			intros[res.target.id] = *res.intro
		}
		if res.botsEnabled || len(res.bots) > 0 {
			anyEnabled = true
		}
		if res.target.id == "" || (!hasDesktop && res.target.active) {
			isDesktop = res.isDesktop
			hasDesktop = true
		}
		allBots = append(allBots, res.bots...)
		allGroups = append(allGroups, res.groups...)
		sidebarBots = append(sidebarBots, res.sidebarBots...)
		if len(res.details) > 0 {
			if allDetails == nil {
				allDetails = map[string]*bots.Detail{}
			}
			for id, d := range res.details {
				allDetails[id] = d
			}
		}
		if len(res.automations) > 0 {
			if allAutos == nil {
				allAutos = map[string][]bots.Automation{}
			}
			for id, list := range res.automations {
				allAutos[id] = list
			}
		}
		if res.listener != nil && (listener == nil || res.target.id == "" || res.target.active) {
			listener = res.listener
		}
	}

	if succeeded == 0 {
		err := activeErr
		if err == nil {
			err = firstErr
		}
		if err == nil {
			err = errBotsNotHere
		}
		a.postUI(func() {
			if seq <= a.Bots.Applied {
				return
			}
			a.Bots.Loading = false
			a.botsMeta.answers = answers
			if errors.Is(err, errBotsNotHere) {
				a.Bots.Unavailable = err.Error()
			} else {
				a.Bots.Err = err.Error()
			}
			a.InvalidateViews()
		})
		return
	}

	r := bots.Refresh{
		Seq:         seq,
		IsDesktop:   isDesktop,
		Bots:        allBots,
		Details:     allDetails,
		Automations: allAutos,
		Listener:    listener,
	}
	if !a.botsMeta.layoutRead.Load() {
		r.Layout, r.LayoutRead = a.loadBotsSidebarLayout()
	}
	a.postUI(func() {
		if seq <= a.Bots.Applied {
			return
		}
		a.botsMeta.answers = answers
		// A machine that did not answer keeps the bots it last listed, as Orca keeps an offline
		// host's: the list must not shrink to the machines that happen to be reachable now.
		order := a.botMachineOrder(read)
		kept := keepUnreadMachines(a.Bots.Bots, nil, func(b bots.Bot) string { return b.MachineID }, read, order)
		for _, b := range kept {
			if r.Automations != nil {
				if d := a.Bots.Details[b.ID]; d != nil {
					r.Automations[b.ID] = d.Automations
				}
			}
		}
		r.Bots = keepUnreadMachines(a.Bots.Bots, r.Bots, func(b bots.Bot) string { return b.MachineID }, read, order)
		for i := range r.Bots {
			mID := r.Bots[i].MachineID
			if r.Bots[i].IsOwnerApp != nil {
				if *r.Bots[i].IsOwnerApp && a.botsMeta.ownerLockedMachines != nil {
					delete(a.botsMeta.ownerLockedMachines, mID)
				}
			} else if a.botsMeta.ownerLockedMachines[mID] {
				locked := false
				r.Bots[i].IsOwnerApp = &locked
			}
		}
		anyEnabled = anyEnabled || len(kept) > 0
		a.botsMeta.enabled.Store(anyEnabled)
		a.Bots.Groups = keepUnreadMachines(a.Bots.Groups, allGroups, func(g bots.Group) string { return g.MachineID }, read, order)
		a.Bots.Loading, a.Bots.Err, a.Bots.Unavailable = false, "", ""
		if !anyEnabled {
			a.Bots.Unavailable = "Bots are disabled for this profile."
		}
		a.keepNewerChats(r.Details, began)
		if a.Bots.Apply(r) && r.LayoutRead {
			a.botsMeta.layoutRead.Store(true)
		}
		a.mergeBotWorkIntros(intros)
		a.syncItemActivity(read, seq)
		a.pollLookRuns()
		a.InvalidateViews()
	})
	// Publish the bot list first so a slow chat read never holds up the sidebar.
	for _, b := range sidebarBots {
		if a.botsMeta.seq.Load() != seq {
			break
		}
		go func() {
			if a.botsMeta.seq.Load() == seq {
				a.loadBotChats(b.MachineID, b.ID)
			}
		}()
	}
}

// keepNewerChats puts the chats shown into a reload that began before they were read.
func (a *App) keepNewerChats(details map[string]*bots.Detail, began time.Time) {
	for id, d := range details {
		if shown := a.Bots.Details[id]; shown != nil && a.botsMeta.chatsRead[id].After(began) {
			d.Chats = shown.Chats
			d.Work = mergeBotWork(d.Work, shown.Work)
		}
	}
}

func (a *App) botChatsOn(machineID, id string) ([]bots.Chat, error) {
	var out struct{ Chats []bots.Chat }
	err := a.botsCallFor(machineID, botsCallTimeout, "bots.chats", map[string]any{"botId": id}, &out)
	return out.Chats, err
}

// loadBotPage reads what one bot's page holds that is its own.
func (a *App) loadBotPage(b bots.Bot) *bots.Detail {
	d := &bots.Detail{}
	target := map[string]any{"botId": b.ID}
	var history struct{ Rows []bots.MemoryRow }
	if a.botsCallFor(b.MachineID, botsCallTimeout, "bots.memory.history", target, &history) == nil {
		d.Memory = history.Rows
	}
	d.Chats, _ = a.botChatsOn(b.MachineID, b.ID)
	d.Look, d.Suggestions = a.loadLookAround(b)
	var work struct{ Work []bots.Work }
	if a.botsCallFor(b.MachineID, botsCallTimeout, "bots.work.list", target, &work) == nil {
		d.Work = work.Work
	}

	a.loadChatActivity(b.MachineID, b.ID, d)
	var items struct {
		Items            []bots.Item    `json:"items"`
		Counts           map[string]int `json:"counts"`
		NextClosedCursor string         `json:"nextClosedCursor"`
	}
	if a.botsCallFor(b.MachineID, botsCallTimeout, "bots.items.owner.list", map[string]any{"botId": b.ID, "all": true, "limit": 200}, &items) == nil {
		d.Items = items.Items
		d.ClosedTotal = items.Counts["done"] + items.Counts["canceled"]
		if len(items.Items) > 0 {
			last := items.Items[len(items.Items)-1]
			if last.Status == "done" || last.Status == "canceled" {
				d.ClosedCursor = items.NextClosedCursor
			}
		}
	}
	var tools struct {
		Own            []bots.Tool `json:"own"`
		Inherited      []bots.InheritedTool
		HostMcpServers *bool
		Problems       map[string]struct{ Kind, Detail string }
	}
	if err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.tools.list", target, &tools); err == nil {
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
	if a.botsCallFor(b.MachineID, botsCallTimeout, "webhooks.list", map[string]any{"botId": b.ID}, &hooks) == nil {
		d.Hooks = hooks.Hooks
	}
	return d
}

// loadLookAround reads what a bot's Look around is doing and its suggestions. A failed read is a
// state of its own, not an empty list.
func (a *App) loadLookAround(b bots.Bot) (bots.LookState, []bots.Suggestion) {
	var activity struct {
		UpNext *struct {
			Items []bots.Suggestion
			State struct {
				Running                      bool
				LastLookedAt, TookMs, NextAt int64
				Error, Notice                string
			}
		}
		LookAround struct{ Error string }
	}
	if err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.activity", map[string]any{"botId": b.ID}, &activity); err != nil {
		return bots.LookState{Failed: true}, nil
	}
	l := bots.LookState{Read: true, Error: activity.LookAround.Error}
	if up := activity.UpNext; up != nil {
		st := up.State
		l.Running, l.LastLookedAt, l.TookMs, l.NextAt, l.Error, l.Notice = st.Running, st.LastLookedAt, st.TookMs, st.NextAt, st.Error, st.Notice
		return l, up.Items
	}
	return l, nil
}

// pollLookRuns reads a bot again every few seconds while its look is under way, so its end and its
// suggestions show at once and not at the next minute's reload. One timer per bot.
func (a *App) pollLookRuns() {
	for id, d := range a.Bots.Details {
		if d == nil || !d.Look.Running {
			continue
		}
		if _, busy := a.botsMeta.lookPolls.LoadOrStore(id, struct{}{}); busy {
			continue
		}
		time.AfterFunc(lookPollEvery, func() {
			a.botsMeta.lookPolls.Delete(id)
			a.refreshBots(false, id)
		})
	}
}

// loadBotsSharedOn reads the automations (sorted by bot) and the webhook listener on one machine.
func (a *App) loadBotsSharedOn(machineID string) (map[string][]bots.Automation, *bots.Listener) {
	var listener *bots.Listener
	var l bots.Listener
	if a.botsCallFor(machineID, botsCallTimeout, "webhooks.listener", map[string]any{}, &l) == nil {
		listener = &l
	}
	var autos orcarpc.AutomationListResponse
	if a.botsCallFor(machineID, botsCallTimeout, "automation.list", map[string]any{}, &autos) != nil {
		return nil, listener
	}
	return botsAutomationsOf(autos), listener
}

func botsAutomationsOf(list orcarpc.AutomationListResponse) map[string][]bots.Automation {
	out := map[string][]bots.Automation{}
	byID := make(map[string]orcarpc.AutomationListEntry, len(list.Items))
	for _, item := range list.Items {
		byID[item.AutomationID] = item
	}
	for i := range list.Automations {
		au := &list.Automations[i]
		if au.Bot == nil || au.Bot.BotID == "" {
			continue
		}
		id := au.Bot.BotID
		row := bots.Automation{Prompt: au.Prompt, ID: au.ID, Name: au.Name, Enabled: au.Enabled, CreatedAt: au.CreatedAt}
		if au.Precheck != nil {
			row.Precheck = au.Precheck.Command
		}
		if au.LastRunAt != nil {
			row.LastRunAt = *au.LastRunAt
		}
		entry := byID[au.ID]
		status := ""
		if usage := entry.UsageSummary; usage != nil {
			row.LastRunID = usage.LastRunID
			if usage.LastRunAt != nil {
				row.LastRunAt = *usage.LastRunAt
			}
			if usage.LastRunStatus != nil {
				status = *usage.LastRunStatus
				row.Outcome, row.OutcomeTone = automations.RunStatusBadge(status, usage.LastRunErrorCode)
				row.Running = status == "pending" || status == "dispatching" || status == "dispatched"
			}
		}
		var once *struct {
			By int64 `json:"by"`
		}
		if len(au.Once) != 0 && json.Unmarshal(au.Once, &once) == nil && once != nil {
			claimed := row.Running || status == "completed"
			if entry.WaitClaimed != nil {
				claimed = *entry.WaitClaimed
			}
			if claimed {
				continue
			}
			row.Wait, row.Deadline, row.NextRunAt = true, once.By, once.By
		}
		if len(au.On) > 0 {
			row.Events = automations.FormatAutomationTriggerShort(orcarpc.AutomationItem{On: au.On})
		}
		if !row.Wait && !automations.IsEventOnlyAutomation(*au) {
			row.NextRunAt = au.NextRunAt
			row.Scheduled = au.RRule != "" || au.NextRunAt > 0
			if au.RRule != "" {
				row.When = automations.FormatScheduleHuman(au.RRule, au.Timezone)
			}
		}
		out[id] = append(out[id], row)
	}
	// Switches never move a row. Waits follow tasks, soonest deadline first.
	for _, rows := range out {
		slices.SortFunc(rows, func(a, b bots.Automation) int {
			if a.Wait != b.Wait {
				if a.Wait {
					return 1
				}
				return -1
			}
			if a.Wait && a.Deadline != b.Deadline {
				if a.Deadline == 0 {
					return 1
				}
				if b.Deadline == 0 {
					return -1
				}
				return cmp.Compare(a.Deadline, b.Deadline)
			}
			return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), strings.Compare(a.ID, b.ID))
		})
	}
	return out
}

func (a *App) setWebhookPaused(hookID string, paused bool) {
	if a.Client() == nil {
		a.PostToast(errBotsNotHere.Error())
		return
	}
	botID := a.Bots.SelectedID
	what := "Pausing webhook"
	doneMsg := "Webhook paused"
	if !paused {
		what = "Resuming webhook"
		doneMsg = "Webhook resumed"
	}
	a.botsDo(what, botID, "hook-pause-"+hookID, botsConfirmTimeout, "webhooks.pause", map[string]any{"hookId": hookID, "paused": paused}, func(map[string]any) {
		a.Bots.Panel.RefreshConnectors()
		a.syncCloudWebhooks()
		a.PostToast(doneMsg)
	})
}

func (a *App) deleteWebhook(hookID string) {
	if a.Client() == nil {
		a.PostToast(errBotsNotHere.Error())
		return
	}
	botID := a.Bots.SelectedID
	a.botsDo("Deleting webhook", botID, "hook-delete-"+hookID, botsConfirmTimeout, "webhooks.delete", map[string]any{"hookId": hookID}, func(map[string]any) {
		a.Bots.Panel.RefreshConnectors()
		a.syncCloudWebhooks()
		a.PostToast("Webhook deleted")
	})
}

// botsDo runs an owner action off the UI thread, then reloads bot's page (every bot's when bot is
// empty); a failure is a toast.
func (a *App) botsDo(what, bot, busyKey string, timeout time.Duration, method string, params any, after func(out map[string]any)) {
	a.botsDoWith(a.botMachineID(bot), what, bot, busyKey, timeout, method, params, after, nil)
}

func (a *App) botsDoFor(machineID, what, bot, busyKey string, timeout time.Duration, method string, params any, after func(out map[string]any)) {
	a.botsDoWith(machineID, what, bot, busyKey, timeout, method, params, after, nil)
}

// botsDoWith is botsDoFor with a say in what a failure tells the owner: failed may return the whole
// toast, or "" to keep the usual "<what> failed: <error>".
func (a *App) botsDoWith(machineID, what, bot, busyKey string, timeout time.Duration, method string, params any, after func(out map[string]any), failed func(error) string) {
	go func() {
		var out map[string]any
		err := a.botsCallFor(machineID, timeout, method, params, &out)
		a.finishBotAction(machineID, what, bot, busyKey, out, err, after, failed)
	}()
}

func (a *App) finishBotAction(machineID, what, bot, busyKey string, out map[string]any, err error, after func(map[string]any), failed func(error) string) {
	a.postUI(func() {
		if busyKey != "" {
			delete(a.Bots.Busy, busyKey)
		}
		if err != nil {
			a.Bots.ActionError = err.Error()
			var target *bots.Bot
			if bot != "" {
				target = a.botByID(bot)
			}
			if target == nil && machineID != "" {
				target = &bots.Bot{MachineID: machineID, MachineName: a.botMachineName(machineID)}
			}
			notice := bots.FormatActionProblem(target, what, err.Error())
			if notice.OwnerLocked {
				a.markMachineOwnerAppLocked(machineID)
			}
			text := notice.Toast
			if failed != nil {
				if own := failed(err); own != "" {
					text = own
				}
			}
			a.Bots.Rev.Touch()
			a.PostToast(text)
		} else if after != nil {
			after(out)
		}
		a.InvalidateViews()
	})
	if err == nil {
		a.refreshBots(false, bot)
	}
}

func (a *App) botAgentModels(machineID, agent string) tabstrip.LauncherModels {
	a.rev.Track()
	cl := a.cachedBotClient(machineID)
	if cl == nil && machineID == "" {
		cl = a.trackedClient()
	}
	return a.agentModels(cl, agent)
}

func (a *App) copyHostWebhook(b bots.Bot, id, endpoint string, signingKey bool, visible func() bool, done func()) {
	if a.CopyText == nil {
		done()
		a.PostToast("Clipboard unavailable.")
		return
	}
	if !signingKey {
		a.CopyText(endpoint)
		done()
		a.PostToast("Copied host webhook URL")
		return
	}
	go func() {
		var out struct{ Key, URL string }
		err := a.botsCallFor(b.MachineID, botsConfirmTimeout, "webhooks.reveal", map[string]any{"hookId": id}, &out)
		a.postUI(func() {
			defer done()
			if !visible() || !a.botOn(b.MachineID, b.ID) || a.Bots.SelectedID != b.ID {
				return
			}
			if err != nil || out.URL != endpoint || out.Key == "" {
				a.PostToast("Signing key not copied. Check that the hook is active and approve the request on the host.")
				return
			}
			a.CopyText(out.Key)
			a.PostToast("Copied host webhook signing key")
		})
	}()
}

func (a *App) botsCallbacks(pal theme.Palette) bots.Callbacks {
	upd := func(b bots.Bot, updates map[string]any) {
		a.Bots.ActionError = ""
		a.botsDoFor(b.MachineID, "Saving "+b.Name, b.ID, "", botsCallTimeout, "bots.update", map[string]any{"botId": b.ID, "updates": updates}, nil)
	}
	listHome := func(dir string) func(bots.Bot, func([]string, error)) {
		return func(b bots.Bot, finish func([]string, error)) {
			if b.WorkspaceID == "" || (a.Client() == nil && a.ConnectMachine == nil) {
				finish(nil, errBotsNotHere)
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
				defer cancel()
				cl, err := a.botClientFor(ctx, b.MachineID)
				var entries []orcarpc.DirEntry
				if err == nil {
					entries, err = cl.FilesReadDir(ctx, b.WorkspaceID, dir)
				}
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
					finish(names, err)
					a.InvalidateViews()
				})
			}()
		}
	}
	return bots.Callbacks{
		HostUnavailable: func(machineID string) string {
			a.rev.Track()
			a.mu.RLock()
			defer a.mu.RUnlock()
			if machineID == a.activeMachineID && a.client != nil {
				return ""
			}
			if a.ConnectMachine == nil && a.botClients[machineID] == nil {
				return "Offline"
			}
			status := a.machineCatalogs[machineID].Status
			if status == "Connected" {
				return ""
			}
			return status
		},
		RenderCloudWebhooksNotice: a.renderCloudWebhooksNotice,
		RenderCloudWebhook:        a.renderCloudWebhook,
		CopyWebhookValue:          a.copyHostWebhook,
		CheckWebhook: func(b bots.Bot, hookID string, sample bool, finish func(string, error)) {
			go func() {
				method := "webhooks.check"
				if sample {
					method = "webhooks.sample"
				}
				var out struct {
					Matched, Unmatched, Unknown int
					State                       string
				}
				err := a.botsCallFor(b.MachineID, botsCallTimeout, method, map[string]any{"hookId": hookID}, &out)
				a.postUI(func() {
					message := fmt.Sprintf("Past calls: %d match · %d don’t match · %d unavailable", out.Matched, out.Unmatched, out.Unknown)
					if sample {
						message = "Sample call: " + out.State
					}
					finish(message, err)
					a.InvalidateViews()
				})
			}()
		},
		LoadWebhookCalls: func(b bots.Bot, hookID string, finish func([]bots.HookCall, error)) {
			if hookID == "" {
				finish(nil, nil)
				return
			}
			go func() {
				var out struct {
					Calls []bots.HookCall `json:"calls"`
				}
				err := a.botsCallFor(b.MachineID, botsCallTimeout, "webhooks.calls", map[string]any{"hookId": hookID}, &out)
				a.postUI(func() {
					finish(out.Calls, err)
					a.InvalidateViews()
				})
			}()
		},
		SearchChats:     a.searchBotChats,
		LoadItemEvents:  a.loadItemEvents,
		LoadClosedItems: a.loadClosedItems,
		Mentions:        a.itemMentions(pal),
		LocalActions:    a.localBotActions(),
		Palette:         pal,
		RailVisible:     a.railVisible,
		OnRefresh:       func() { go a.refreshBots(true, "") },
		OnBack:          func() { a.SetActiveSection(apprail.SectionWorkspaces) },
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
		OnRevealAsk: a.revealBotAsk,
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
			}, a.itemChanged)
		},
		OnLink: a.openBotLink,
		OnApproveTool: func(b bots.Bot, t bots.Tool) {
			a.botsDo("Approving "+t.Name, b.ID, "approve-"+b.ID+"-"+t.Name, botsConfirmTimeout, "bots.tools.update", map[string]any{"botId": b.ID, "name": t.Name, "version": t.Version, "approve": true}, nil)
		},
		OnRemoveTool: func(b bots.Bot, t bots.Tool) {
			a.botsDo("Removing "+t.Name, b.ID, "", botsCallTimeout, "bots.tools.remove", map[string]any{"botId": b.ID, "name": t.Name}, nil)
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
		OnRename:   func(b bots.Bot, name string) { upd(b, map[string]any{"name": name}) },
		OnSetAgent: func(b bots.Bot, agent string) { upd(b, map[string]any{"agent": agent}) },
		OnSetBotSetup: func(b bots.Bot, agent string, launch *bots.BotLaunch) {
			updates := map[string]any{}
			if agent != "" && agent != b.Agent {
				updates["agent"] = agent
			}
			if launch == nil || launch.Empty() {
				updates["launch"] = nil
			} else {
				updates["launch"] = launch.ToParams()
			}
			upd(b, updates)
		},
		OnSetPermMode: a.setBotPermission,

		ItemKeys:               &a.settings.BotItemKeys,
		SkipAgentSwitchConfirm: func() bool { return !a.settings.AskBotAgentSwitch },
		OnOpenAgentSettings: func() {
			a.settings.ActiveTab = settings.TabAgents
			a.openSettings()
		},
		AgentModels: a.botAgentModels,
		HostPermissions: func(machineID string) (orcarpc.AgentPermissions, bool) {
			a.rev.Track()
			return a.hostAgentPermissions(machineID)
		},
		OnPause: func(b bots.Bot, paused bool) { upd(b, map[string]any{"paused": paused}) },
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
		SettingsAgents: func() map[string]bool {
			if b := a.Bots.Selected(); b != nil {
				if cl := a.cachedBotClient(b.MachineID); cl != nil {
					return a.chatInventory(cl).runnable
				}
			}
			return a.chatInventory(a.trackedClient()).runnable
		},
		FolderPath: func(b bots.Bot) string { return a.botWorkspacePath(b) },
		LoadConnectors: func(b bots.Bot, refresh bool, finish func(bots.ConnectorStatus, error)) {
			if a.Client() == nil && a.ConnectMachine == nil {
				finish(bots.ConnectorStatus{}, errBotsNotHere)
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
				defer cancel()
				var status bots.ConnectorStatus
				err := a.callBotRPCOn(ctx, b.MachineID, "bots.connectors", map[string]any{"botId": b.ID, "refresh": refresh}, &status)
				a.postUI(func() {
					finish(status, err)
					a.InvalidateViews()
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
			a.botsDoFor(b.MachineID, "Adding connector", b.ID, key, botsCallTimeout, "automation.create", map[string]any{
				"name": name, "prompt": prompt, "on": []string{trigger},
				"bot": map[string]string{"botId": b.ID, "runsIn": "chat", "resultsTo": "chat"},
			}, func(_ map[string]any) {
				done()
				a.syncCloudWebhooks()
			})
		},
		LoadSkills: listHome("skills"), LoadTopics: listHome("memory"),
		LoadSkillScan: func(b bots.Bot, finish func(bots.SkillScan, error)) {
			if a.Client() == nil && a.ConnectMachine == nil {
				finish(bots.SkillScan{}, errBotsNotHere)
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
				defer cancel()
				var scan bots.SkillScan
				err := a.callBotRPCOn(ctx, b.MachineID, "bots.skillProjects.scan", map[string]any{"botId": b.ID}, &scan)
				a.postUI(func() {
					finish(scan, err)
					a.InvalidateViews()
				})
			}()
		},
		OnReviewSkillProject: func(b bots.Bot, repoID string, finish func(*bots.SkillProjectReview, error)) {
			go func() {
				var out struct{ Review *bots.SkillProjectReview }
				err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.skillProjects.scan", map[string]any{"botId": b.ID, "reviewRepoId": repoID}, &out)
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
				err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.update", map[string]any{"botId": b.ID, "updates": updates}, &out)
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
				err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.discord."+method, p, &out)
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

// Bot homes still back file and chat operations, but have their own sidebar rows. The homes are
// those of every machine's bots, keyed by sidebar.BotHomeKey.
func (a *App) botHomeIDs() map[string]bool {
	if a.Bots == nil || !a.botsMeta.enabled.Load() {
		return nil
	}
	homes := make(map[string]bool, len(a.Bots.Bots)+len(a.Bots.Groups))
	for _, b := range a.Bots.Bots {
		if b.WorkspaceID != "" {
			homes[sidebar.BotHomeKey(b.MachineID, b.WorkspaceID)] = true
		}
	}
	for _, g := range a.Bots.Groups {
		if g.FolderWorkspaceID != "" {
			homes[sidebar.BotHomeKey(g.MachineID, "folder:"+strings.TrimPrefix(g.FolderWorkspaceID, "folder:"))] = true
		}
	}
	return homes
}

// botWorkspaceIDs returns workspaces created or owned by bots across machines, keyed by sidebar.BotHomeKey.
func (a *App) botWorkspaceIDs() map[string]bool {
	if a.Bots == nil || !a.botsMeta.enabled.Load() {
		return nil
	}
	a.Bots.Rev.Track()
	out := make(map[string]bool)
	for _, b := range a.Bots.Bots {
		d := a.Bots.Details[b.ID]
		if d == nil {
			continue
		}
		for _, w := range d.Work {
			if w.WorktreeID != "" && w.WorktreeID != b.WorkspaceID {
				out[sidebar.BotHomeKey(b.MachineID, w.WorktreeID)] = true
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// botOfWorkspace is the bot whose home a workspace of a machine is, nil for any other workspace.
func (a *App) botOfWorkspace(machineID, worktreeID string) *bots.Bot {
	if a.Bots == nil || worktreeID == "" {
		return nil
	}
	for i := range a.Bots.Bots {
		if b := &a.Bots.Bots[i]; b.MachineID == machineID && b.WorkspaceID == worktreeID {
			return b
		}
	}
	return nil
}

// openBotAgent shows an agent that belongs to a bot (home chat, side chat, or worker session)
// in the Bots section, or a group folder/member session in that group's room.
func (a *App) openBotAgent(ag *state.AgentItem) bool {
	if ag == nil || a.Bots == nil {
		return false
	}
	openMatchedBot := func(b bots.Bot, chatID string) bool {
		id, home := b.ID, b.ChatSessionID
		a.selectBot(id)
		if chatID != "" && chatID != home {
			a.Bots.ChatID = chatID
			go a.refreshBots(false, id)
		}
		a.SetActiveSection(apprail.SectionBots)
		a.touchBots()
		return true
	}
	if b := a.botOfWorkspace(ag.MachineID, ag.WorktreeID); b != nil {
		return openMatchedBot(*b, ag.SessionID)
	}
	if g := a.groupOfWorkspace(ag.MachineID, ag.WorktreeID); g != nil {
		a.openBotRoom(g.ID, "", 0)
		a.SetActiveSection(apprail.SectionBots)
		return true
	}
	if ag.SessionID != "" {
		for _, g := range a.Bots.Groups {
			if g.MachineID != ag.MachineID {
				continue
			}
			for _, m := range g.Members {
				if m.SessionID == ag.SessionID {
					a.openBotRoom(g.ID, "", 0)
					a.SetActiveSection(apprail.SectionBots)
					return true
				}
			}
		}
		for _, b := range a.Bots.Bots {
			if b.MachineID != ag.MachineID {
				continue
			}
			if b.ChatSessionID != "" && b.ChatSessionID == ag.SessionID {
				return openMatchedBot(b, "")
			}
			d := a.Bots.Detail(b.ID)
			for _, ch := range d.Chats {
				if ch.ID == ag.SessionID {
					if ch.GroupID != "" {
						a.openBotRoom(ch.GroupID, "", 0)
						a.SetActiveSection(apprail.SectionBots)
						return true
					}
					if ch.Home {
						return openMatchedBot(b, "")
					}
					return openMatchedBot(b, ch.ID)
				}
			}
			for _, w := range d.Work {
				if w.SessionID != "" && w.SessionID == ag.SessionID {
					return openMatchedBot(b, w.SessionID)
				}
			}
		}
	}
	if ag.TerminalHandle != "" {
		for _, b := range a.Bots.Bots {
			if b.MachineID != ag.MachineID {
				continue
			}
			d := a.Bots.Detail(b.ID)
			for _, w := range d.Work {
				if w.Terminal != "" && w.Terminal == ag.TerminalHandle {
					if w.SessionID != "" {
						return openMatchedBot(b, w.SessionID)
					}
					if !a.isKnownLiveMachineTerminal(ag.MachineID, ag.TerminalHandle) {
						return openMatchedBot(b, w.ChatID)
					}
				}
			}
		}
	}
	return false
}

func (a *App) structuredBotWorkerTerminals() map[string]bots.Work {
	if a.Bots == nil {
		return nil
	}
	var out map[string]bots.Work
	for _, b := range a.Bots.Bots {
		d := a.Bots.Details[b.ID]
		if d == nil {
			continue
		}
		for _, w := range d.Work {
			if w.Terminal != "" && w.SessionID != "" {
				if out == nil {
					out = make(map[string]bots.Work)
				}
				out[sidebar.BotHomeKey(b.MachineID, w.Terminal)] = w
			}
		}
	}
	return out
}

func (a *App) filterCatalogAgentsForBotWorkers(machineID string, agents []*state.AgentItem) []*state.AgentItem {
	workers := a.structuredBotWorkerTerminals()
	if len(workers) == 0 || len(agents) == 0 {
		return agents
	}
	seenSessions := make(map[string]bool, len(agents))
	for _, ag := range agents {
		if ag != nil && ag.SessionID != "" && ag.TerminalHandle == "" {
			seenSessions[ag.SessionID] = true
		}
	}
	out := make([]*state.AgentItem, 0, len(agents))
	for _, ag := range agents {
		if ag == nil {
			continue
		}
		if ag.TerminalHandle != "" {
			if w, ok := workers[sidebar.BotHomeKey(machineID, ag.TerminalHandle)]; ok && w.SessionID != "" {
				if seenSessions[w.SessionID] {
					continue
				}
				seenSessions[w.SessionID] = true
				cp := *ag
				cp.ID = w.SessionID
				cp.SessionID = w.SessionID
				cp.TerminalHandle = ""
				if w.Title != "" && orcarpc.ConversationTitleOrEmpty(cp.Name, cp.Provider) == "" {
					cp.Name = w.Title
				}
				out = append(out, &cp)
				continue
			}
		}
		out = append(out, ag)
	}
	return out
}

func (a *App) needsBotPrimeOnMachine(machineID string) bool {
	if a.Bots == nil || !a.botsMeta.enabled.Load() {
		return false
	}
	hasBot := false
	for _, b := range a.Bots.Bots {
		if b.MachineID == machineID {
			hasBot = true
			if d := a.Bots.Details[b.ID]; d != nil && (len(d.Chats) > 0 || len(d.Work) > 0) {
				return false
			}
		}
	}
	return hasBot
}

func (a *App) isKnownWorkspaceChatTab(machineID, sessionID string) bool {
	if sessionID == "" {
		return false
	}
	if a.shownMachine() == machineID {
		if a.Layout != nil {
			a.Layout.Lock()
			for _, pane := range a.Layout.AllWorkspacePanes() {
				for _, tab := range pane.Tabs {
					if !tab.SavedOnly && tab.Kind == splittree.TabChat && tab.SessionID == sessionID {
						a.Layout.Unlock()
						return true
					}
				}
			}
			a.Layout.Unlock()
		}
		a.mu.RLock()
		for _, inv := range a.hostTabSnapshots {
			for _, tab := range inv.snap.Tabs {
				if !tab.SavedOnly && tab.Type == "agent-session" && tab.SessionID == sessionID {
					a.mu.RUnlock()
					return true
				}
			}
		}
		a.mu.RUnlock()
	}
	return false
}

func (a *App) isKnownLiveMachineTerminal(machineID, handle string) bool {
	if handle == "" {
		return false
	}
	if a.shownMachine() == machineID {
		if a.Layout != nil {
			a.Layout.Lock()
			for _, pane := range a.Layout.AllWorkspacePanes() {
				for _, tab := range pane.Tabs {
					if !tab.SavedOnly && tab.Kind == splittree.TabTerminal && tab.TerminalHandle == handle {
						a.Layout.Unlock()
						return true
					}
				}
			}
			a.Layout.Unlock()
		}
		a.mu.RLock()
		for _, inv := range a.hostTabSnapshots {
			for _, tab := range inv.snap.Tabs {
				if !tab.SavedOnly && tab.Type == "terminal" && tab.Terminal == handle {
					a.mu.RUnlock()
					return true
				}
			}
		}
		a.mu.RUnlock()
	}
	return false
}

func (a *App) primeBotsForMachine(ctx context.Context, machineID string) {
	var raw struct {
		Enabled bool             `json:"enabled"`
		Bots    []map[string]any `json:"bots"`
	}
	if a.callBotRPCOn(ctx, machineID, "bots.list", nil, &raw) != nil || !raw.Enabled {
		return
	}
	type primedBot struct {
		bot    bots.Bot
		detail *bots.Detail
	}
	primed := make([]primedBot, 0, len(raw.Bots))
	for _, entry := range raw.Bots {
		b := bots.BotFromRecord(entry)
		b.MachineID = machineID
		b.MachineName = a.botMachineName(machineID)
		detail := &bots.Detail{}
		var chatsOut struct{ Chats []bots.Chat }
		if a.callBotRPCOn(ctx, machineID, "bots.chats", map[string]any{"botId": b.ID}, &chatsOut) == nil {
			detail.Chats = chatsOut.Chats
		}
		var tree struct {
			Chats []struct {
				ChatID, Live      string
				Unseen            bool
				Running, Finished []chatTreeWorker
			}
		}
		if a.callBotRPCOn(ctx, machineID, "bots.chatTree", map[string]string{"botId": b.ID}, &tree) == nil {
			for _, row := range tree.Chats {
				for _, w := range append(row.Running, row.Finished...) {
					if w.DispatchID == "" {
						continue
					}
					detail.Work = append(detail.Work, w.work(row.ChatID))
				}
			}
		}
		primed = append(primed, primedBot{bot: b, detail: detail})
	}
	if len(primed) == 0 {
		return
	}
	done := make(chan struct{})
	a.postUI(func() {
		defer close(done)
		if a.Bots == nil {
			return
		}
		a.botsMeta.enabled.Store(true)
		existing := slices.Clone(a.Bots.Bots)
		for _, pb := range primed {
			idx := slices.IndexFunc(existing, func(cur bots.Bot) bool { return cur.ID == pb.bot.ID })
			if idx >= 0 {
				existing[idx] = pb.bot
			} else {
				existing = append(existing, pb.bot)
			}
			d := a.Bots.Details[pb.bot.ID]
			if d == nil {
				d = &bots.Detail{}
				a.Bots.Details[pb.bot.ID] = d
			}
			if len(pb.detail.Chats) > 0 {
				d.Chats = pb.detail.Chats
			}
			d.Work = mergeBotWork(d.Work, pb.detail.Work)
		}
		a.Bots.SetBots(existing)
		a.touchBots()
	})
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (a *App) resolvePartyOnMachine(ctx context.Context, machineID, address string) (kind, sessionID, worktreeID, lost string) {
	if address == "" {
		return "", "", "", ""
	}
	var out struct {
		Location *struct {
			Kind       string `json:"kind"`
			SessionID  string `json:"sessionId"`
			WorktreeID string `json:"worktreeId"`
			Handle     string `json:"handle"`
		} `json:"location"`
		Lost string `json:"lost"`
	}
	if a.callBotRPCOn(ctx, machineID, "orchestration.partyLocation", map[string]any{"address": address}, &out) != nil {
		return "", "", "", ""
	}
	if out.Location == nil {
		return "", "", "", out.Lost
	}
	return out.Location.Kind, out.Location.SessionID, out.Location.WorktreeID, out.Lost
}

func (a *App) tryOpenBotAgentAsync(ag state.AgentItem, fallback func()) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
		defer cancel()
		addr := ag.TerminalHandle
		if addr == "" && ag.SessionID != "" {
			addr = "orca_session_id:" + ag.SessionID
		}
		kind, resolvedSID, resolvedWT, lost := a.resolvePartyOnMachine(ctx, ag.MachineID, addr)
		if a.needsBotPrimeOnMachine(ag.MachineID) || kind == "chat" {
			a.primeBotsForMachine(ctx, ag.MachineID)
		}
		terminalMissing := lost == "terminal"
		if !terminalMissing && ag.TerminalHandle != "" && kind == "" {
			var termOut struct {
				Terminals []orcarpc.TerminalInfo `json:"terminals"`
			}
			if a.callBotRPCOn(ctx, ag.MachineID, "terminal.list", nil, &termOut) == nil {
				found := false
				for _, t := range termOut.Terminals {
					if t.Handle == ag.TerminalHandle {
						found = true
						break
					}
				}
				if !found {
					terminalMissing = true
				}
			}
		}
		a.postUI(func() {
			if kind == "chat" && resolvedSID != "" {
				resolved := ag
				resolved.SessionID = resolvedSID
				resolved.TerminalHandle = ""
				if resolvedWT != "" {
					resolved.WorktreeID = resolvedWT
				}
				if a.openBotAgent(&resolved) {
					return
				}
			}
			if a.openBotAgent(&ag) {
				return
			}
			if ag.TerminalHandle != "" && terminalMissing {
				a.PostToast("This worker session has ended.")
				return
			}
			if fallback != nil {
				fallback()
			}
		})
	}()
}

// groupOfWorkspace is the group whose room a workspace of a machine is, nil for any other workspace.
func (a *App) groupOfWorkspace(machineID, worktreeID string) *bots.Group {
	if a.Bots == nil || worktreeID == "" {
		return nil
	}
	for i := range a.Bots.Groups {
		if g := &a.Bots.Groups[i]; g.MachineID == machineID && g.FolderWorkspaceID != "" && "folder:"+strings.TrimPrefix(g.FolderWorkspaceID, "folder:") == worktreeID {
			return g
		}
	}
	return nil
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
		a.ensureChatSessionOn(b.MachineID, splittree.Tab{SessionID: b.ChatSessionID, WorktreeID: b.WorkspaceID, Agent: b.Agent}, 0)
		a.markChatSeen(b)
		if b.FirstRun {
			if _, checked := a.botsMeta.kickoffChecked.LoadOrStore(b.ID, struct{}{}); !checked {
				go func(mID, botID string) {
					var out map[string]any
					_ = a.botsCallFor(mID, botsCallTimeout, "bots.chat.open", map[string]any{"botId": botID}, &out)
				}(b.MachineID, b.ID)
			}
		}
		return
	}
	if a.Bots.OpenFailure == b.ID || !a.botsMeta.opening.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer func() { a.postUI(func() { a.botsMeta.opening.Store(false); a.InvalidateViews() }) }()
		var out map[string]any
		if err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.chat.open", map[string]any{"botId": b.ID}, &out); err != nil {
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
	cb.Offline = func() bool { a.rev.Track(); return a.cachedBotClient(bot().MachineID) == nil }
	cb.Mentions = func() []uikit.MentionCandidate {
		mID := bot().MachineID
		return a.botMentions(pal, func(other bots.Bot) bool {
			return other.MachineID != mID || (other.WorkspaceID != "" && other.WorkspaceID == b.WorkspaceID)
		})
	}
	cb.BotName = func() string { return bot().Name }
	cb.OnOpenAutomationRun = func(automationID, runID string) {
		a.openAutomationRecord(b.MachineID, automationID, runID)
	}
	cb.BotPurpose = func() string { return bot().Specialty }
	cb.BotPicture = func() *ui.Bitmap { return bots.Picture(bot().Avatar) }
	cb.Agents = func() []orcarpc.RegisteredAgent {
		return bots.ChatAgents(a.chatInventory(a.cachedBotClient(bot().MachineID)).agents)
	}
	cb.AgentModels = func(agent string) chatpane.AgentModels {
		return a.chatAgentModels(a.cachedBotClient(bot().MachineID), agent)
	}
	// The bot's own machine and home folder, never a branch or another machine's name.
	cb.Context = func() chatpane.Context {
		a.rev.Track()
		cur := bot()
		return chatpane.Context{Machine: a.botMachineName(cur.MachineID), Folder: cur.Name, FolderPath: a.botWorkspacePath(cur)}
	}
	cb.OnSetOption = func(sessionID, key, value string) {
		cur := bot()
		a.setChatOption(sessionID, key, value, func(sess *chatpane.SessionState, err error) {
			if err != nil {
				sess.Fail("Could not change the setting: " + chatReason(err))
				return
			}
			go a.refreshBots(false, cur.ID)
		})
	}
	cb.OnSend = func(sessionID, messageID, text string, attachments []chatpane.PendingAttachment) {
		asked := false
		cur := bot()
		hostKey := a.chatHostKey()
		if cur.MachineID != "" {
			hostKey = "machine:" + cur.MachineID
		}
		a.chatChange(sessionID, func(ctx context.Context, cl *orcarpc.Client, _ *chatpane.SessionState, fence int) error {
			paths, err := uploadChatAttachments(hostKey, sessionID, attachments, func(att chatpane.PendingAttachment, data []byte) (string, error) {
				return cl.AgentSessionUploadAttachment(ctx, sessionID, att.Name, att.MimeType, data)
			})
			if err != nil {
				return err
			}
			asked = true
			_, err = cl.AgentSessionSend(ctx, sessionID, fence, messageID, text, paths)
			return err
		}, func(sess *chatpane.SessionState, err error) {
			if asked {
				sess.SendReplied(err)
				return
			}
			sess.SendFailed("Message not sent: " + chatReason(err))
		})
	}
	cb.OnPickFiles = func(id string) {
		a.pickChatFiles(func() *chatpane.SessionState { return a.chatSession(id) })
	}
	cb.ReadPicture = func(path string) ([]byte, error) { return a.readChatPicture(b.MachineID, path) }
	cb.RenderFork = a.renderBotFork(b)
	cb.RenderBarStart = func(p theme.Palette, enabled func() bool) {
		bots.RenderPermissionPicker(a.Bots, b, enabled, sess.TurnPermissionMode, p, func(mode string) { a.setBotPermission(bot(), mode) }, func() (orcarpc.AgentPermissions, bool) {
			a.rev.Track()
			return a.hostAgentPermissions(bot().MachineID)
		})
	}
	cb.OnRetryKickoff = func(string) {
		cur := bot()
		a.botsDoFor(cur.MachineID, "Trying again", cur.ID, "retry-kickoff", botsCallTimeout, "bots.kickoff.retry", map[string]any{"botId": cur.ID}, nil)
	}
	cb.OnSendRunAgain = func(sessionID, runID string, done func(error)) {
		cur := bot()
		a.botsDoWith(cur.MachineID, "Sending run again", cur.ID, "", botsCallTimeout, "bots.sendRunAgain",
			map[string]any{"botId": cur.ID, "sessionId": sessionID, "runId": runID},
			func(map[string]any) { done(nil) }, func(err error) string { done(err); return "" })
	}
	cb.ResolveSender = func(address string) chatpane.SenderInfo {
		return a.resolveChatSender(bot().MachineID, address, pal)
	}
	cb.OpenSender = func(address, botID, chatID string) {
		a.openChatSender(bot().MachineID, address, botID, chatID)
	}
	cb.LoadBotRequestOutcome = func(botID, messageID string, done func(orcarpc.BotRequestOutcomeResult, error)) {
		a.loadBotRequestOutcomeOn(bot().MachineID, botID, messageID, done)
	}
	cb.OnAcceptBotOffer = func(offer orcarpc.ChatBotCreateOffer, done func()) {
		a.acceptBotCreateOffer(bot().MachineID, offer, done)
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
		if ask := a.Bots.Asks[b.ID]; ask != "" {
			delete(a.Bots.Asks, b.ID)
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
	a.openBotFileOr(b, file, line, col, nil)
}

// openBotFileOr opens a file of the bot's machine beside its chat: one of the bot's folder, or any
// other by its absolute path. A file the editor cannot show goes to other, unless that is nil.
func (a *App) openBotFileOr(b bots.Bot, file string, line, col int, other func()) {
	position := func(doc *editorpane.DocState) {
		if line >= 0 {
			doc.GoTo(line, col)
		}
	}
	if b.WorkspaceID == "" || (a.Client() == nil && a.ConnectMachine == nil) {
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
		ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
		defer cancel()
		cl, err := a.botClientFor(ctx, b.MachineID)
		var doc *editorpane.DocState
		if err == nil {
			doc = a.loadEditorDoc(cl, b.WorkspaceID, file)
			if other != nil && unviewable(doc) {
				a.postUI(other)
				return
			}
			a.mu.Lock()
			if a.editorMachines == nil {
				a.editorMachines = make(map[*editorpane.DocState]string)
			}
			a.editorMachines[doc] = b.MachineID
			a.mu.Unlock()
		}
		a.postUI(func() {
			if seq != a.botsMeta.editorSeq || a.Bots.SelectedID != b.ID || a.Bots.GroupID != "" || a.Bots.Page != "" {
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

// saveBotMemory saves MEMORY.md atomically through bots.memory.save so headings, blank lines, and
// dates are preserved verbatim, the history records a single owner change, and turn ends never
// revert lines the owner deleted.
func (a *App) saveBotMemory(b bots.Bot, d *editorpane.DocState) {
	saved := d.FileText()
	if saved == a.botsMeta.memOrig {
		return
	}
	go func() {
		if err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.memory.save", map[string]any{"botId": b.ID, "content": saved}, nil); err != nil {
			a.PostToast("Saving MEMORY.md failed: " + err.Error())
			return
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
	if a.Client() != nil || a.ConnectMachine != nil {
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
		if d := a.Bots.NewBot; d != nil && d.OnTakeOver != nil && !a.isActiveMachine(d.TakeOverMachine) {
			return inventory{chat: a.chatInventory(a.cachedBotClient(d.TakeOverMachine))}
		}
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
