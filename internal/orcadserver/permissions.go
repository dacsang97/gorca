package orcadserver

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// methodPermission mirrors upstream `rpc-method-permission.ts` (`RpcMethodPermission`).
type methodPermission string

const (
	permPublic         methodPermission = ""
	permWorkspace      methodPermission = "workspace"
	permDesktopControl methodPermission = "desktop-control"
	permAccountsAdmin  methodPermission = "accounts-admin"
	permSettingsWrite  methodPermission = "settings-write"
	permSkillsAdmin    methodPermission = "skills-admin"
	permPairingAdmin   methodPermission = "pairing-admin"
	permHostAdmin      methodPermission = "host-admin"
	permDeviceSelf     methodPermission = "device-self"
)

var runtimePairedStandardPerms = map[methodPermission]bool{
	permWorkspace:     true,
	permSettingsWrite: true,
	permAccountsAdmin: true,
	permSkillsAdmin:   true,
	permHostAdmin:     true,
	permDeviceSelf:    true,
}

// extensionPermissionTable covers Gorca-specific RPC methods: names the pinned Orca reference
// catalog (tests/e2e/testdata/orcad-reference.json / catalog_methods_gen.go) does not know.
// A GOrca-only bots.* method is registered here with its permission (and in isMobileAllowedMethod
// when phones may call it); dispatchBotsDomain must handle every bots.* entry. Tested by
// TestEveryExtensionBotsMethodIsDispatched.
var extensionPermissionTable = map[string]methodPermission{
	"rpc.readStagedReply":   permPublic,
	"files.renameNoClobber": permWorkspace,

	// GOrca-only bots RPCs (implemented in bots_rpc.go and the bots domain dispatchers).
	"bots.home.restore":          permWorkspace,
	"bots.import.orca":           permWorkspace,
	"bots.import.roots":          permWorkspace,
	"bots.groups.turnRows":       permWorkspace,
	"bots.items.owner.reassign":  permWorkspace,
	"bots.templates.list":        permWorkspace,
	"bots.offer.list":            permWorkspace,
	"bots.shared.phoneList":      permWorkspace,
	"bots.shared.phoneProvision": permWorkspace,
	"bots.shared.phoneAccept":    permWorkspace,
	"bots.shared.phoneDecline":   permWorkspace,
	// Phase 8: paired hosts, remote groups and held asks.
	"bots.host.info":            permWorkspace,
	"bots.remote.ask":           permWorkspace,
	"bots.heldAsks":             permWorkspace,
	"pairing.setBotsHostAccess": permPairingAdmin,

	// Connector methods outside the pinned catalog (bots.telegram/discord/lark/google-local).
	"bots.connector.setEnabled":            permWorkspace,
	"bots.connector.remove":                permWorkspace,
	"bots.linear.connect":                  permWorkspace,
	"bots.discord.connectToken":            permWorkspace,
	"bots.telegram.state":                  permWorkspace,
	"bots.telegram.connectToken":           permWorkspace,
	"bots.telegram.startPairing":           permWorkspace,
	"bots.telegram.pollPairing":            permWorkspace,
	"bots.telegram.cancelPairing":          permWorkspace,
	"bots.telegram.claimState":             permWorkspace,
	"bots.telegram.clearWebhookAndConnect": permWorkspace,
	"bots.telegram.checkPrivacy":           permWorkspace,
	"bots.telegram.people":                 permWorkspace,
	"bots.telegram.exportDiagnostics":      permWorkspace,
	"bots.telegram.disconnect":             permWorkspace,
	"bots.telegram.retry":                  permWorkspace,
	"bots.discord.state":                   permWorkspace,
	"bots.discord.guilds":                  permWorkspace,
	"bots.discord.install":                 permWorkspace,
	"bots.discord.join":                    permWorkspace,
	"bots.discord.disconnect":              permWorkspace,
	"bots.discord.people":                  permWorkspace,
	"bots.discord.setDefaultBot":           permWorkspace,
	"bots.discord.unlink":                  permWorkspace,

	// `orca debug` reads logs and runtime state of this computer. Paired
	// desktops may call it while Developer Mode is on; phones never may.
	"gorca.debug.status":   permHostAdmin,
	"gorca.debug.listLogs": permHostAdmin,
	"gorca.debug.readLog":  permHostAdmin,
	"gorca.debug.rpc":      permHostAdmin,

	// Profile migration & cutover rollback are strictly owner-only
	"profile.discoverRoots":   permPairingAdmin,
	"profile.previewImport":   permPairingAdmin,
	"profile.quitSourceOrca":  permPairingAdmin,
	"profile.runImport":       permPairingAdmin,
	"profile.startFresh":      permPairingAdmin,
	"profile.rollbackCutover": permPairingAdmin,
	"profile.list":            permWorkspace,
	"profile.setActive":       permPairingAdmin,
	"remotes.list":            permHostAdmin,

	// Compatibility desktop-control aliases
	"desktop.controlStatus": permDesktopControl,
	"desktop.getBounds":     permDesktopControl,
	"desktop.click":         permDesktopControl,
	"desktop.keypress":      permDesktopControl,
}

func permissionForMethod(method string) methodPermission {
	if p, ok := extensionPermissionTable[method]; ok {
		return p
	}
	if meta, ok := baselineRPCCatalog[method]; ok {
		return meta.Permission
	}
	return permWorkspace
}

// isMobileAllowedMethod is the explicit mobile allowlist for methods outside the pinned Orca
// catalog. Catalogued methods use their MobileAllow bit; GOrca-only bots.* methods that phones may
// call (registered in extensionPermissionTable) must be listed in the switch below.
func isMobileAllowedMethod(method string) bool {
	switch method {
	case "agentSession.subscribeAvailability", "rpc.readStagedReply", "ui.setWorkspaceNotificationMuted":
		return true
	case "bots.linear.connect", "bots.discord.connectToken",
		"bots.telegram.state", "bots.telegram.connectToken", "bots.telegram.startPairing", "bots.telegram.pollPairing",
		"bots.telegram.cancelPairing", "bots.telegram.claimState", "bots.telegram.clearWebhookAndConnect",
		"bots.telegram.checkPrivacy", "bots.telegram.people", "bots.telegram.exportDiagnostics",
		"bots.telegram.disconnect", "bots.telegram.retry", "bots.discord.state", "bots.discord.guilds",
		"bots.discord.install", "bots.discord.join", "bots.discord.disconnect", "bots.discord.people",
		"bots.discord.setDefaultBot", "bots.discord.unlink", "bots.shared.phoneList",
		"bots.shared.phoneProvision", "bots.shared.phoneAccept", "bots.shared.phoneDecline":
		return true
	}
	if meta, ok := baselineRPCCatalog[method]; ok {
		return meta.MobileAllow
	}
	return false
}

// authorizeCallerForMethod enforces upstream `denyRpcMethodForCaller` (`rpc-caller-scope.ts`).
// A nil `principal` indicates the verified local owner Unix/Named Pipe socket (`kind: 'owner'`).
func authorizeCallerForMethod(principal *paired.Principal, method string) *orcarpc.RPCError {
	if principal == nil {
		return nil
	}
	if method == "profile.startFresh" || method == "profile.quitSourceOrca" || method == "orcad.control.stop" || strings.HasPrefix(method, "gorca.agentHooks.") || strings.HasPrefix(method, "gorca.orchestrationSkill.") || strings.HasPrefix(method, "gorca.tailnet.") || strings.HasPrefix(method, "gorca.developer.") {
		return rpcError("forbidden", fmt.Sprintf("Method '%s' is restricted to the local owner socket", method))
	}
	perm := permissionForMethod(method)
	if principal.Scope == "mobile" {
		if !isMobileAllowedMethod(method) {
			return rpcError("forbidden", fmt.Sprintf("Method '%s' is not available to mobile clients", method))
		}
		if principal.Delegated && perm == permPairingAdmin {
			return rpcError("forbidden", fmt.Sprintf("Method '%s' is not available to a phone connected through a paired desktop", method))
		}
		return nil
	}
	// Bots live on a paired computer only when its owner turned on bot access for that peer.
	// Every bots.* method is gated for paired desktops; default deny without the grant.
	if principal.Scope != "desktop" && strings.HasPrefix(method, "bots.") && !principal.HasGrant(BotHostAccessGrant) {
		return rpcError("forbidden", fmt.Sprintf("Method '%s' needs the '%s' permission, which this paired computer was not granted when it paired.", method, BotHostAccessGrant))
	}
	if perm == permPublic {
		return nil
	}
	if !runtimePairedStandardPerms[perm] && !principal.HasGrant(string(perm)) {
		return rpcError("forbidden", fmt.Sprintf("Method '%s' needs the '%s' permission, which this paired client was not granted when it paired.", method, perm))
	}
	return nil
}
