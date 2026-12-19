package orcadserver

// bots.* RPC. Built methods speak Orca's shapes (src/shared/rpc-contract/bots-*.ts). The methods
// Orca Mobile's Bots screens call but GOrca does not build yet keep a stub: read methods answer an
// empty result of the right shape, write methods refuse with not_supported_yet. The
// gorcaBotsEnabled setting (off by default) gates every write with bots_disabled.

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func emptyReadStub(shape map[string]any) func() map[string]any {
	return func() map[string]any {
		out := make(map[string]any, len(shape))
		for k, v := range shape {
			switch v.(type) {
			case []any:
				out[k] = []any{}
			case map[string]any:
				out[k] = map[string]any{}
			default:
				out[k] = v
			}
		}
		return out
	}
}

// botsMobileReadStubs: read methods Orca Mobile calls, with their empty results until each lands.
// List from research.md §9; P1's phone check confirms it.
var botsMobileReadStubs = map[string]func() map[string]any{}

// botsMobileNotFoundReads read one named thing; with nothing built there is nothing to find.
var botsMobileNotFoundReads = map[string]bool{}

// botsMobileWriteStubs: write methods Orca Mobile calls that later phases build. Never {"ok":true}.
var botsMobileWriteStubs = map[string]bool{}

// botsBuiltWrites are the writes P1 implements; they too need the switch on.
var botsBuiltWrites = map[string]bool{
	"bots.create": true, "bots.update": true, "bots.delete": true,
	"bots.import.orca": true, "bots.chat.open": true, "bots.home.restore": true,
	"bots.chat.reset": true, "bots.chats.open": true, "bots.session.start": true,
	"bots.avatar.upload": true,
	// Phase 4: real access, local share, offer and phone access writes.
	"bots.access.decide": true, "bots.access.redeem": true,
	"bots.share.prepare": true, "bots.share.publish": true, "bots.share.review": true, "bots.share.stop": true,
	"bots.offer.answer": true, "bots.offer.reserve": true, "bots.offer.create": true,
	"bots.offer.abandon": true, "bots.offer.settle": true,
	"bots.createOffer": true, "bots.connector.offer": true,
	"bots.shared.phoneProvision": true, "bots.shared.phoneAccept": true, "bots.shared.phoneDecline": true,
	// Phase 5: chat controls and chat list writes.
	"bots.sendRunAgain": true, "bots.kickoff.retry": true, "bots.takeOver": true,
	"bots.chats.seen": true,
}

func errBotsDisabled() *orcarpc.RPCError {
	return rpcError("bots_disabled", "Bots are off in GOrca. Turn them on with the gorcaBotsEnabled setting.")
}

func errNotSupportedYet(method string) *orcarpc.RPCError {
	return rpcError("not_supported_yet", method+" is not supported in GOrca yet.")
}

func botsRPCError(err error) *orcarpc.RPCError {
	switch {
	case errors.Is(err, errBotsStoreUnavailable):
		return rpcError("migration_required", "Complete profile migration before using bots")
	case errors.Is(err, errBotHomeOutsideRoot), errors.Is(err, errBotHomeSymlink), errors.Is(err, errBotFolderNotOwned):
		return rpcError(err.Error(), "The bot's home folder is not one GOrca may write")
	}
	var rpcErr *botRPCErr
	if errors.As(err, &rpcErr) {
		return rpcError(rpcErr.code, rpcErr.msg)
	}
	return rpcError("runtime_error", err.Error())
}

type botRPCErr struct{ code, msg string }

func (e *botRPCErr) Error() string { return e.code + ": " + e.msg }

func botErr(code, msg string) error { return &botRPCErr{code: code, msg: msg} }

func (s *runtimeServer) dispatchBotsDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	m := req.Method
	switch m {
	case "bots.host.info":
		out, err := s.botsHostInfoRPC(ctx)
		return wrapBots(out, err)
	case "bots.remote.ask":
		out, err := s.botsRemoteAskRPC(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.heldAsks":
		if !botCallerIsHostDesktop(ctx) {
			return nil, rpcError("forbidden", "Held asks are visible from the computer hosting the group."), true
		}
		out, err := s.botsHeldAsksRPC(ctx, req.Params)
		return wrapBots(out, err)
	}
	// Methods GOrca does not have are unknown to it, bots on or off.
	if botsRemovedMethod(m) {
		return nil, errBotsMethodNotFound(m), true
	}
	enabled := s.botsEnabled(ctx)
	if botItemMethods[m] {
		if !enabled {
			if m == "bots.items.owner.list" || m == "bots.items.list" {
				return map[string]any{"items": []any{}, "nextCursor": nil}, nil, true
			}
			return nil, errBotsDisabled(), true
		}
		out, rpcErr, _ := s.dispatchBotItems(ctx, m, req.Params)
		return out, rpcErr, true
	}
	if botWorkMethods[m] {
		if !enabled {
			if m == "bots.work.list" {
				return map[string]any{"bot": nil, "work": []any{}}, nil, true
			}
			return nil, errBotsDisabled(), true
		}
		out, rpcErr, _ := s.dispatchBotWork(ctx, m, req.Params)
		return out, rpcErr, true
	}
	if botConnectorMethods[m] {
		if !enabled {
			return nil, errBotsDisabled(), true
		}
		return s.dispatchBotConnectors(ctx, m, req.Params)
	}
	if botsBuiltWrites[m] || botsMobileWriteStubs[m] {
		if !enabled {
			return nil, errBotsDisabled(), true
		}
		if botsMobileWriteStubs[m] {
			return nil, errNotSupportedYet(m), true
		}
	}
	if stub, ok := botsMobileReadStubs[m]; ok {
		return stub(), nil, true
	}
	if botsMobileNotFoundReads[m] {
		return nil, rpcError("not_found", "Not found"), true
	}
	switch m {
	case "bots.list":
		return s.botsList(ctx, enabled)
	case "bots.roster":
		return s.botsRoster(ctx, req.Params)
	case "bots.agentChoices":
		return s.botsAgentChoices(ctx, req.Params)
	case "bots.asks":
		if !enabled {
			return nil, errBotsDisabled(), true
		}
		out, err := s.botsAsks(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.create":
		out, err := s.botsCreate(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.update":
		out, err := s.botsUpdate(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.delete":
		out, err := s.botsDelete(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.import.orca":
		out, err := s.botsImportOrca(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.home.restore":
		out, err := s.botsHomeRestore(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.templates.list":
		return s.botsTemplatesList(), nil, true
	case "bots.skillProjects.scan":
		if !enabled {
			return map[string]any{"projects": []any{}}, nil, true
		}
		out, err := s.botsSkillProjectsScan(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.templates.suggest":
		out, err := s.botsTemplatesSuggest(req.Params)
		return wrapBots(out, err)
	case "bots.avatar.read":
		out, err := s.botsAvatarRead(req.Params)
		return wrapBots(out, err)
	case "bots.avatar.upload":
		if _, err := s.itemOwnerCall(ctx, req.Params); err != nil {
			return wrapBots(nil, err)
		}
		out, err := s.botsAvatarUpload(req.Params)
		return wrapBots(out, err)
	case "bots.chat.open":
		out, err := s.botsChatOpenHome(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.chat.reset":
		out, err := s.botsChatReset(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.session.start":
		out, err := s.botsSessionStart(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.chats.open":
		out, err := s.botsChatsOpen(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.request.outcome":
		if !enabled {
			return nil, errBotsDisabled(), true
		}
		out, err := s.botsRequestOutcome(req.Params)
		return wrapBots(out, err)
	case "bots.groups.create", "bots.groups.list", "bots.groups.read", "bots.groups.send", "bots.groups.stop",
		"bots.groups.newThread", "bots.groups.renameThread", "bots.groups.delete", "bots.groups.update",
		"bots.groups.reorder", "bots.groups.turnRows":
		if !enabled {
			if m == "bots.groups.list" {
				return map[string]any{"groups": []any{}}, nil, true
			}
			return nil, errBotsDisabled(), true
		}
		out, err := s.dispatchBotGroups(ctx, req)
		return wrapBots(out, err)
	case "bots.memory.forget", "bots.memory.edit", "bots.memory.history", "bots.memory.undo",
		"bots.tidyUp.get", "bots.tidyUp.now", "bots.tidyUp.undo":
		if !enabled {
			if m == "bots.memory.history" {
				return map[string]any{"rows": []any{}}, nil, true
			}
			if m == "bots.tidyUp.get" {
				return map[string]any{"tidyUp": nil}, nil, true
			}
			return nil, errBotsDisabled(), true
		}
		var out any
		var err error
		switch m {
		case "bots.memory.forget":
			out, err = s.botsMemoryForget(ctx, req.Params)
		case "bots.memory.edit":
			out, err = s.botsMemoryEdit(ctx, req.Params)
		case "bots.memory.history":
			out, err = s.botsMemoryHistory(ctx, req.Params)
		case "bots.memory.undo":
			out, err = s.botsMemoryUndo(ctx, req.Params)
		case "bots.tidyUp.get":
			out, err = s.botsTidyUpGet(ctx, req.Params)
		case "bots.tidyUp.now":
			out, err = s.botsTidyUpNow(ctx, req.Params)
		case "bots.tidyUp.undo":
			out, err = s.botsTidyUpUndo(ctx, req.Params)
		}
		return wrapBots(out, err)
	case "bots.activity", "bots.suggest", "bots.suggestions.start", "bots.suggestions.dismiss",
		"bots.upNext.seen", "bots.upNext.unseen", "bots.lookAround.lookNow", "bots.lookAround.set":
		if !enabled {
			switch m {
			case "bots.activity":
				return map[string]any{"workers": []any{}, "inProgress": []any{}, "completed": []any{}, "automations": []any{}, "waits": []any{}}, nil, true
			case "bots.upNext.unseen":
				return map[string]any{"unseen": map[string]any{}}, nil, true
			}
			return nil, errBotsDisabled(), true
		}
		var out any
		var err error
		switch m {
		case "bots.activity":
			out, err = s.botsActivity(ctx, req.Params)
		case "bots.suggest":
			out, err = s.botsSuggest(ctx, req.Params)
		case "bots.suggestions.start":
			out, err = s.botsSuggestionAct(ctx, req.Params, "started")
		case "bots.suggestions.dismiss":
			out, err = s.botsSuggestionAct(ctx, req.Params, "dismissed")
		case "bots.upNext.seen":
			out, err = s.botsUpNextSeen(ctx, req.Params)
		case "bots.upNext.unseen":
			out, err = s.botsUpNextUnseen(ctx, req.Params)
		case "bots.lookAround.lookNow":
			out, err = s.botsLookNow(ctx, req.Params)
		case "bots.lookAround.set":
			out, err = s.botsLookAroundSet(ctx, req.Params)
		}
		return wrapBots(out, err)
	case "bots.tools.list", "bots.tools.problems", "bots.tools.cancelProblems", "bots.tools.add", "bots.tools.update",
		"bots.tools.remove", "bots.tools.details", "bots.tools.context", "bots.tools.connect", "bots.tools.finishSignIn",
		"bots.tools.signInStatus", "bots.tools.setHostMcpServers":
		if !enabled {
			return nil, errBotsDisabled(), true
		}
		var out any
		var err error
		switch m {
		case "bots.tools.list":
			out, err = s.botsToolsList(ctx, req.Params)
		case "bots.tools.problems":
			out, err = s.botsToolsProblems(ctx, req.Params)
		case "bots.tools.cancelProblems":
			out = map[string]any{"cancelled": true}
		case "bots.tools.add":
			out, err = s.botsToolsAdd(ctx, req.Params)
		case "bots.tools.update":
			out, err = s.botsToolsUpdate(ctx, req.Params)
		case "bots.tools.remove":
			out, err = s.botsToolsRemove(ctx, req.Params)
		case "bots.tools.details":
			out, err = s.botsToolsDetails(ctx, req.Params)
		case "bots.tools.context":
			out, err = s.botsToolsContext(ctx, req.Params)
		case "bots.tools.connect":
			out, err = s.botsToolsConnect(ctx, req.Params)
		case "bots.tools.finishSignIn":
			out, err = s.botsToolsFinishSignIn(ctx, req.Params)
		case "bots.tools.signInStatus":
			out, err = s.botsToolsSignInStatus(ctx, req.Params)
		case "bots.tools.setHostMcpServers":
			out, err = s.botsToolsSetHostMcpServers(ctx, req.Params)
		}
		return wrapBots(out, err)
	case "bots.import.sources", "bots.import.plan", "bots.import.done", "bots.import.roots":
		if !enabled {
			if m == "bots.import.sources" {
				return map[string]any{"sources": []any{}}, nil, true
			}
			return nil, errBotsDisabled(), true
		}
		var out any
		var err error
		switch m {
		case "bots.import.sources":
			out, err = s.botsImportSources(ctx)
		case "bots.import.plan":
			out, err = s.botsImportPlan(req.Params)
		case "bots.import.done":
			out, err = s.botsImportDone(req.Params)
		case "bots.import.roots":
			out, err = s.botsImportRoots(ctx, req.Params)
		}
		return wrapBots(out, err)
	case "bots.access.list", "bots.access.decide", "bots.access.redeem",
		"bots.share.prepare", "bots.share.publish", "bots.share.review", "bots.share.status", "bots.share.stop", "bots.share.view",
		"bots.offer.abandon", "bots.offer.answer", "bots.offer.create", "bots.offer.lookup",
		"bots.offer.reservation", "bots.offer.reserve", "bots.offer.settle", "bots.offer.list",
		"bots.createOffer", "bots.connector.offer",
		"bots.shared.phoneList", "bots.shared.phoneProvision", "bots.shared.phoneAccept", "bots.shared.phoneDecline":
		if !enabled && m != "bots.access.list" {
			return nil, errBotsDisabled(), true
		}
		var out any
		var err error
		switch m {
		case "bots.access.list":
			out, err = s.botsAccessList(ctx)
		case "bots.access.decide":
			out, err = s.botsAccessDecide(ctx, req.Params)
		case "bots.access.redeem":
			out, err = s.botsAccessRedeem(ctx, req.Params)
		case "bots.share.prepare":
			out, err = s.botsSharePrepare(ctx, req.Params)
		case "bots.share.publish":
			out, err = s.botsSharePublish(ctx, req.Params)
		case "bots.share.review":
			out, err = s.botsShareReview(ctx, req.Params)
		case "bots.share.status":
			out, err = s.botsShareStatus(ctx, req.Params)
		case "bots.share.stop":
			out, err = s.botsShareStop(ctx, req.Params)
		case "bots.share.view":
			out, err = s.botsShareView(ctx, req.Params)
		case "bots.offer.abandon":
			out, err = s.botsOfferAbandon(ctx, req.Params)
		case "bots.offer.answer":
			out, err = s.botsOfferAnswer(ctx, req.Params)
		case "bots.offer.create":
			out, err = s.botsOfferCreate(ctx, req.Params)
		case "bots.offer.lookup":
			out, err = s.botsOfferLookup(ctx, req.Params)
		case "bots.offer.reservation":
			out, err = s.botsOfferReservation(ctx, req.Params)
		case "bots.offer.reserve":
			out, err = s.botsOfferReserve(ctx, req.Params)
		case "bots.offer.settle":
			out, err = s.botsOfferSettle(ctx, req.Params)
		case "bots.offer.list":
			out, err = s.botsOfferList(ctx, req.Params)
		case "bots.createOffer":
			out, err = s.botsCreateOffer(ctx, req.Params)
		case "bots.connector.offer":
			// Phase 4's bot-initiated offer carries the bot chat (callerSessionId/callerToolToken);
			// Phase 3's owner/CLI Connect offer carries botId. Both record an offer without
			// connecting anything.
			if botOfferHasCaller(req.Params) {
				out, err = s.botsConnectorOffer(ctx, req.Params)
			} else {
				out, err = s.connectorOffer(ctx, req.Params)
			}
		case "bots.shared.phoneList":
			out, err = s.botsSharedPhoneList(ctx, req.Params)
		case "bots.shared.phoneProvision":
			out, err = s.botsSharedPhoneProvision(ctx, req.Params)
		case "bots.shared.phoneAccept":
			out, err = s.botsSharedPhoneAnswer(ctx, req.Params, true)
		case "bots.shared.phoneDecline":
			out, err = s.botsSharedPhoneAnswer(ctx, req.Params, false)
		}
		return wrapBots(out, err)
	case "bots.connectors":
		if !enabled {
			return nil, errBotsDisabled(), true
		}
		out, err := s.botsConnectors(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.chats":
		if !enabled {
			return map[string]any{"bot": "", "chats": []any{}}, nil, true
		}
		out, err := s.botsChats(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.chatTree":
		if !enabled {
			return map[string]any{"chats": []any{}, "workspaceChats": map[string]any{}, "people": []any{}}, nil, true
		}
		out, err := s.botsChatTree(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.chats.own":
		if !enabled {
			return map[string]any{"chats": map[string]any{}, "othersWork": map[string]any{}}, nil, true
		}
		out, err := s.botsChatsOwn(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.chats.search":
		if !enabled {
			return map[string]any{"chats": []any{}, "matches": []any{}, "more": 0}, nil, true
		}
		out, err := s.botsChatsSearch(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.chats.unseen":
		if !enabled {
			return map[string]any{"unseen": map[string]any{}}, nil, true
		}
		out, err := s.botsChatsUnseen(ctx)
		return wrapBots(out, err)
	case "bots.chats.seen":
		out, err := s.botsChatsSeen(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.sendRunAgain":
		out, err := s.botsSendRunAgain(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.kickoff.retry":
		out, err := s.botsKickoffRetry(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.takeOver":
		out, err := s.botsTakeOver(ctx, req.Params)
		return wrapBots(out, err)
	}
	// Anything else is not a method GOrca has: never answer ok for a method that did nothing.
	return nil, errBotsMethodNotFound(m), true
}

func wrapBots(out any, err error) (any, *orcarpc.RPCError, bool) {
	if err != nil {
		return nil, botsRPCError(err), true
	}
	return out, nil, true
}

// normalizedBots reads the bots and, under s.botsMu, persists the imported-bot normalization for
// any record whose home is not under the profile's bots root.
func (s *runtimeServer) normalizedBots(ctx context.Context) ([]botRecord, error) {
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	return s.normalizedBotsLocked(ctx)
}

func (s *runtimeServer) normalizedBotsLocked(ctx context.Context) ([]botRecord, error) {
	bots, err := s.readBots(ctx)
	if err != nil {
		return nil, err
	}
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	// A cheap look first, so a list with nothing to normalize never writes.
	folders := foldersOfWorkspace(s.catalog.currentStore().Workspace())
	needs := false
	for _, b := range bots {
		if botNeedsImportNormalization(folders, b, root) && normalizeImportedBot(cloneBot(b)) {
			needs = true
		}
	}
	if !needs {
		return bots, nil
	}
	var out []botRecord
	err = s.mutateBotDomains(ctx, func(d *botDomains) error {
		inTx := foldersOfDomains(d)
		for _, b := range d.Bots {
			if botNeedsImportNormalization(inTx, b, root) {
				normalizeImportedBot(b)
			}
		}
		out = d.Bots
		return nil
	})
	return out, err
}

// botSpecialtyReadMax is how much of SOUL.md a purpose is read from: a list reads every bot's.
const botSpecialtyReadMax = 4 << 10

// botSpecialty is a bot's purpose read from its home's SOUL.md, or nil.
func botSpecialty(ws profile.Workspace, b botRecord, root string) any {
	home, ok := botHomeFromWorkspace(ws, b, root)
	if !ok {
		return nil
	}
	soul, err := readHomeFilePrefix(root, home, "SOUL.md", botSpecialtyReadMax)
	if err != nil {
		return nil
	}
	if sp := soulSpecialty(string(soul)); sp != "" {
		return sp
	}
	return nil
}

// botHomeStatus is "home_missing" for a GOrca bot whose home folder workspace is gone, else "".
func botHomeStatus(folders []botFolder, b botRecord, botsRoot string) string {
	if botMarkerTrusted(folders, b, botsRoot) {
		if _, ok := botHomeIn(folders, b, botsRoot); !ok {
			return "home_missing"
		}
	}
	return ""
}

func cloneBot(b botRecord) botRecord {
	raw, _ := json.Marshal(b)
	var c botRecord
	_ = json.Unmarshal(raw, &c)
	return c
}

func (s *runtimeServer) botsList(ctx context.Context, enabled bool) (any, *orcarpc.RPCError, bool) {
	if !enabled {
		return map[string]any{"bots": []any{}, "roster": []any{}, "botsEnabled": false, "hideBotCreatedWorkspaces": true, "hasDesktop": s.hasDesktop(), "isDesktop": s.isDesktopPeer(ctx)}, nil, true
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, botsRPCError(err), true
	}
	root, _ := s.botsRoot()
	ws := s.catalog.currentStore().Workspace()
	folders := foldersOfWorkspace(ws)
	out := make([]any, len(bots))
	for i, b := range bots {
		b = cloneBot(b)
		if st := botHomeStatus(folders, b, root); st != "" {
			b["status"] = st
		}
		// Records made before paired hosts existed read as local.
		b["hostId"] = botHostOf(b)
		// What the bot is for comes from its SOUL.md, as in Orca.
		b["specialty"] = botSpecialty(ws, b, root)
		if home, ok := botHomeFromWorkspace(ws, b, root); ok {
			b["homePath"] = home
		}
		grants := len(stringList(b["projectSecretGrants"]))
		red := redactSensitiveRPCValue(b)
		if m, ok := red.(map[string]any); ok && grants > 0 {
			m["projectSecretGrantCount"] = grants // the names stay on the host
		}
		out[i] = red
	}
	return map[string]any{"bots": out, "roster": out, "botsEnabled": true, "hideBotCreatedWorkspaces": true, "hasDesktop": s.hasDesktop(), "isDesktop": s.isDesktopPeer(ctx), "globalSettings": s.botGlobalSettings(ctx)}, nil, true
}

// ---------- create / update / delete ----------

type botCreateParams struct {
	Name           string `json:"name"`
	HostID         string `json:"hostId"`
	Agent          string `json:"agent"`
	Purpose        string `json:"purpose"`
	PermissionMode string `json:"permissionMode"`
	TemplateID     string `json:"templateId"`
	FromTemplate   *struct {
		ID     string   `json:"id"`
		Skills []string `json:"skills"`
	} `json:"fromTemplate"`
	Model        string          `json:"model"`
	Effort       string          `json:"effort"`
	Launch       json.RawMessage `json:"launch"`
	Avatar       json.RawMessage `json:"avatar"`
	AvatarColor  json.RawMessage `json:"avatarColor"`
	AvatarOutfit string          `json:"avatarOutfit"`
	Offer        json.RawMessage `json:"offer"`
	FromOffer    json.RawMessage `json:"fromOffer"`
	ImportedFrom json.RawMessage `json:"importedFrom"`
}

func (s *runtimeServer) botsCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botCreateParams
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid bot payload")
	}
	// New bots need the owner: an agent or bot may only propose one (bots.createOffer), never
	// create it directly.
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	if len(p.Offer) > 0 && string(p.Offer) != "false" && string(p.Offer) != "null" {
		return nil, botErr("not_supported_yet", "Bot offers are not supported in GOrca yet")
	}
	// A Create bot card the owner confirmed: owner-only (a bot cannot create another bot), and the
	// proposal fills in whatever the owner's client did not edit.
	fromOfferBotID, fromOfferID := "", ""
	if len(p.FromOffer) > 0 && string(p.FromOffer) != "null" && string(p.FromOffer) != "false" {
		if _, err := s.itemOwnerCall(ctx, raw); err != nil {
			return nil, err
		}
		var fo struct {
			BotID   string `json:"botId"`
			OfferID string `json:"offerId"`
		}
		if json.Unmarshal(p.FromOffer, &fo) != nil || strings.TrimSpace(fo.BotID) == "" || strings.TrimSpace(fo.OfferID) == "" {
			return nil, botErr("invalid_argument", "fromOffer needs botId and offerId")
		}
		row, err := s.loadBotOffer(ctx, fo.BotID, fo.OfferID)
		if err != nil {
			return nil, err
		}
		if row.Kind != "create" || (row.Status != "offered" && row.Status != "reserved") {
			return nil, botErr("not_found", "That bot offer is no longer open")
		}
		var proposal map[string]any
		_ = json.Unmarshal([]byte(row.ProposalJSON), &proposal)
		if strings.TrimSpace(p.Name) == "" {
			if v, _ := proposal["name"].(string); v != "" {
				p.Name = v
			}
		}
		if strings.TrimSpace(p.Purpose) == "" {
			if v, _ := proposal["purpose"].(string); v != "" {
				p.Purpose = v
			}
		}
		if strings.TrimSpace(p.Agent) == "" {
			if v, _ := proposal["agent"].(string); v != "" {
				p.Agent = v
			}
		}
		if strings.TrimSpace(p.HostID) == "" {
			if v, _ := proposal["hostId"].(string); v != "" {
				p.HostID = v
			}
		}
		fromOfferBotID, fromOfferID = fo.BotID, fo.OfferID
	}
	hostID, hostErr := s.resolveBotCreateHost(ctx, p.HostID)
	if hostErr != nil {
		return nil, hostErr
	}
	// A bot made to take over another app's bot (P14): the owner's, and only from a folder the
	// sources found (checked before the bots lock: it reads the bots).
	var from map[string]any
	if len(p.ImportedFrom) > 0 && string(p.ImportedFrom) != "null" {
		if _, err := s.itemOwnerCall(ctx, raw); err != nil {
			return nil, err
		}
		f, err := s.checkImportFrom(ctx, p.ImportedFrom)
		if err != nil {
			return nil, err
		}
		from = f
		if strings.TrimSpace(p.Name) == "" {
			p.Name, _ = f["name"].(string)
		}
	}
	name, err := validateBotName(p.Name)
	if err != nil {
		return nil, botErr("invalid_argument", err.Error())
	}
	agent := strings.TrimSpace(p.Agent)
	if agent == "" && from != nil {
		agent, _ = from["runtimeAgent"].(string)
	}
	if agent == "" {
		agent = botAgents[0]
	}
	if !isBotAgent(agent) {
		return nil, botErr("invalid_argument", "Bots run on "+botAgentsText()+" in GOrca")
	}
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		return nil, err
	}
	name = freeBotName(name, bots)
	if botNameTaken(bots, name, "") {
		return nil, botErr("bot_name_taken", "Another bot is already named "+name)
	}
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	now := nowMillis()
	b := botRecord{
		"id": newBotID(), "name": name, "hostId": hostID, "agent": agent,
		"avatar": nil, "paused": false,
		"notifications": map[string]any{"needsPermission": true, "taskComplete": true, "couldNotFinish": true},
		"members":       []any{}, "slack": nil, "linear": nil, "github": nil,
		"chatSessionId": nil, "firstRun": true, "createdAt": now, "updatedAt": now,
		botHomeOriginKey: "gorca",
	}
	if from != nil {
		b["importedFrom"] = from
	}
	// Global defaults chosen in Settings -> Bots seed a new bot's record.
	if gs := s.botGlobalSettings(ctx); gs != nil {
		if on, ok := gs["defaultLookAround"].(bool); ok && on {
			b["lookAround"] = map[string]any{"on": true, "every": lookAroundDefaultEvery, "weekdaysOnly": true}
		}
		if on, ok := gs["defaultTidyUp"].(bool); ok {
			b["tidyUp"] = map[string]any{"on": on}
		}
		if on, ok := gs["hostMcp"].(bool); ok && on {
			b["hostMcpServers"] = true
		}
	}
	if pm := strings.TrimSpace(p.PermissionMode); pm != "" {
		if !validBotPermissionModeFor(agent, pm) {
			return nil, botErr("invalid_argument", "Permission mode "+pm+" is not available for bot agent "+agent)
		}
		b["permissionMode"] = pm
	}
	model, effort, launch, optErr := botLaunchOptionsFromParams(agent, strings.TrimSpace(p.Model), strings.TrimSpace(p.Effort), p.Launch)
	if optErr != nil {
		return nil, optErr
	}
	if model != "" {
		b["model"] = model
	}
	if effort != "" {
		b["effort"] = effort
	}
	if launch != nil {
		b["launch"] = launch
	}
	if len(p.Avatar) > 0 && string(p.Avatar) != "null" {
		var a any
		if json.Unmarshal(p.Avatar, &a) == nil {
			b["avatar"] = a
		}
	}
	if len(p.AvatarColor) > 0 && string(p.AvatarColor) != "null" {
		var c any
		if json.Unmarshal(p.AvatarColor, &c) == nil {
			b["avatarColor"] = c
		}
	}
	if p.AvatarOutfit != "" {
		b["avatarOutfit"] = p.AvatarOutfit
	}
	var seeded map[string][]byte
	var imported *botImportResult
	if from != nil && from["app"] == botImportAppOrca {
		// An Orca bot's home is copied now, read-only: its soul, memory and skills (secrets left
		// out), like importing an Orca profile's bot. Its settings do not come: a permission mode
		// is the owner's to set here, and what the old bot's first run does is done already.
		src, _ := from["path"].(string)
		got, rErr := readOrcaBotHome(src)
		if rErr != nil {
			if errors.Is(rErr, errBotHomeSymlink) {
				return nil, botErr("bot_home_symlink", "The Orca bot's home is a link; GOrca does not follow it")
			}
			return nil, botErr("not_found", "The Orca bot's home could not be read")
		}
		imported = &got
		seeded = got.Files
		b["firstRun"] = false
	}
	// Built-in template: its kept skills are written into skills/<name>/SKILL.md and its SOUL.md
	// seed records its purpose, abilities and origin. Saved schedules start turned off.
	var template *BotTemplate
	var schedules []Automation
	if p.FromTemplate != nil && strings.TrimSpace(p.FromTemplate.ID) != "" {
		template = botTemplateByID(p.FromTemplate.ID)
	} else if strings.TrimSpace(p.TemplateID) != "" {
		template = botTemplateByID(p.TemplateID)
	}
	if template != nil {
		b["templateId"] = template.ID
		var kept []string
		if p.FromTemplate != nil {
			kept = p.FromTemplate.Skills
		}
		for _, sk := range botTemplateKeptSkills(*template, kept) {
			if data, ok := botTemplateSkillText(sk); ok {
				if seeded == nil {
					seeded = map[string][]byte{}
				}
				seeded["skills/"+sk+"/SKILL.md"] = data
			}
		}
		soul := botTemplateSoul(name, *template, p.Purpose)
		if old := seeded["SOUL.md"]; len(old) > 0 {
			soul += "\n" + string(dropSoulHeading(old))
		}
		next := map[string][]byte{}
		for k, v := range seeded {
			next[k] = v
		}
		next["SOUL.md"] = []byte(soul)
		setup, prepared, err := botTemplateArtifacts(*template, b)
		if err != nil {
			return nil, err
		}
		next[botTemplateSetupFile], schedules = setup, prepared
		seeded = next
	} else if strings.TrimSpace(p.Purpose) != "" {
		// Orca keeps what a bot is for as the first line of its SOUL.md.
		soul := purposeSoul(name, p.Purpose)
		if old := seeded["SOUL.md"]; len(old) > 0 {
			soul += "\n" + string(dropSoulHeading(old))
		}
		next := map[string][]byte{}
		for k, v := range seeded {
			next[k] = v
		}
		next["SOUL.md"] = []byte(soul)
		seeded = next
	}
	if err := s.homeAndSaveBotLocked(ctx, root, b, seeded, schedules, true); err != nil {
		return nil, err
	}
	if len(schedules) > 0 {
		s.emitAutomationsChanged(toChangeSelector(AutomationListItemSelector{Kind: "self"}), "mutation")
	}
	if fromOfferID != "" {
		botID := botString(b, "id")
		if db, dbErr := s.botItemsDB(); dbErr == nil {
			resultJSON, _ := json.Marshal(map[string]any{"state": "created", "botId": botID})
			_, _ = db.ExecContext(ctx, `UPDATE bot_offers SET status = 'created', result_json = ?, created_bot_id = ?, updated_at = ? WHERE offer_id = ? AND bot_id = ?`,
				string(resultJSON), botID, nowMillis(), fromOfferID, fromOfferBotID)
		}
	}
	out := map[string]any{"bot": redactSensitiveRPCValue(b)}
	if fromOfferID != "" {
		out["fromOffer"] = map[string]any{"botId": fromOfferBotID, "offerId": fromOfferID, "created": true}
	}
	if imported != nil {
		copied := make([]string, 0, len(imported.Files))
		for k := range imported.Files {
			copied = append(copied, k)
		}
		sort.Strings(copied)
		skipped := imported.Skipped
		if skipped == nil {
			skipped = []string{}
		}
		if pm := readOrcaBotManifest(botString(from, "path")).PermissionMode; pm != "" {
			// A mode is the new bot's owner's to set (--permission-mode), never the old bot's.
			skipped = append(skipped, "bot.json permissionMode (not copied; set one with --permission-mode)")
		}
		// Skill files beyond SKILL.md (scripts, data) come over as inert files; a skill loads only
		// by its plain name and description, so none of them runs by itself.
		skillFiles := []string{}
		for _, c := range copied {
			if strings.HasPrefix(c, "skills/") && !strings.HasSuffix(c, "/SKILL.md") {
				skillFiles = append(skillFiles, c)
			}
		}
		out["imported"] = map[string]any{"copied": copied, "skipped": skipped, "skillFiles": skillFiles}
	}
	return out, nil
}

// dropSoulHeading removes a soul's leading "# Name" line (the new soul brings its own).
func dropSoulHeading(soul []byte) []byte {
	s := string(soul)
	if strings.HasPrefix(s, "# ") {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			return []byte(strings.TrimLeft(s[i+1:], "\r\n"))
		}
		return nil
	}
	return soul
}

// homeAndSaveBotLocked makes b a new home (removed again if saving fails) and saves the record,
// its folder workspace and the Bots group in one store write. appendRecord adds b; otherwise the
// record with b's id is replaced.
func (s *runtimeServer) homeAndSaveBotLocked(ctx context.Context, root string, b botRecord, seeded map[string][]byte, schedules []Automation, appendRecord bool) error {
	folder, home, err := reserveBotHome(root, botString(b, "name"))
	if err != nil {
		return err
	}
	b["folder"] = folder
	fwID := newBotID()
	b["folderWorkspaceId"] = fwID
	if err := writeBotHome(root, home, b, seeded); err != nil {
		_ = os.RemoveAll(home)
		return err
	}
	err = s.mutateBotDomainsWithSchedules(ctx, schedules, func(d *botDomains) error {
		groupID := ensureBotsProjectGroup(d, root)
		d.FolderWorkspaces = append(d.FolderWorkspaces, map[string]any{
			"id": fwID, "name": b["name"], "folderPath": home, "projectGroupId": groupID,
			"addedAt": nowMillis(), "isArchived": false, "isPinned": false, "sortOrder": 0,
			"executionHostId": "local", "createdBy": "bot",
		})
		if appendRecord {
			d.Bots = append(d.Bots, b)
			return nil
		}
		i, _ := findBot(d.Bots, botString(b, "id"))
		if i < 0 {
			return botErr("not_found", "Bot not found")
		}
		d.Bots[i] = b
		return nil
	})
	if err != nil {
		_ = os.RemoveAll(home)
	}
	return err
}

type botUpdateParams struct {
	BotID   string                     `json:"botId"`
	ID      string                     `json:"id"`
	Updates map[string]json.RawMessage `json:"updates"`
}

var botUpdatableFields = map[string]bool{
	"name": true, "agent": true, "hostId": true, "avatar": true, "avatarColor": true, "avatarOutfit": true,
	"paused": true, "permissionMode": true, "notifications": true, "itemsStale": true,
	"members": true, "githubOutsiders": true, "tidyUp": true, "lookAround": true,
	"purpose": true, "model": true, "effort": true, "launch": true, "cancelledWait": true,
	"memoryAutoUnfold":   true,
	"skillProjectReview": true, "skillProjectUnlink": true,
	"projectId": true, "projectSecretGrants": true,
}

// botOwnerOnlyFields are owner settings, not writable by an agent or worker.
var botOwnerOnlyFields = map[string]bool{
	"members": true, "githubOutsiders": true, "tidyUp": true, "lookAround": true,
	"avatar": true, "avatarColor": true, "avatarOutfit": true,
	"skillProjectReview": true, "skillProjectUnlink": true,
	"projectId": true, "projectSecretGrants": true,
}

func (s *runtimeServer) botsUpdate(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botUpdateParams
	if json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid bot update")
	}
	id := firstNonempty(p.BotID, p.ID)
	if id == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	keys := make([]string, 0, len(p.Updates))
	for k := range p.Updates {
		if !botUpdatableFields[k] {
			return nil, botErr("invalid_argument", "Bots cannot change "+k+" here")
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if botOwnerOnlyFields[k] {
			if _, err := s.itemOwnerCall(ctx, raw); err != nil {
				return nil, err
			}
			break
		}
	}
	if m, ok := p.Updates["members"]; ok {
		// GitHub people by their numeric id (looked up through gh before any lock is taken).
		resolved, err := s.resolveGithubMembers(ctx, m)
		if err != nil {
			return nil, err
		}
		p.Updates["members"] = resolved
	}
	// Runs after botsMu is released: automation edits take the automations lock, which is never
	// taken under botsMu.
	var afterUnlock func()
	defer func() {
		if afterUnlock != nil {
			afterUnlock()
		}
	}()
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		return nil, err
	}
	_, cur := findBot(bots, id)
	if cur == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	next := cloneBot(cur)
	hasPurpose, clearPurpose, purposeText := false, false, ""
	for _, k := range keys {
		var v any
		if json.Unmarshal(p.Updates[k], &v) != nil {
			return nil, botErr("invalid_argument", "Invalid value for "+k)
		}
		switch k {
		case "projectId":
			// The bound project is a registered local project; changing it clears the secret
			// grants unless this same update sets them (Orca's normalizeBotProjectUpdate).
			if v == nil {
				delete(next, "projectId")
			} else {
				pid, _ := v.(string)
				repo, found := namedBotSkillRepo(s.catalog.currentRepos(), strings.TrimSpace(pid))
				if pid == "" || !found || !localBotSkillRepo(repo) {
					return nil, botErr("invalid_argument", "Pick a project registered on this computer")
				}
				next["projectId"] = repo.ID
			}
			if botString(next, "projectId") != botString(cur, "projectId") {
				if _, explicit := p.Updates["projectSecretGrants"]; !explicit {
					delete(next, "projectSecretGrants")
				}
			}
			continue
		case "projectSecretGrants":
			names := stringList(v)
			if v != nil && len(names) > 64 {
				return nil, botErr("invalid_argument", "A bot can be granted at most 64 project secrets")
			}
			if len(names) == 0 {
				delete(next, "projectSecretGrants")
			} else {
				next["projectSecretGrants"] = toAnySliceStrings(names)
			}
			continue
		case "skillProjectReview", "skillProjectUnlink":
			if err := updateBotSkillProjects(ctx, s, next, k, v); err != nil {
				return nil, err
			}
			continue
		case "hostId":
			// A bot stays on the computer it runs on; moving is not supported (matches Orca).
			if normalizeBotHostID(botAnyString(v)) != botHostOf(cur) {
				return nil, botErr("invalid_argument", "A bot stays on the computer that runs it")
			}
			next["hostId"] = botHostOf(cur)
			continue
		case "name":
			name, _ := v.(string)
			name, nErr := validateBotName(name)
			if nErr != nil || name == "" {
				return nil, botErr("invalid_argument", "Missing or invalid bot name")
			}
			if botNameTaken(bots, name, id) {
				return nil, botErr("bot_name_taken", "Another bot is already named "+name)
			}
			v = name
		case "agent":
			if a, _ := v.(string); !isBotAgent(a) {
				return nil, botErr("invalid_argument", "Bots run on "+botAgentsText()+" in GOrca")
			}
		case "permissionMode":
			if pm, _ := v.(string); v != nil {
				// The effective agent may be the one this same update sets (agent sorts before
				// permissionMode); the combined check after the loop catches the other order.
				if !validBotPermissionModeFor(botString(next, "agent"), pm) {
					return nil, botErr("invalid_argument", "Bots run in "+botPermissionModesText()+" permission mode for their agent")
				}
			}
		case "cancelledWait":
			// Host-set: a wait cancelled while still waiting is folded into the never-trimmed
			// cancelledWaits list (Orca's withBotCancelledWait) so its chat card says so after a reload.
			if v == nil {
				continue
			}
			entry, ok := v.(map[string]any)
			if !ok {
				return nil, botErr("invalid_argument", "cancelledWait must be an object with automationId and at")
			}
			aid, _ := entry["automationId"].(string)
			at, okAt := entry["at"].(float64)
			if aid == "" || len(aid) > 512 || !okAt || at <= 0 {
				return nil, botErr("invalid_argument", "cancelledWait must be an object with automationId and at")
			}
			next["cancelledWait"] = v
			continue
		case "model", "effort":
			if v != nil {
				sval, ok := v.(string)
				if !ok || !validBotOption(botString(next, "agent"), k, sval) {
					return nil, botErr("invalid_argument", "Invalid "+k+" for bot agent "+botString(next, "agent"))
				}
			}
		case "launch":
			if v != nil {
				raw, _ := json.Marshal(v)
				lm, le, cleaned, err := botLaunchOptionsFromParams(botString(next, "agent"), "", "", raw)
				if err != nil {
					return nil, err
				}
				v = cleaned
				// Keep the record's effective defaults in step with its launch object; an explicit
				// model/effort in this same update (or one set earlier) wins over the launch seed.
				if _, explicit := p.Updates["model"]; !explicit {
					if lm != "" {
						next["model"] = lm
					} else {
						delete(next, "model")
					}
				}
				if _, explicit := p.Updates["effort"]; !explicit {
					if le != "" {
						next["effort"] = le
					} else {
						delete(next, "effort")
					}
				}
			}
		case "itemsStale":
			// A positive whole number of days, or "never"; null clears it (the default week).
			switch d := v.(type) {
			case nil:
			case string:
				if d != "never" {
					return nil, botErr("invalid_argument", `itemsStale is a number of days or "never"`)
				}
			case float64:
				if d < 1 || d != math.Trunc(d) || d > 36500 {
					return nil, botErr("invalid_argument", `itemsStale is a number of days or "never"`)
				}
			default:
				return nil, botErr("invalid_argument", `itemsStale is a number of days or "never"`)
			}
		case "members", "githubOutsiders":
			if err := checkBotGithubSettings(k, v); err != nil {
				return nil, err
			}
			if k == "members" {
				if err := checkNewMemberSources(cur, v); err != nil {
					return nil, err
				}
			}
		case "lookAround":
			set, err := checkLookAroundSetting(v, lookAroundSettingOf(cur))
			if err != nil {
				return nil, err
			}
			next[k] = set
			continue
		case "tidyUp":
			if err := checkTidyUpSetting(v); err != nil {
				return nil, err
			}
			// Turning it on, or moving its time, stamps when: only slots from then on run.
			if m, ok := v.(map[string]any); ok {
				prev := tidyUpSettingOf(cur)
				now := float64(nowMillis())
				if on, _ := m["on"].(bool); on && !prev.On {
					m["since"] = now
				} else if prev.Since > 0 {
					m["since"] = float64(prev.Since)
				}
				if at, _ := m["at"].(string); at != "" && at != prev.At {
					m["atSince"] = now
				} else if prev.AtSince > 0 {
					m["atSince"] = float64(prev.AtSince)
				}
			}
		case "paused":
			if on, _ := v.(bool); !on && botString(cur, "status") == botStatusImported {
				return nil, botErr("bot_imported_needs_home", "Import this bot's files from Orca before resuming it")
			}
		case "purpose":
			// A bot's purpose is the first paragraph of its SOUL.md, not a record field.
			if v == nil {
				clearPurpose = true
			} else if text, ok := v.(string); ok {
				purposeText = text
			} else {
				return nil, botErr("invalid_argument", "Purpose must be text")
			}
			hasPurpose = true
			continue
		}
		if v == nil {
			delete(next, k)
		} else {
			next[k] = v
		}
	}
	for _, field := range [...]string{"avatar", "avatarColor", "avatarOutfit"} {
		if botString(next, field) != botString(cur, field) {
			next["avatarRevision"] = botAvatarRevision(cur) + 1
			break
		}
	}
	if botString(next, "projectId") == "" {
		delete(next, "projectSecretGrants") // grants only mean something for a bound project
	}
	pm := botString(next, "permissionMode")
	if pm == "" {
		pm = "default"
	}
	if !validBotPermissionModeFor(botString(next, "agent"), pm) {
		return nil, botErr("invalid_argument", "Permission mode "+pm+" is not available for bot agent "+botString(next, "agent"))
	}
	if _, ok := next["model"]; ok {
		if mv, _ := next["model"].(string); mv == "" {
			delete(next, "model")
		} else if !validBotOption(botString(next, "agent"), "model", mv) {
			return nil, botErr("invalid_argument", "Invalid model for bot agent "+botString(next, "agent"))
		}
	}
	if _, ok := next["effort"]; ok {
		if ev, _ := next["effort"].(string); ev == "" {
			delete(next, "effort")
		} else if !validBotOption(botString(next, "agent"), "effort", ev) {
			return nil, botErr("invalid_argument", "Invalid effort for bot agent "+botString(next, "agent"))
		}
	}
	if cw, ok := next["cancelledWait"]; ok {
		delete(next, "cancelledWait")
		if entry, ok := cw.(map[string]any); ok {
			aid, _ := entry["automationId"].(string)
			at, _ := entry["at"].(float64)
			if aid != "" && at > 0 {
				var list []any
				if prev, ok := cur["cancelledWaits"].([]any); ok {
					list = append(list, prev...)
				}
				kept := make([]any, 0, len(list)+1)
				for _, old := range list {
					if em, ok := old.(map[string]any); ok && em["automationId"] == aid {
						continue
					}
					kept = append(kept, old)
				}
				kept = append(kept, map[string]any{"automationId": aid, "at": at})
				next["cancelledWaits"] = kept
			}
		}
	}
	next["updatedAt"] = nowMillis()
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	if hasPurpose {
		if home, ok := botHomeFromWorkspace(s.catalog.currentStore().Workspace(), cur, root); ok {
			soul, readErr := readHomeFile(root, home, "SOUL.md", 1<<20)
			if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
				return nil, readErr
			}
			name := botString(next, "name")
			if clearPurpose {
				soul = []byte(soulWithPurpose(string(soul), name, ""))
			} else {
				soul = []byte(soulWithPurpose(string(soul), name, purposeText))
			}
			if writeErr := writeHomeFile(root, home, "SOUL.md", soul, false); writeErr != nil {
				return nil, writeErr
			}
		}
	}
	// The record first: it is what every later read goes by. The home's generated files follow it
	// and are rewritten from the record on the next write if this one fails.
	err = s.mutateBotDomains(ctx, func(d *botDomains) error {
		i, _ := findBot(d.Bots, id)
		if i < 0 {
			return botErr("not_found", "Bot not found")
		}
		d.Bots[i] = next
		if fw := folderWorkspaceByID(d, botString(next, "folderWorkspaceId")); fw != nil {
			fw["name"] = next["name"]
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if home, ok := botHomeFromWorkspace(s.catalog.currentStore().Workspace(), next, root); ok {
		if err := writeBotHome(root, home, next, nil); err != nil {
			return nil, err
		}
	}
	if paused, _ := next["paused"].(bool); !paused && s.orchestration != nil {
		s.orchestration.kickDelivery() // mail held while the bot was paused goes now
	}
	if agent := botString(next, "agent"); agent != botString(cur, "agent") {
		// The automations that follow the bot run on its new agent.
		afterUnlock = func() { s.syncBotAutomationsAgent(context.WithoutCancel(ctx), id, agent) }
	}
	return map[string]any{"bot": redactSensitiveRPCValue(next)}, nil
}

type botDeleteParams struct {
	BotID        string `json:"botId"`
	ID           string `json:"id"`
	DeleteFolder bool   `json:"deleteFolder"`
}

func (s *runtimeServer) botsDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botDeleteParams
	if json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid bot delete")
	}
	id := firstNonempty(p.BotID, p.ID)
	if id == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	var afterUnlock func() // after botsMu is released, as in botsUpdate
	defer func() {
		if afterUnlock != nil {
			afterUnlock()
		}
	}()
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		return nil, err
	}
	_, b := findBot(bots, id)
	if b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	home, hasHome := botHomeFromWorkspace(s.catalog.currentStore().Workspace(), b, root)
	if p.DeleteFolder && hasHome {
		// Refuse before changing anything when the folder is not this bot's to remove.
		if err := checkBotHomeRemovable(root, home, id); err != nil {
			return nil, err
		}
	}
	err = s.mutateBotDomains(ctx, func(d *botDomains) error {
		i, cur := findBot(d.Bots, id)
		if i < 0 {
			return nil
		}
		if hasHome {
			removeFolderWorkspace(d, botString(cur, "folderWorkspaceId"))
		}
		d.Bots = append(d.Bots[:i], d.Bots[i+1:]...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Its automations go with it.
	afterUnlock = func() {
		s.removeBotAutomations(context.WithoutCancel(ctx), id)
		// Its tools and their sign-ins too.
		s.dropBotTools(context.WithoutCancel(ctx), id)
		s.botToolsState().cancelFlows(id, "")
	}
	// The record is gone first, so a failed removal leaves a stray folder, never a bot without one.
	if p.DeleteFolder && hasHome {
		if err := removeBotHome(root, home, id); err != nil {
			return map[string]any{"deleted": true, "folderRemoved": false}, nil
		}
		return map[string]any{"deleted": true, "folderRemoved": true}, nil
	}
	return map[string]any{"deleted": true}, nil
}

// ---------- chat open (P1: imported bots only) and Orca import ----------

type botIDParams struct {
	BotID string `json:"botId"`
	ID    string `json:"id"`
	Bot   string `json:"bot"`
}

func (s *runtimeServer) botByParams(ctx context.Context, raw json.RawMessage) (botRecord, error) {
	var p botIDParams
	_ = json.Unmarshal(raw, &p)
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, err
	}
	want := firstNonempty(p.BotID, p.ID, p.Bot)
	if want == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	for _, b := range bots {
		if botString(b, "id") == want || strings.EqualFold(botString(b, "name"), want) {
			return b, nil
		}
	}
	return nil, botErr("not_found", "Bot not found")
}

// botsImportOrca copies an imported bot's soul, memory and skills from its Orca home into a new
// GOrca home. It only reads under Orca's folder. The bot stays paused until its owner resumes it.
func (s *runtimeServer) botsImportOrca(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botIDParams
	_ = json.Unmarshal(raw, &p)
	id := firstNonempty(p.BotID, p.ID)
	if id == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		return nil, err
	}
	_, cur := findBot(bots, id)
	if cur == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	if botString(cur, "status") != botStatusImported {
		return nil, botErr("invalid_argument", "This bot already has a GOrca home")
	}
	folder := botString(cur, "importedFolder")
	orcaRoot := s.orcaBotsRoot()
	if folder == "" || orcaRoot == "" || folder != botFolderSlug(folder) {
		return nil, botErr("not_found", "No Orca home is known for this bot")
	}
	src := filepath.Join(orcaRoot, folder)
	got, err := readOrcaBotHome(src)
	if err != nil {
		if errors.Is(err, errBotHomeSymlink) {
			return nil, botErr("bot_home_symlink", "The bot's Orca home is a link; GOrca does not follow it")
		}
		return nil, botErr("not_found", "The bot's Orca home could not be read")
	}
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	next := cloneBot(cur)
	delete(next, "status")
	next[botHomeOriginKey] = "gorca"
	next["paused"] = true
	next["updatedAt"] = nowMillis()
	if !isBotAgent(botString(next, "agent")) {
		next["agent"] = botAgents[0]
	}
	if err := s.homeAndSaveBotLocked(ctx, root, next, got.Files, nil, false); err != nil {
		return nil, err
	}
	skipped := got.Skipped
	if skipped == nil {
		skipped = []string{}
	}
	copied := make([]string, 0, len(got.Files))
	for k := range got.Files {
		copied = append(copied, k)
	}
	sort.Strings(copied)
	return map[string]any{"bot": redactSensitiveRPCValue(next), "copied": copied, "skipped": skipped}, nil
}

func checkBotHomeRemovable(botsRoot, home, botID string) error {
	r, err := openBotHomeRoot(botsRoot, home)
	if err != nil {
		return err
	}
	defer r.Close()
	return assertRootOwnedBy(r, botID, true)
}

// removeBotHome deletes a home only when it sits directly in the bots root, is not a link, and
// its bot.json exists and names this bot. The removal goes through the bots root's os.Root.
func removeBotHome(botsRoot, home, botID string) error {
	r, err := openBotHomeRoot(botsRoot, home)
	if err != nil {
		return err
	}
	ownErr := assertRootOwnedBy(r, botID, true)
	_ = r.Close()
	if ownErr != nil {
		return ownErr
	}
	br, err := os.OpenRoot(botsRoot)
	if err != nil {
		return err
	}
	defer br.Close()
	return rootErr(br.RemoveAll(filepath.Base(home)))
}

// botsHomeRestore gives a GOrca bot whose folder workspace is gone its home back: the folder
// <bots root>/<folder> when it is still there and this bot's, else a new home. Nothing else on
// the record changes (its chats and ids stay).
func (s *runtimeServer) botsHomeRestore(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botIDParams
	_ = json.Unmarshal(raw, &p)
	id := firstNonempty(p.BotID, p.ID)
	if id == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		return nil, err
	}
	_, cur := findBot(bots, id)
	if cur == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	if botHomeStatus(foldersOfWorkspace(s.catalog.currentStore().Workspace()), cur, root) == "" {
		return nil, botErr("invalid_argument", "This bot's home is not missing")
	}
	next := cloneBot(cur)
	next["updatedAt"] = nowMillis()
	folder := botString(cur, "folder")
	home := filepath.Join(root, folder)
	if folder != "" && folder == botFolderSlug(folder) && checkBotHomeRemovable(root, home, id) == nil {
		fwID := newBotID()
		next["folderWorkspaceId"] = fwID
		if err := writeBotHome(root, home, next, nil); err != nil {
			return nil, err
		}
		err = s.mutateBotDomains(ctx, func(d *botDomains) error {
			groupID := ensureBotsProjectGroup(d, root)
			d.FolderWorkspaces = append(d.FolderWorkspaces, map[string]any{
				"id": fwID, "name": next["name"], "folderPath": home, "projectGroupId": groupID,
				"addedAt": nowMillis(), "isArchived": false, "isPinned": false, "sortOrder": 0,
				"executionHostId": "local", "createdBy": "bot",
			})
			i, _ := findBot(d.Bots, id)
			if i < 0 {
				return botErr("not_found", "Bot not found")
			}
			d.Bots[i] = next
			return nil
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"bot": redactSensitiveRPCValue(next), "restored": "existing"}, nil
	}
	if err := s.homeAndSaveBotLocked(ctx, root, next, nil, nil, false); err != nil {
		return nil, err
	}
	return map[string]any{"bot": redactSensitiveRPCValue(next), "restored": "new"}, nil
}

// botAnyString reads a JSON string value from an already-decoded update field, else "".
func botAnyString(v any) string {
	s, _ := v.(string)
	return s
}
