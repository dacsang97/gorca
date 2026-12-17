package orcadserver

import (
	"context"
	"strings"
	"sync"
)

// botInboundAllowed is the frozen inbound access gate signature shared by every connector
// (Slack, Telegram, Discord, Linear, GitHub, Lark, webhooks). It implements the who-can-ask policy:
//   - the bot's owner is always allowed (personID empty, "owner"/"me"/"self", or a context marked
//     with withBotInboundOwner);
//   - a person whose id appears on the bot record's `members` for that connector, or in the
//     bot_access_grants table, is allowed;
//   - anyone else is refused and a waiting owner decision (ConnectorAccessRequest) is recorded
//     once until it expires, with ownerNote telling the connector what to say (private on Slack,
//     public on GitHub/Linear is worded by the connector caller from the return value).
//
// Because Phase 1 froze the signature without a server argument, connectors that have a server
// handle should call (*runtimeServer).botInboundAllowed or pass withBotAccessServer(ctx, s);
// the free function resolves the runtime server from context first, then from the package
// registry populated by runtimeServer creation (including test servers).
func botInboundAllowed(ctx context.Context, botID, connector, personID string) (allowed bool, ownerNote string) {
	if s := botAccessServerFromContext(ctx); s != nil {
		return s.botInboundAllowed(ctx, botID, connector, personID)
	}
	for _, s := range registeredBotAccessServers() {
		if s.botRecordExists(ctx, botID) {
			return s.botInboundAllowed(ctx, botID, connector, personID)
		}
	}
	return false, ""
}

// ---------- context helpers ----------

type botAccessServerKey struct{}
type botInboundOwnerKey struct{}

// withBotAccessServer carries the runtime server to botInboundAllowed for connectors that call the
// free function outside a runtimeServer method.
func withBotAccessServer(ctx context.Context, s *runtimeServer) context.Context {
	if s == nil {
		return ctx
	}
	return context.WithValue(ctx, botAccessServerKey{}, s)
}

func botAccessServerFromContext(ctx context.Context) *runtimeServer {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(botAccessServerKey{}).(*runtimeServer)
	return s
}

// withBotInboundOwner marks the request as coming from the owner's own account when the connector
// already established that (for example an event from the owner's GitHub login).
func withBotInboundOwner(ctx context.Context) context.Context {
	return context.WithValue(ctx, botInboundOwnerKey{}, true)
}

func botInboundOwnerFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(botInboundOwnerKey{}).(bool)
	return v
}

// ---------- server registry ----------

var (
	botAccessServerMu    sync.RWMutex
	botAccessServerOrder []*runtimeServer
)

// registerBotAccessServer remembers a runtime server so the package-level gate can find its
// profile and bots.db. Called from botsRoot and RunWithOptions; bounded to the last few servers.
func registerBotAccessServer(s *runtimeServer) {
	if s == nil {
		return
	}
	botAccessServerMu.Lock()
	defer botAccessServerMu.Unlock()
	for i, existing := range botAccessServerOrder {
		if existing == s {
			// Move to the front (most recently used).
			copy(botAccessServerOrder[1:i+1], botAccessServerOrder[0:i])
			botAccessServerOrder[0] = s
			return
		}
	}
	botAccessServerOrder = append([]*runtimeServer{s}, botAccessServerOrder...)
	if len(botAccessServerOrder) > 16 {
		botAccessServerOrder = botAccessServerOrder[:16]
	}
}

func registeredBotAccessServers() []*runtimeServer {
	botAccessServerMu.RLock()
	defer botAccessServerMu.RUnlock()
	return append([]*runtimeServer(nil), botAccessServerOrder...)
}

func (s *runtimeServer) botRecordExists(ctx context.Context, botID string) bool {
	if s == nil || strings.TrimSpace(botID) == "" {
		return false
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return false
	}
	_, b := findBot(bots, botID)
	return b != nil
}

// ---------- policy ----------

const botAccessRequestTTLMillis = 24 * 60 * 60 * 1000

const botAccessOwnerNote = "Ask the owner to add you to Who can ask for this bot. The owner can grant you access in GOrca."

// isBotOwnerPerson recognizes the owner sentinel ids connectors pass when they established that
// the asker is the owner (or have no person id for a direct owner action).
func isBotOwnerPerson(personID string) bool {
	switch strings.ToLower(strings.TrimSpace(personID)) {
	case "", "owner", "me", "self":
		return true
	}
	return false
}

func botMemberMatches(member map[string]any, connector, personID string) bool {
	if member == nil {
		return false
	}
	id, _ := member["id"].(string)
	if id == "" || !strings.EqualFold(strings.TrimSpace(id), strings.TrimSpace(personID)) {
		return false
	}
	source, _ := member["source"].(string)
	if source == "" || strings.EqualFold(strings.TrimSpace(source), strings.TrimSpace(connector)) {
		return true
	}
	return false
}

func botRecordMemberAllowed(b botRecord, connector, personID string) bool {
	members, _ := b["members"].([]any)
	for _, raw := range members {
		if m, ok := raw.(map[string]any); ok && botMemberMatches(m, connector, personID) {
			return true
		}
	}
	return false
}

// botInboundAllowed is the server-bound form of the frozen gate. Connectors with a runtime server
// should prefer this (or the free function with withBotAccessServer) to avoid relying on the
// package registry.
func (s *runtimeServer) botInboundAllowed(ctx context.Context, botID, connector, personID string) (allowed bool, ownerNote string) {
	botID = strings.TrimSpace(botID)
	connector = strings.ToLower(strings.TrimSpace(connector))
	personID = strings.TrimSpace(personID)
	if s == nil || botID == "" || connector == "" {
		return false, ""
	}
	if botInboundOwnerFromContext(ctx) || isBotOwnerPerson(personID) {
		return true, ""
	}
	// A missing bot must not record an access request for an id that does not exist.
	bots, err := s.readBots(ctx)
	if err != nil {
		return false, botAccessOwnerNote
	}
	_, b := findBot(bots, botID)
	if b == nil {
		return false, ""
	}
	if botRecordMemberAllowed(b, connector, personID) {
		return true, ""
	}
	if db, dbErr := s.botItemsDB(); dbErr == nil {
		var one int
		if qErr := db.QueryRowContext(ctx, `SELECT 1 FROM bot_access_grants WHERE bot_id = ? AND lower(connector) = lower(?) AND person_id = ? LIMIT 1`, botID, connector, personID).Scan(&one); qErr == nil && one == 1 {
			return true, ""
		}
	}
	// Not allowed: make sure a waiting request exists for the owner to decide, once until expiry.
	s.recordBotAccessRequest(ctx, botID, connector, personID)
	return false, botAccessOwnerNote
}

func (s *runtimeServer) recordBotAccessRequest(ctx context.Context, botID, source, personID string) {
	db, err := s.botItemsDB()
	if err != nil {
		return
	}
	now := nowMillis()
	var existing string
	if err := db.QueryRowContext(ctx, `SELECT request_id FROM bot_access_requests WHERE bot_id = ? AND source = ? AND requester_id = ? AND status = 'waiting' AND expires_at > ? ORDER BY created_at DESC LIMIT 1`, botID, source, personID, now).Scan(&existing); err == nil && existing != "" {
		return
	}
	reqID := newBotStateID("areq_")
	_, _ = db.ExecContext(ctx, `INSERT INTO bot_access_requests(
		request_id, bot_id, source, workspace_id, workspace_name,
		requester_id, requester_name, requester_handle, requester_detail, requester_avatar_url,
		status, created_at, expires_at, token
	) VALUES(?, ?, ?, '', '', ?, ?, ?, '', '', 'waiting', ?, ?, ?)`,
		reqID, botID, source, personID, personID, personID, now, now+botAccessRequestTTLMillis, newBotStateToken())
}
