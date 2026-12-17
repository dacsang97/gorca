package orcadserver

// Phase 4 state kept beside the existing bots.db tables: who may ask a bot (grants and waiting
// access requests), local share links and published versions, and bot offers (create proposals and
// the local-first remote-offer state machine). All tables are additive; older bots keep their
// owner-only default.
//
// Orca payload shapes this store backs (src/shared/connector-bot-access-contract.ts,
// src/shared/rpc-contract/bots-share-params.ts, bot-remote-offer-params.ts):
//   - ConnectorAccessRequest: requestId, botId, source, workspaceId, workspaceName,
//     requester{id,name,handle,detail,avatarUrl?}, createdAt, expiresAt.
//   - BotOwnedShare: id, url, packageId, name, createdAt, canonical, pinnedVersionId?,
//     displayName?, pinnedPublishedAt?, pinnedDigest?.
//   - BotShareCandidate: candidateId, botDigest, blocked, bot{purpose,setupNote?,tools,schedules,
//     eventSuggestions}, leftOut, notIncluded, available, automationIds, flags.
//   - BotRemoteOfferReservation: offer{botId,offerId}, destinationInstallationId,
//     sourceInstallationId, attemptId, digest.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

const botsPhase4Migration = `CREATE TABLE IF NOT EXISTS bot_access_grants (
	bot_id TEXT NOT NULL,
	connector TEXT NOT NULL,
	person_id TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	workspace_id TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	PRIMARY KEY (bot_id, connector, person_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_access_grants_bot ON bot_access_grants(bot_id, connector);
CREATE TABLE IF NOT EXISTS bot_access_requests (
	request_id TEXT PRIMARY KEY,
	bot_id TEXT NOT NULL,
	source TEXT NOT NULL,
	workspace_id TEXT NOT NULL DEFAULT '',
	workspace_name TEXT NOT NULL DEFAULT '',
	requester_id TEXT NOT NULL,
	requester_name TEXT NOT NULL DEFAULT '',
	requester_handle TEXT NOT NULL DEFAULT '',
	requester_detail TEXT NOT NULL DEFAULT '',
	requester_avatar_url TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'waiting' CHECK(status IN ('waiting','granted','declined')),
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	decided_at INTEGER,
	decided_by TEXT,
	token TEXT NOT NULL,
	redeemed_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_bot_access_requests_bot ON bot_access_requests(bot_id, status, created_at);
CREATE INDEX IF NOT EXISTS idx_bot_access_requests_token ON bot_access_requests(token);
CREATE TABLE IF NOT EXISTS bot_share_candidates (
	candidate_id TEXT PRIMARY KEY,
	bot_id TEXT NOT NULL,
	summary_json TEXT NOT NULL,
	content_json TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_bot_share_candidates_bot ON bot_share_candidates(bot_id, created_at DESC);
CREATE TABLE IF NOT EXISTS bot_shares (
	share_id TEXT PRIMARY KEY,
	bot_id TEXT NOT NULL,
	name TEXT NOT NULL,
	package_id TEXT NOT NULL,
	version_id TEXT,
	artifact_path TEXT,
	digest TEXT,
	setup_note TEXT,
	display_name TEXT,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	stopped_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_bot_shares_bot ON bot_shares(bot_id, stopped_at, created_at DESC);
CREATE TABLE IF NOT EXISTS bot_share_versions (
	share_id TEXT NOT NULL,
	version_id TEXT NOT NULL,
	digest TEXT NOT NULL,
	artifact_path TEXT NOT NULL,
	candidate_id TEXT,
	published_at INTEGER NOT NULL,
	PRIMARY KEY (share_id, version_id)
);
CREATE TABLE IF NOT EXISTS bot_share_phone (
	phone_id TEXT PRIMARY KEY,
	share_id TEXT NOT NULL,
	device_public_key TEXT NOT NULL,
	seal_key TEXT NOT NULL,
	credential_hash TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	renewed_at INTEGER
);
CREATE TABLE IF NOT EXISTS bot_share_responses (
	share_id TEXT PRIMARY KEY,
	response TEXT NOT NULL CHECK(response IN ('accepted','declined')),
	answered_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS bot_offers (
	offer_id TEXT PRIMARY KEY,
	bot_id TEXT NOT NULL,
	kind TEXT NOT NULL DEFAULT 'create' CHECK(kind IN ('create','connector')),
	status TEXT NOT NULL DEFAULT 'offered' CHECK(status IN ('offered','reserved','created','settled','abandoned','dismissed')),
	proposal_json TEXT NOT NULL,
	reservation_json TEXT,
	result_json TEXT,
	created_bot_id TEXT,
	answer_text TEXT,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_bot_offers_bot ON bot_offers(bot_id, status, created_at DESC);
CREATE TABLE IF NOT EXISTS bot_offer_answers (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	bot_id TEXT NOT NULL,
	card_id TEXT NOT NULL,
	dismissed INTEGER NOT NULL DEFAULT 0,
	sent_json TEXT,
	at INTEGER NOT NULL
);`

// newBotStateID makes a URL-safe, lowercase id safe to use in RPC names and file paths.
func newBotStateID(prefix string) string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return prefix + fmt.Sprintf("%d", nowMillis())
	}
	return prefix + hex.EncodeToString(b)
}

// newBotStateToken returns Orca's AccessRequest token shape: 32 random bytes, base64url, 43 chars.
func newBotStateToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
