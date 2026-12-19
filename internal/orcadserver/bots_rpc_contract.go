package orcadserver

// The bots.* contract Orca's CLI, Orca Mobile and 1s-cli read (src/main/runtime/rpc/methods/bots*.ts):
// the roster with its chats and paired servers, the agent choices a New bot offers, a bot's asks,
// and which methods GOrca does not have. Everything here is built from the store and the live chat
// sessions; nothing is a canned answer.

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// botsRemovedPrefixes name the methods GOrca does not have: connectors it no longer offers
// (only Discord, GitHub and webhooks remain) and Orca-cloud features with nothing to back them.
// They answer method_not_found, as any method GOrca does not know does.
var botsRemovedPrefixes = []string{
	"bots.telegram.", "bots.lark.", "bots.slack.", "bots.linear.", "bots.composio.", "bots.googleSetup.",
	"bots.imessage.", "bots.links.", "bots.teamShares.", "bots.avatar.slackIcon.", "google.",
}

// botsRemovedMethods are single methods in that set whose prefix is shared with kept ones.
// bots.chats.adoptContinuedHome adopts a /clear continuation chat; GOrca chats have none.
var botsRemovedMethods = map[string]bool{
	"bots.chats.adoptContinuedHome": true,
}

func botsRemovedMethod(method string) bool {
	if botsRemovedMethods[method] {
		return true
	}
	for _, p := range botsRemovedPrefixes {
		if strings.HasPrefix(method, p) {
			return true
		}
	}
	return false
}

func errBotsMethodNotFound(method string) *orcarpc.RPCError {
	return rpcError("method_not_found", "Unknown method: "+method)
}

// ---------- bots.roster ----------

type botRosterParams struct {
	CallerToolToken string `json:"callerToolToken"`
	AllComputers    bool   `json:"allComputers"`
	WithoutChats    bool   `json:"withoutChats"`
}

// botLinkedPlaces is where a bot's kept connectors are linked, by the names Orca keeps for them.
func botLinkedPlaces(b botRecord) []any {
	linked := []any{}
	if b["github"] != nil {
		linked = append(linked, "GitHub")
	}
	for _, sv := range botListOf(b, "discordServers") {
		if name := firstNonempty(mapString(sv, "guildName"), mapString(sv, "guildId")); name != "" {
			linked = append(linked, "Discord "+name)
		}
	}
	return linked
}

// botChatsSummaries is each bot's chats that take mail (Home and side chats, not a retired Home
// Chat, a group member's chat or a look-around run), and the asking chat's title on its own bot.
func (s *runtimeServer) botChatsSummaries(callerSession string) map[string]map[string]any {
	out := map[string]map[string]any{}
	m := s.agentSessions
	if m == nil {
		return out
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for sid, rec := range m.sessions {
		st := rec.Bot
		if st == nil || st.Retired || st.GroupID != "" || st.LookAround {
			continue
		}
		sum := out[st.BotID]
		if sum == nil {
			sum = map[string]any{"count": 0, "home": false}
			out[st.BotID] = sum
		}
		sum["count"] = sum["count"].(int) + 1
		if st.Home {
			sum["home"] = true
		}
		if sid == callerSession {
			var title any
			if strings.TrimSpace(rec.Title) != "" {
				title = rec.Title
			}
			sum["current"] = map[string]any{"home": st.Home, "title": title}
		}
	}
	return out
}

func rpcCallerIsPaired(ctx context.Context) bool {
	p, _ := ctx.Value(rpcPrincipalKey{}).(*paired.Principal)
	return p != nil
}

func (s *runtimeServer) botsRoster(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError, bool) {
	var p botRosterParams
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid bots.roster parameters"), true
	}
	if !s.botsEnabled(ctx) {
		return map[string]any{"bots": []any{}}, nil, true
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, botsRPCError(err), true
	}
	callerBot, callerSession := s.botOfCallerToken(p.CallerToolToken)
	var chats map[string]map[string]any
	if !p.WithoutChats {
		chats = s.botChatsSummaries(callerSession)
	}
	root, _ := s.botsRoot()
	ws := s.catalog.currentStore().Workspace()
	folders := foldersOfWorkspace(ws)
	own := make([]any, 0, len(bots))
	for _, b := range bots {
		id := botString(b, "id")
		paused, _ := b["paused"].(bool)
		entry := map[string]any{
			"id": id, "name": b["name"], "agent": b["agent"], "paused": paused,
			"linked": botLinkedPlaces(b), "specialty": botSpecialty(ws, b, root),
		}
		// Orca lists a bot on this computer with no host; 1s-cli and Orca's own CLI read a hostId
		// as "another computer's bot".
		if host := botHostOf(b); host != botLocalHostID {
			entry["hostId"] = host
		}
		if botString(b, "status") == botStatusImported {
			entry["status"] = botStatusImported
		} else if st := botHomeStatus(folders, b, root); st != "" {
			entry["status"] = st
		}
		if home, ok := botHomeFromWorkspace(ws, b, root); ok {
			entry["homePath"] = home
		}
		if id != "" && id == callerBot {
			entry["self"] = true
		}
		if chats != nil {
			sum := chats[id]
			if sum == nil {
				sum = map[string]any{"count": 0, "home": false}
			}
			entry["chats"] = sum
		}
		own = append(own, entry)
	}
	out := map[string]any{"bots": own}
	// A paired client reads each server itself, so only this computer's own callers fan out.
	if p.AllComputers && !rpcCallerIsPaired(ctx) {
		remote, unreachable := s.pairedBotRosters(ctx)
		out["bots"] = append(own, remote...)
		out["unreachable"] = unreachable
	}
	return out, nil, true
}

const botRosterReadTimeout = 4 * time.Second

var botServerSelectorOK = regexp.MustCompile("^[^`'\\\\\\p{Cc}\\p{Zl}\\p{Zp}]+$")

// pairedBotRosters reads each paired server's own bots in parallel. A server that cannot be read
// in time is named in unreachable instead.
func (s *runtimeServer) pairedBotRosters(ctx context.Context) ([]any, []any) {
	servers := s.botPairedServers()
	type answer struct {
		bots        []any
		unreachable bool
	}
	answers := make([]answer, len(servers))
	var wg sync.WaitGroup
	for i, sv := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			selector := sv.ID
			shared := false
			for _, other := range servers {
				if other.ID != sv.ID && other.Name == sv.Name {
					shared = true
				}
			}
			if !shared && botServerSelectorOK.MatchString(sv.Name) && strings.TrimSpace(sv.Name) == sv.Name {
				selector = sv.Name
			}
			readCtx, cancel := context.WithTimeout(ctx, botRosterReadTimeout)
			defer cancel()
			raw, err := s.botRemoteRoster(readCtx, sv.ID)
			if err != nil || sv.Unavailable != "" {
				answers[i].unreachable = true
				return
			}
			var read struct {
				Bots []map[string]any `json:"bots"`
			}
			if json.Unmarshal(raw, &read) != nil {
				answers[i].unreachable = true
				return
			}
			for _, rb := range read.Bots {
				if botString(rb, "id") == "" || botString(rb, "name") == "" || botString(rb, "agent") == "" {
					continue
				}
				paused, _ := rb["paused"].(bool)
				linked, _ := rb["linked"].([]any)
				if linked == nil {
					linked = []any{}
				}
				answers[i].bots = append(answers[i].bots, map[string]any{
					"id": rb["id"], "name": rb["name"], "agent": rb["agent"], "paused": paused,
					"specialty": rb["specialty"], "linked": linked,
					"server": map[string]any{"name": sv.Name, "on": selector},
				})
			}
		}()
	}
	wg.Wait()
	bots, unreachable := []any{}, []any{}
	for i, a := range answers {
		if a.unreachable {
			unreachable = append(unreachable, map[string]any{"name": servers[i].Name})
			continue
		}
		bots = append(bots, a.bots...)
	}
	return bots, unreachable
}

func (s *runtimeServer) botPairedServers() []orcarpc.SavedRemoteSummary {
	if s.botsHostHooks != nil && s.botsHostHooks.pairedServers != nil {
		return s.botsHostHooks.pairedServers()
	}
	cat, err := orcarpc.ReadSavedRemoteCatalog(s.root)
	if err != nil {
		return nil
	}
	return cat.Summaries()
}

// botRemoteRoster asks a paired server for its own bots, without chats and without it asking anyone.
func (s *runtimeServer) botRemoteRoster(ctx context.Context, hostID string) (json.RawMessage, error) {
	params := map[string]any{"withoutChats": true}
	if s.botsHostHooks != nil && s.botsHostHooks.remoteRoster != nil {
		return s.botsHostHooks.remoteRoster(ctx, hostID, params)
	}
	return s.savedRemoteCall(ctx, hostID, "bots.roster", params)
}

// ---------- bots.agentChoices ----------

// botAgentInstalled is whether the agent's program is on this computer (an override, a custom
// command in settings, or the PATH), as the agent menu detects it.
func (s *runtimeServer) botAgentInstalled(agent string) bool {
	m := s.agentSessions
	if m == nil {
		m = &agentSessionManager{server: s}
	}
	_, ok := m.resolveAgentBinary(agent)
	return ok
}

func (s *runtimeServer) botsAgentChoices(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError, bool) {
	var p struct {
		ProposedName *string `json:"proposedName"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid bots.agentChoices parameters"), true
	}
	enabled := s.botsEnabled(ctx)
	var offer map[string]any
	nameTaken := false
	if p.ProposedName != nil {
		want := strings.ToLower(strings.TrimSpace(*p.ProposedName))
		if bots, err := s.normalizedBots(ctx); err == nil {
			for _, b := range bots {
				if strings.ToLower(botString(b, "name")) == want {
					nameTaken = true
				}
			}
		}
		// GOrca keeps no Orca account, so the card never waits on one.
		offer = map[string]any{"botsEnabled": enabled, "nameTaken": nameTaken, "accountReady": true}
	}
	agents := []string{}
	unavailable := map[string]any{}
	for _, a := range botAgents {
		if s.botAgentInstalled(a) {
			agents = append(agents, a)
		} else {
			unavailable[a] = "not-installed"
		}
	}
	if offer != nil && (!enabled || nameTaken) {
		return map[string]any{"agents": []string{}, "offer": offer}, nil, true
	}
	choices := make([]map[string]any, 0, len(agents))
	permissionModes := make(map[string]any, len(agents))
	for _, a := range agents {
		choices = append(choices, map[string]any{"agent": a})
		permissionModes[a] = botPermissionModesFor(a)
	}
	var defaultAgent any
	if len(agents) > 0 {
		defaultAgent = agents[0]
	}
	out := map[string]any{
		"agents":          agents,
		"defaultAgent":    defaultAgent,
		"newChatAgents":   choices,
		"permissionModes": permissionModes,
		"unavailable":     unavailable,
	}
	if offer != nil {
		out["offer"] = offer
	}
	return out, nil, true
}

// ---------- bots.asks ----------

const botAsksLimit = 20

type botAskRow struct {
	Question string `json:"question"`
	State    string `json:"state"`
	At       int64  `json:"at"`
	ChatID   string `json:"chatId"`
}

// botsAsks is the calling bot's newest asks across its chats: the questions its agents put to the
// owner, each pending, answered or cancelled. The calling bot is named by its run's tool token;
// there is no way to name another bot's.
func (s *runtimeServer) botsAsks(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotToken        string `json:"botToken"`
		CallerToolToken string `json:"callerToolToken"`
	}
	_ = json.Unmarshal(raw, &p)
	botID, _ := s.botOfCallerToken(firstNonempty(p.CallerToolToken, p.BotToken))
	if botID == "" {
		return nil, botErr("invalid_argument", "Run this from the bot's chat; a bot lists only its own asks.")
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, err
	}
	name := ""
	for _, b := range bots {
		if botString(b, "id") == botID {
			name = botString(b, "name")
		}
	}
	asks := []botAskRow{}
	if m := s.agentSessions; m != nil {
		m.mu.Lock()
		for sid, rec := range m.sessions {
			if rec.Bot == nil || rec.Bot.BotID != botID || rec.Bot.LookAround {
				continue
			}
			for _, it := range rec.Items {
				if it == nil || it.Kind != "question" {
					continue
				}
				state := "pending"
				switch it.Resolution {
				case "":
				case "cancelled":
					state = "cancelled"
				default:
					state = "answered"
				}
				q := []rune(strings.TrimSpace(firstNonempty(it.Title, it.Text)))
				if len(q) > 200 {
					q = q[:200]
				}
				asks = append(asks, botAskRow{Question: string(q), State: state, At: rec.UpdatedAt, ChatID: sid})
			}
		}
		m.mu.Unlock()
	}
	sort.SliceStable(asks, func(i, j int) bool { return asks[i].At > asks[j].At })
	if len(asks) > botAsksLimit {
		asks = asks[:botAsksLimit]
	}
	return map[string]any{"bot": name, "asks": asks}, nil
}

// ---------- bots.items.reassign ----------

// itemsReassign is a bot handing one of its own items to another bot: that bot's Home Chat owns it
// from now, and is told. (The owner's reassign is bots.items.owner.reassign.)
func (s *runtimeServer) itemsReassign(ctx context.Context, raw json.RawMessage) (any, error) {
	botID, sid, err := s.itemCallerBot(raw)
	if err != nil {
		return nil, err
	}
	var p struct {
		ownerItemParams
		Note string `json:"note"`
	}
	_ = json.Unmarshal(raw, &p)
	to := strings.TrimSpace(p.To)
	if strings.EqualFold(to, "owner") {
		return nil, botErr("not_supported_yet", "GOrca items belong to a bot; hand it to a bot (bot:<name>)")
	}
	if len(to) > 4 && strings.EqualFold(to[:4], "bot:") {
		to = strings.TrimSpace(to[4:])
	}
	target := s.botIDByName(ctx, to)
	if target == "" {
		return nil, botErr("not_found", "Name an existing bot to hand it to")
	}
	if target != botID {
		bots, err := s.normalizedBots(ctx)
		if err != nil {
			return nil, err
		}
		for _, b := range bots {
			if botString(b, "id") == target {
				if paused, _ := b["paused"].(bool); paused {
					return nil, botErr("invalid_argument", botString(b, "name")+" is paused, so reassigning to it cannot wake it until its owner unpauses it.")
				}
			}
		}
	}
	home, _, err := s.ensureBotHomeChat(ctx, target)
	if err != nil {
		return nil, err
	}
	var uid string
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, p.ref())
		if err != nil {
			return err
		}
		if it.OwnerBotID != botID {
			return botErr("forbidden", "Reassign your own items; ask another bot with a handoff")
		}
		if want, ok := intValue64(p.ExpectedVersion); ok && want != it.Version {
			return botErr("item_version_changed", "Item changed; read it again")
		}
		uid = it.UID
		if _, err := tx.ExecContext(ctx, `UPDATE items SET owner_bot_id = ?, chat_id = ? WHERE uid = ?`, target, home, it.UID); err != nil {
			return err
		}
		it.OwnerBotID, it.ChatID = target, home
		body := map[string]any{"from": botID, "to": target}
		if strings.TrimSpace(p.Note) != "" {
			if err := checkItemText("note", p.Note, itemTextMax); err != nil {
				return err
			}
			body["note"] = p.Note
		}
		_, err = addItemEventTx(ctx, tx, &it, "reassigned", itemActor{Kind: "bot", BotID: botID, SessionID: sid}, body, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.deliverOwedItemMail(ctx)
	return s.itemShowView(ctx, uid, false, 0)
}
