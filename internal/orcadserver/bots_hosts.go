package orcadserver

// Bots on paired computers (phase 8).
//
// Contract note (GOrca's local-first adaptation of Orca's bot hosts):
//
//   - Host id shape: "local" names the computer this record lives on. A paired computer is named
//     by its saved environment/machine id (a non-empty token of letters, digits, '.', '_', ':' or
//     '-', at most 128 chars, never a slash or NUL). Old bot records without a hostId read as
//     "local". Groups are hosted by one computer, so a group record's hostId is "local" there;
//     bots on other computers are listed in the group's remoteMembers, keyed by environmentId.
//   - Routing: a bot's bots.* call is routed by the desktop to the machine client that owns the
//     bot. The server that owns a bot stores it as "local"; the desktop stamps the paired machine
//     id when it aggregates bots from several hosts. `bots.create` accepts a hostId: "local"
//     (default) or a known paired host; unknown/unpaired ids are refused (bots_host_unpaired).
//     A bot's host is fixed once created (a hostId change in bots.update is refused).
//   - Principal scopes: the local owner socket (nil principal) and the local desktop window have
//     full access; a paired mobile client keeps its existing mobile allowlist; a paired desktop
//     ("runtime" scope) may call bots.* only with the "bots-host-access" grant, which the owner
//     turns on with the host access switch on the hosting computer (default deny otherwise).
//     In a group with remote members, paired windows and phones are read-only: only the hosting
//     computer's own window may post, stop or edit remote membership.
//   - Capability handshake: every server answers `bots.host.info` with capability
//     "bots.hosts.v1". Before adding a remote bot to a group (or creating a bot on a remote
//     host), the desktop asks the peer for it. An older peer answers method_not_found, and the
//     caller gets bots_host_update_required: "Update the paired computer to add its bots."
//   - Error codes: bots_host_unpaired, bots_host_update_required, bots_host_unavailable,
//     group_post_from_host, group_remote_roster_local, bots_held_ask_too_large,
//     bots_held_ask_invalid.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	botLocalHostID = "local"
	// BotHostAccessGrant is the paired-device grant that lets a paired desktop manage bots here.
	BotHostAccessGrant = "bots-host-access"
	// botHostCapability is advertised by `bots.host.info`; peers without it are too old to host bots.
	botHostCapability = "bots.hosts.v1"
	botHostIDMaxLen   = 128
)

// botsHostHooks are deterministic test seams (no real network or registry in unit tests).
type botsHostHooks struct {
	paired      func(hostID string) bool
	hostInfo    func(ctx context.Context, hostID string) (botHostInfo, error)
	peerAsk     func(ctx context.Context, hostID string, req botPeerAskRequest) (botPeerAskResponse, error)
	deliverHeld func(ctx context.Context, ask botHeldAsk) error
	// pairedServers lists the saved paired servers and remoteRoster reads one's own bots, for bots.roster allComputers.
	pairedServers func() []orcarpc.SavedRemoteSummary
	remoteRoster  func(ctx context.Context, hostID string, params map[string]any) (json.RawMessage, error)
}

type botHostInfo struct {
	HostID       string   `json:"hostId"`
	Capabilities []string `json:"capabilities"`
	BotsEnabled  bool     `json:"botsEnabled"`
	Computer     string   `json:"computer,omitempty"`
}

// normalizeBotHostID maps an absent hostId to "local" (old records and callers).
func normalizeBotHostID(raw string) string {
	id := strings.TrimSpace(raw)
	if id == "" {
		return botLocalHostID
	}
	return id
}

// botHostOf is a bot record's host id; records made before hosts existed read as local.
func botHostOf(b botRecord) string {
	return normalizeBotHostID(botString(b, "hostId"))
}

// validBotHostID accepts "local" or a plain machine/environment token.
func validBotHostID(id string) bool {
	if id == botLocalHostID {
		return true
	}
	if id == "" || len(id) > botHostIDMaxLen {
		return false
	}
	for _, c := range []byte(id) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.' || c == '_' || c == ':' || c == '-':
		default:
			return false
		}
	}
	return true
}

var (
	errBotHostUnpaired      = botErr("bots_host_unpaired", "That computer is not paired with this one.")
	errBotHostUpdateNeeded  = botErr("bots_host_update_required", "Update the paired computer to add its bots.")
	errBotHostUnavailable   = botErr("bots_host_unavailable", "The paired computer could not be reached.")
	errGroupPostFromHost    = botErr("group_post_from_host", "Post from the computer hosting the group. Phones and paired windows can read a group with bots on other computers, but cannot post to it.")
	errGroupRemoteLocalOnly = botErr("group_remote_roster_local", "To add or remove bots from other computers, use the computer hosting the group.")
)

// botHostPaired reports whether hostID names a computer paired with this runtime.
func (s *runtimeServer) botHostPaired(hostID string) bool {
	hostID = normalizeBotHostID(hostID)
	if hostID == botLocalHostID {
		return true
	}
	if s.botsHostHooks != nil && s.botsHostHooks.paired != nil {
		return s.botsHostHooks.paired(hostID)
	}
	cat, err := orcarpc.ReadSavedRemoteCatalog(s.root)
	if err != nil {
		return false
	}
	for _, sum := range cat.Summaries() {
		if sum.ID == hostID {
			return true
		}
	}
	return false
}

// botsHostInfoFor asks the host for its capability handshake. hostID "local" is this runtime.
func (s *runtimeServer) botsHostInfoFor(ctx context.Context, hostID string) (botHostInfo, error) {
	hostID = normalizeBotHostID(hostID)
	if hostID == botLocalHostID {
		return botHostInfo{
			HostID:       botLocalHostID,
			Capabilities: []string{botHostCapability},
			BotsEnabled:  s.botsEnabled(ctx),
		}, nil
	}
	if s.botsHostHooks != nil && s.botsHostHooks.hostInfo != nil {
		info, err := s.botsHostHooks.hostInfo(ctx, hostID)
		if err != nil {
			return botHostInfo{}, botHostCapabilityError(err)
		}
		return info, nil
	}
	if !s.botHostPaired(hostID) {
		return botHostInfo{}, errBotHostUnpaired
	}
	res, err := s.savedRemoteCall(ctx, hostID, "bots.host.info", map[string]any{})
	if err != nil {
		return botHostInfo{}, botHostCapabilityError(err)
	}
	var info botHostInfo
	if json.Unmarshal(res, &info) != nil {
		return botHostInfo{}, errBotHostUpdateNeeded
	}
	return info, nil
}

// botHostCapabilityError turns a peer's refusal into the clear update message when the peer is an
// older build that does not serve bots, or an unavailable error otherwise.
func botHostCapabilityError(err error) error {
	var rpcErr *orcarpc.RPCError
	if errors.As(err, &rpcErr) {
		switch rpcErr.Code {
		case "method_not_found", "not_supported_yet":
			return errBotHostUpdateNeeded
		}
	}
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "unknown method") {
		return errBotHostUpdateNeeded
	}
	return errBotHostUnavailable
}

// checkBotHostCapability verifies a paired host is known and advertises bot hosting support.
func (s *runtimeServer) checkBotHostCapability(ctx context.Context, hostID string) (botHostInfo, error) {
	hostID = normalizeBotHostID(hostID)
	if hostID == botLocalHostID {
		return s.botsHostInfoFor(ctx, hostID)
	}
	if !s.botHostPaired(hostID) {
		return botHostInfo{}, errBotHostUnpaired
	}
	info, err := s.botsHostInfoFor(ctx, hostID)
	if err != nil {
		return botHostInfo{}, err
	}
	ok := false
	for _, capName := range info.Capabilities {
		if capName == botHostCapability {
			ok = true
			break
		}
	}
	if !ok {
		return botHostInfo{}, errBotHostUpdateNeeded
	}
	return info, nil
}

// resolveBotCreateHost validates the hostId given to bots.create.
func (s *runtimeServer) resolveBotCreateHost(ctx context.Context, raw string) (string, error) {
	id := normalizeBotHostID(raw)
	if !validBotHostID(id) {
		return "", botErr("invalid_argument", "Invalid hostId for a bot")
	}
	if id == botLocalHostID {
		return id, nil
	}
	if !s.botHostPaired(id) {
		return "", errBotHostUnpaired
	}
	info, err := s.botsHostInfoFor(ctx, id)
	if err != nil {
		return "", err
	}
	if len(info.Capabilities) > 0 && !containsFold(info.Capabilities, botHostCapability) {
		return "", errBotHostUpdateNeeded
	}
	return id, nil
}

// botsHostInfoRPC is `bots.host.info`: this computer's bot hosting capability handshake.
func (s *runtimeServer) botsHostInfoRPC(ctx context.Context) (any, error) {
	return botHostInfo{
		HostID:       botLocalHostID,
		Capabilities: []string{botHostCapability},
		BotsEnabled:  s.botsEnabled(ctx),
	}, nil
}

// botCallerIsHostDesktop reports whether the caller is the hosting computer's own owner socket,
// desktop window or CLI, as opposed to a paired window (runtime scope) or phone.
func botCallerIsHostDesktop(ctx context.Context) bool {
	p, _ := ctx.Value(rpcPrincipalKey{}).(*paired.Principal)
	return p == nil || fromDesktopApp(ctx)
}

// botCallerIsLocalWindow reports whether the caller is this computer's own window (the only place
// allowed to add or remove remote group members). Phones and paired windows are refused.
func botCallerIsLocalWindow(ctx context.Context) bool {
	p, _ := ctx.Value(rpcPrincipalKey{}).(*paired.Principal)
	if p == nil {
		return true
	}
	return p.Scope == "desktop" || fromDesktopApp(ctx)
}

// savedRemoteCall dials a saved paired host over its own client (default transport, no test seam).
func (s *runtimeServer) savedRemoteCall(ctx context.Context, hostID, method string, params any) (json.RawMessage, error) {
	cat, err := orcarpc.ReadSavedRemoteCatalog(s.root)
	if err != nil {
		return nil, errBotHostUnavailable
	}
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cl, err := cat.Connect(callCtx, hostID, orcarpc.ConnectOptions{})
	if err != nil {
		return nil, errBotHostUnavailable
	}
	defer cl.Close()
	var raw json.RawMessage
	if err := cl.Call(callCtx, method, params, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}
