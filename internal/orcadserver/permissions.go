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

// extensionPermissionTable covers Gorca-specific RPC methods.
var extensionPermissionTable = map[string]methodPermission{
	"webhooks.cloudTargets":                   permHostAdmin,
	"webhooks.cloudDeliver":                   permHostAdmin,
	"bots.templates.list":                     permWorkspace,
	"bots.items.owner.commentWithAttachments": permWorkspace,
	"bots.asks":                               permWorkspace,
	"bots.set":                                permWorkspace,
	"bots.memory.save":                        permWorkspace,
	"rpc.readStagedReply":                     permPublic,
	"files.renameNoClobber":                   permWorkspace,

	// The Discord bot token is given by the owner's desktop only: the other bots.discord.* methods
	// are in the pinned catalog as accounts-admin.
	"bots.discord.connectToken": permAccountsAdmin,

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

func rpcMetadata(method string) (baselineRPCMeta, bool) {
	if meta, ok := referenceRPCDelta[method]; ok {
		return meta, true
	}
	meta, ok := baselineRPCCatalog[method]
	return meta, ok
}

func permissionForMethod(method string) methodPermission {
	if p, ok := extensionPermissionTable[method]; ok {
		return p
	}
	if meta, ok := rpcMetadata(method); ok {
		return meta.Permission
	}
	return permWorkspace
}

func isMobileAllowedMethod(method string) bool {
	switch method {
	case "agentSession.subscribeAvailability", "rpc.readStagedReply", "ui.setWorkspaceNotificationMuted", "bots.items.owner.mark", "bots.items.owner.commentWithAttachments":
		return true
	}
	if meta, ok := rpcMetadata(method); ok {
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
	if perm == permPublic {
		return nil
	}
	if !runtimePairedStandardPerms[perm] && !principal.HasGrant(string(perm)) {
		return rpcError("forbidden", fmt.Sprintf("Method '%s' needs the '%s' permission, which this paired client was not granted when it paired.", method, perm))
	}
	return nil
}
