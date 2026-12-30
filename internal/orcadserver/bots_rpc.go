package orcadserver

// bots.* RPC. Built methods speak Orca's shapes (src/shared/rpc-contract/bots-*.ts). The methods
// Orca Mobile's Bots screens call but GOrca does not build yet keep a stub: read methods answer an
// empty result of the right shape, write methods refuse with not_supported_yet. The
// gorcaBotsEnabled setting (on by default) gates every write with bots_disabled.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/bottemplates"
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
var botsMobileReadStubs = map[string]func() map[string]any{
	"bots.slack.state":          emptyReadStub(map[string]any{"connected": false}),
	"bots.github.state":         emptyReadStub(map[string]any{"connected": false, "installations": []any{}}),
	"bots.linear.state":         emptyReadStub(map[string]any{"connected": false, "workspaces": []any{}}),
	"bots.access.list":          emptyReadStub(map[string]any{"ok": true, "value": []any{}}),
	"bots.share.status":         emptyReadStub(map[string]any{"shares": []any{}}),
	"bots.composio.apps":        emptyReadStub(map[string]any{"apps": []any{}}),
	"bots.composio.connections": emptyReadStub(map[string]any{"connections": []any{}}),
	"bots.github.users":         emptyReadStub(map[string]any{"users": []any{}}),
	"bots.linear.members":       emptyReadStub(map[string]any{"members": []any{}}),
	"bots.slack.members":        emptyReadStub(map[string]any{"members": []any{}}),
}

// botsMobileNotFoundReads read one named thing; with nothing built there is nothing to find.
var botsMobileNotFoundReads = map[string]bool{
	"bots.share.view": true,
}

// botsMobileWriteStubs: write methods Orca Mobile calls that later phases build. Never {"ok":true}.
var botsMobileWriteStubs = map[string]bool{
	"bots.connect.start": true, "bots.access.decide": true, "bots.access.redeem": true,
	// Mobile-allowed methods of connectors and features GOrca has not built (or dropped): sign-ins,
	// setup and status reads with no honest empty answer refuse too.
	"bots.connect.cancel": true, "bots.connect.redeem": true, "bots.connect.wait": true,
	"bots.composio.add": true, "bots.composio.app": true, "bots.composio.cancelConnect": true,
	"bots.composio.checkLimit": true, "bots.composio.connect": true, "bots.composio.declineKey": true,
	"bots.composio.disconnect": true, "bots.composio.eventsByHand": true, "bots.composio.eventsStatus": true,
	"bots.composio.key": true, "bots.composio.remove": true, "bots.composio.removeKey": true,
	"bots.composio.setKey": true, "bots.composio.setUpEvents": true, "bots.composio.startSetup": true,
	"bots.composio.status":      true,
	"bots.github.setDefaultBot": true, "bots.github.unlink": true,
	"bots.linear.setDefaultBot": true, "bots.linear.unlink": true,
	"bots.googleSetup.answer": true, "bots.googleSetup.read": true, "bots.googleSetup.start": true,
	"bots.share.prepare": true, "bots.share.publish": true, "bots.share.review": true, "bots.share.stop": true,
	"bots.slack.adoptApp": true, "bots.slack.forgetGrant": true, "bots.slack.handOff": true,
	"bots.slack.remove": true, "bots.slack.saveGrant": true, "bots.slack.setPostAs": true, "bots.slack.setUpApp": true,
	"bots.tools.signIn.cancel": true, "bots.tools.signIn.finish": true,
	"bots.tools.signIn.start": true, "bots.tools.signIn.wait": true,
}

// botsBuiltWrites are the writes P1 implements; they too need the switch on.
var botsBuiltWrites = map[string]bool{
	"bots.avatar.upload": true, "bots.chats.seen": true,
	"bots.takeOver": true, "bots.sendRunAgain": true, "bots.offer.answer": true,
	"bots.offer.reserve": true, "bots.offer.create": true, "bots.offer.abandon": true, "bots.offer.settle": true,
	"bots.create": true, "bots.createOffer": true, "bots.update": true, "bots.set": true, "bots.delete": true,
	"bots.import.orca": true, "bots.import.bundle": true, "bots.export.start": true, "bots.export.read": true, "bots.chat.open": true, "bots.home.restore": true,
	"bots.chat.reset": true, "bots.chats.open": true, "bots.session.start": true,
	"bots.kickoff.retry": true, "bots.memory.save": true,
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
	// Parameterless mobile reads can arrive with a whitespace-only body.
	req.Params = bytes.TrimSpace(req.Params)
	m := req.Method
	enabled := s.botsEnabled(ctx)
	if botItemMethods[m] {
		if !enabled {
			if m == "bots.items.owner.list" || m == "bots.items.list" {
				return map[string]any{"items": []any{}, "nextCursor": nil, "counts": map[string]int{}, "seenEventId": "0"}, nil, true
			}
			return nil, errBotsDisabled(), true
		}
		out, rpcErr, _ := s.dispatchBotItems(ctx, m, req.Params)
		return out, rpcErr, true
	}
	if botDiscordMethods[m] {
		if !enabled {
			return nil, errBotsDisabled(), true
		}
		return s.dispatchBotDiscord(ctx, req)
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
		return s.botsList(ctx, enabled, req.Params)
	case "bots.takeOver":
		return wrapBots(s.botsTakeOver(ctx, req.Params))
	case "bots.sendRunAgain":
		return wrapBots(s.botsSendRunAgain(ctx, req.Params))
	case "bots.offer.lookup", "bots.offer.reservation", "bots.offer.reserve", "bots.offer.create", "bots.offer.answer", "bots.offer.abandon", "bots.offer.settle":
		return wrapBots(s.botsRemoteOffer(ctx, m, req.Params))
	case "bots.roster":
		return s.botsRoster(ctx, enabled)
	case "bots.agentChoices":
		choices := make([]map[string]any, 0, len(botAgents))
		unavailable := map[string]any{}
		var runnable []string
		for _, a := range botAgents {
			choices = append(choices, map[string]any{"agent": a})
			if s.agentSessions == nil {
				runnable = append(runnable, a)
			} else if _, ok := s.agentSessions.resolveAgentBinary(a); ok {
				runnable = append(runnable, a)
			} else {
				unavailable[a] = map[string]any{"reason": "not_installed"}
			}
		}
		agentsList := runnable
		if len(agentsList) == 0 {
			agentsList = append([]string(nil), botAgents...)
		}
		defAgent := s.hostAgentPermissions(ctx).DefaultAgent
		if !slices.Contains(agentsList, defAgent) {
			defAgent = agentsList[0]
		}
		out := map[string]any{
			"agents":        agentsList,
			"defaultAgent":  defAgent,
			"newChatAgents": choices,
			"unavailable":   unavailable,
		}
		var query struct {
			ProposedName string `json:"proposedName"`
		}
		if json.Unmarshal(req.Params, &query) == nil && query.ProposedName != "" {
			bots, err := s.readBots(ctx)
			if err != nil {
				return nil, botsRPCError(err), true
			}
			// Local bot creation in GOrca does not depend on a cloud account.
			out["offer"] = orcarpc.BotOfferReadiness{BotsEnabled: enabled, NameTaken: botNameTaken(bots, query.ProposedName, ""), AccountReady: true}
			for agent := range unavailable {
				unavailable[agent] = "not_installed"
			}
		}
		return out, nil, true
	case "bots.create":
		out, err := s.botsCreate(ctx, req.Params)
		if err == nil {
			if mOut, _ := out.(map[string]any); mOut == nil || mOut["_existingOffer"] != true {
				// A handover supplies the first turn itself, not a second greeting.
				var create struct {
					TakingOver bool `json:"takingOver"`
				}
				_ = json.Unmarshal(req.Params, &create)
				if !create.TakingOver {
					s.kickoffNewBot(out)
				}
			} else {
				delete(mOut, "_existingOffer")
			}
		}
		return wrapBots(out, err)
	case "bots.createOffer":
		out, err := s.botsCreateOffer(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.update":
		out, err := s.botsUpdate(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.set":
		out, err := s.botsSet(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.delete":
		out, err := s.botsDelete(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.import.orca":
		out, err := s.botsImportOrca(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.import.bundle":
		out, err := s.botsImportBundle(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.export.start":
		out, err := s.botsExportStart(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.export.read":
		out, err := s.botsExportRead(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.home.restore":
		out, err := s.botsHomeRestore(ctx, req.Params)
		return wrapBots(out, err)
	case "bots.templates.list", "bots.templates.suggest":
		out, err := localBotTemplates(req.Params, m == "bots.templates.list")
		return wrapBots(out, err)
	case "bots.skillProjects.scan":
		if !enabled {
			return map[string]any{"projects": []any{}}, nil, true
		}
		out, err := s.botsSkillProjectsScan(ctx, req.Params)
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
	case "bots.chat.open":
		out, err := s.botsChatOpenHome(ctx, req.Params)
		if opened, ok := out.(map[string]any); ok && err == nil {
			if id, _ := opened["botId"].(string); id != "" {
				s.retryKickoffOnOpen(id)
			}
		}
		return wrapBots(out, err)
	case "bots.kickoff.retry":
		out, err := s.botsKickoffRetry(ctx, req.Params)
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
	case "bots.memory.forget", "bots.memory.edit", "bots.memory.save", "bots.memory.history", "bots.memory.undo",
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
		case "bots.memory.save":
			out, err = s.botsMemorySave(ctx, req.Params)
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
	case "bots.asks":
		if !enabled {
			return map[string]any{"bot": "", "asks": []any{}}, nil, true
		}
		out, err := s.botsAsks(ctx, req.Params)
		return wrapBots(out, err)
	}
	// Anything else is not built: never answer ok for a method that did nothing.
	if !enabled {
		return nil, errBotsDisabled(), true
	}
	return nil, errNotSupportedYet(m), true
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

func (s *runtimeServer) normalizedBotLocked(ctx context.Context, id string) (botRecord, error) {
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		return nil, err
	}
	_, b := findBot(bots, id)
	if b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	return b, nil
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
			break
		}
	}
	if !needs {
		s.refreshBotSenderCache(bots)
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
	if err == nil {
		s.refreshBotSenderCache(out)
	}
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

func (s *runtimeServer) botsList(ctx context.Context, enabled bool, raw json.RawMessage) (any, *orcarpc.RPCError, bool) {
	isDesktop := s.isDesktopPeer(ctx)
	isOwnerApp := s.isBotPermissionPersonCaller(ctx)
	cleanup := s.botWorkspaceCleanupOn(ctx)
	var bots []botRecord
	if enabled {
		var err error
		bots, err = s.normalizedBots(ctx)
		if err != nil {
			return nil, botsRPCError(err), true
		}
	}
	work := s.readBotWorkSettings(ctx)
	code, questions := work.choices(nil)
	defaults := map[string]string{"codeWork": code, "questions": questions}
	out := make([]any, len(bots))
	result := map[string]any{
		"bots": out, "roster": out, "botsEnabled": enabled, "workspaceCleanup": cleanup, "hideBotCreatedWorkspaces": true, "hasDesktop": s.hasDesktop(), "isDesktop": isDesktop, "isOwnerApp": isOwnerApp,
		"botCodeWork": code, "botQuestions": questions, "botWorkIntro": s.botWorkIntro(ctx, work, bots),
	}
	if !enabled {
		return result, nil, true
	}
	root, _ := s.botsRoot()
	ws := s.catalog.currentStore().Workspace()
	folders := foldersOfWorkspace(ws)
	for i, b := range bots {
		b = cloneBot(b)
		b["effectiveCodeWork"], b["effectiveQuestions"] = work.choices(b)
		b["workChoiceDefaults"] = defaults
		if st := botHomeStatus(folders, b, root); st != "" {
			b["status"] = st
		}
		s.projectLookAround(ctx, b)
		// What the bot is for comes from its SOUL.md, as in Orca.
		b["specialty"] = botSpecialty(ws, b, root)
		redacted := redactSensitiveRPCValue(b)
		if row, ok := redacted.(map[string]any); ok {
			if n := len(stringList(b["projectSecretGrants"])); n > 0 {
				row["projectSecretGrantCount"] = n
			}
		}
		out[i] = redacted
	}
	if err := s.projectBotItemActivity(ctx, out, raw); err != nil {
		return nil, botsRPCError(err), true
	}
	return result, nil, true
}

func (s *runtimeServer) botsRoster(ctx context.Context, enabled bool) (any, *orcarpc.RPCError, bool) {
	if !enabled {
		return map[string]any{"bots": []any{}}, nil, true
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, botsRPCError(err), true
	}
	root, _ := s.botsRoot()
	ws := s.catalog.currentStore().Workspace()
	out := make([]any, 0, len(bots))
	for _, b := range bots {
		paused, _ := b["paused"].(bool)
		entry := map[string]any{
			"id": b["id"], "name": b["name"], "agent": b["agent"], "paused": paused,
			"linked": []any{}, "specialty": nil,
		}
		if l := readBotLaunch(b); !l.empty() {
			entry["launch"] = l.toRecordMap()
		}
		if botString(b, "status") == botStatusImported {
			entry["status"] = botStatusImported
		} else if st := botHomeStatus(foldersOfWorkspace(ws), b, root); st != "" {
			entry["status"] = st
		}
		entry["specialty"] = botSpecialty(ws, b, root)
		out = append(out, entry)
	}
	return map[string]any{"bots": out}, nil, true
}

// ---------- create / update / delete ----------

type botCreateParams struct {
	TemplateID           string               `json:"templateId"`
	OmitSkill            bool                 `json:"omitSkill"`
	Name                 string               `json:"name"`
	Agent                string               `json:"agent"`
	Launch               json.RawMessage      `json:"launch"`
	Purpose              string               `json:"purpose"`
	Seed                 *botProposalSeed     `json:"seed"`
	FromOffer            *orcarpc.BotOfferKey `json:"fromOffer"`
	ProjectID            string               `json:"projectId"`
	PermissionMode       string               `json:"permissionMode"`
	Avatar               json.RawMessage      `json:"avatar"`
	AvatarOutfit         string               `json:"avatarOutfit"`
	AvatarColor          json.RawMessage      `json:"avatarColor"`
	Offer                json.RawMessage      `json:"offer"`
	ImportedFrom         json.RawMessage      `json:"importedFrom"`
	CallerToolToken      string               `json:"callerToolToken"`
	CallerInAgentSession bool                 `json:"callerInAgentSession"`
}

func (s *runtimeServer) botsCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botCreateParams
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid bot payload")
	}
	if len(p.Offer) > 0 && string(p.Offer) != "false" && string(p.Offer) != "null" {
		return s.botsCreateOffer(ctx, raw)
	}
	if strings.TrimSpace(p.CallerToolToken) != "" || p.CallerInAgentSession {
		return nil, botErr("forbidden", "A bot can’t create a bot. Propose one with `gorca bot create --offer`; your owner creates it from the card.")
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
	if orcarpc.ChatAsksNoApprovals(agent) {
		if _, err := s.itemOwnerCall(ctx, raw); err != nil {
			return nil, err
		}
	}
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	p.Name, p.Agent = name, agent
	return s.createBotLocked(ctx, p, from, nil)
}

func (s *runtimeServer) createBotLocked(ctx context.Context, p botCreateParams, from map[string]any, commit *botOfferCommit) (any, error) {
	name, agent := p.Name, p.Agent
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		return nil, err
	}
	if p.FromOffer != nil {
		proposer, existing, already := lookupAcceptedOfferLocked(bots, p.FromOffer)
		if proposer == nil {
			return nil, botErr("invalid_argument", "The bot that proposed this bot is gone.")
		}
		if already {
			if existing == nil {
				return nil, botErr("invalid_argument", "A bot was already created from that card, then deleted.")
			}
			return map[string]any{"bot": redactSensitiveRPCValue(existing), "_existingOffer": true}, nil
		}
	}
	if p.TemplateID == "" && p.Seed != nil && p.Seed.TemplateID != "" {
		p.TemplateID = p.Seed.TemplateID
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
		"id": newBotID(), "name": name, "hostId": "local", "agent": agent,
		"avatar": nil, "paused": false,
		"notifications": map[string]any{"needsPermission": true, "taskComplete": true, "couldNotFinish": true},
		"members":       []any{}, "slack": nil, "linear": nil, "github": nil,
		"chatSessionId": nil, "firstRun": true, "createdAt": now, "updatedAt": now,
		botHomeOriginKey: "gorca",
	}
	if from != nil {
		b["importedFrom"] = from
	}
	if commit != nil && p.ProjectID != "" {
		repo, found := namedBotSkillRepo(s.catalog.currentRepos(), strings.TrimSpace(p.ProjectID))
		if !found || !localBotSkillRepo(repo) {
			return nil, botErr("invalid_argument", "Pick a project registered on this computer")
		}
		b["projectId"] = repo.ID
	}
	if pm := strings.TrimSpace(p.PermissionMode); pm != "" {
		if !validBotPermissionMode(pm) {
			return nil, botErr("invalid_argument", "Bots run in default, acceptEdits, auto or plan permission mode")
		}
		b["permissionMode"] = pm
	}
	if len(p.Launch) > 0 && string(p.Launch) != "null" {
		var rawLaunch any
		if json.Unmarshal(p.Launch, &rawLaunch) != nil {
			return nil, botErr("invalid_argument", "Invalid bot launch payload")
		}
		parsedLaunch, lErr := parseBotLaunchValue(rawLaunch)
		if lErr != nil {
			return nil, lErr
		}
		reconciledLaunch, lErr := reconcileBotLaunchCatalog(s.agentSessions, agent, parsedLaunch, true)
		if lErr != nil {
			return nil, lErr
		}
		writeBotLaunch(b, reconciledLaunch)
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
	var seeded map[string][]byte
	if p.AvatarOutfit != "" {
		b["avatarOutfit"] = p.AvatarOutfit
	}
	if p.TemplateID != "" {
		tmpl := bottemplates.Find(p.TemplateID)
		if tmpl == nil || from != nil {
			return nil, botErr("invalid_argument", "Choose a built-in template or import a bot separately")
		}
		b["templateId"] = tmpl.ID
		if strings.TrimSpace(p.Purpose) == "" {
			p.Purpose = tmpl.Line
		}
		if tmpl.Skill != "" && !p.OmitSkill {
			data, err := tmpl.SkillText()
			if err != nil {
				return nil, err
			}
			seeded = map[string][]byte{"skills/" + tmpl.Skill + "/SKILL.md": data}
		}
	}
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
	if p.Seed != nil && strings.TrimSpace(p.Seed.Purpose) != "" {
		soul := buildProposalSoul(name, *p.Seed)
		if old := seeded["SOUL.md"]; len(old) > 0 {
			soul += "\n" + string(dropSoulHeading(old))
		}
		next := map[string][]byte{}
		for k, v := range seeded {
			next[k] = v
		}
		next["SOUL.md"] = []byte(soul)
		seeded = next
	} else if strings.TrimSpace(p.Purpose) != "" {
		// New identities can span paragraphs. Only the list preview is abbreviated.
		// Imports keep a short introduction before the existing identity.
		soul := purposeSoul(name, p.Purpose)
		if from == nil {
			identity := strings.TrimSpace(p.Purpose)
			if len([]rune(identity)) > 1000 {
				return nil, botErr("invalid_argument", "Bot identity must be at most 1,000 characters")
			}
			soul = "# " + name + "\n\n" + identity + "\n"
		}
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
	if commit != nil {
		b["remoteOfferKickoff"] = true
		r := commit.reservation
		commit.rows[offerDestinationKey(r)] = botOfferDestinationRow{Reservation: r, State: "created", BotID: botString(b, "id"), KickoffPending: true}
	}
	if err := s.homeAndSaveOfferLocked(ctx, root, b, seeded, true, p.FromOffer, commit); err != nil {
		return nil, err
	}
	if refreshed, rErr := s.readBots(ctx); rErr == nil {
		s.refreshBotSenderCache(refreshed)
	}
	out := map[string]any{"bot": redactSensitiveRPCValue(b)}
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
func (s *runtimeServer) homeAndSaveBotLocked(ctx context.Context, root string, b botRecord, seeded map[string][]byte, appendRecord bool) error {
	return s.homeAndSaveOfferLocked(ctx, root, b, seeded, appendRecord, nil, nil)
}

func (s *runtimeServer) homeAndSaveOfferLocked(ctx context.Context, root string, b botRecord, seeded map[string][]byte, appendRecord bool, ref *orcarpc.BotOfferKey, commit *botOfferCommit) error {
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
	err = s.mutateBotDomains(ctx, func(d *botDomains) error {
		if ref != nil {
			proposer, _, accepted := lookupAcceptedOfferLocked(d.Bots, ref)
			if proposer == nil || accepted {
				return botErr("invalid_argument", "This offer is no longer available.")
			}
			recordAcceptedOffer(proposer, strings.TrimSpace(ref.OfferID), botString(b, "id"))
		}
		if commit != nil {
			d.OfferDestinations = commit.rows
		}
		d.addBotWorkspace(root, home, fwID, b)
		if appendRecord {
			d.Bots = append(d.Bots, b)
			return nil
		}
		return d.replaceBot(botString(b, "id"), b)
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
	"name": true, "agent": true, "launch": true, "setupEdit": true, "paused": true, "permissionMode": true,
	"notifications": true, "itemsStale": true,
}

// Changes to identity, access and trusted skill sources require the owner.
var botOwnerOnlyFields = map[string]bool{
	"codeWork": true, "questions": true,
	"members": true, "githubOutsiders": true, "tidyUp": true, "lookAround": true,
	"skillProjectReview": true, "skillProjectUnlink": true, "projectId": true, "projectSecretGrants": true,
	"cancelledWait": true, "avatar": true, "avatarColor": true, "avatarOutfit": true,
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
	var caller struct {
		CallerToolToken      string `json:"callerToolToken"`
		CallerInAgentSession bool   `json:"callerInAgentSession"`
		CallerTerminal       string `json:"callerTerminal"`
	}
	_ = json.Unmarshal(raw, &caller)
	if tok := strings.TrimSpace(caller.CallerToolToken); tok != "" {
		callerBot, _ := s.botOfCallerToken(tok)
		if callerBot == "" || callerBot != id {
			return nil, botErr("forbidden", "A bot updates only its own settings")
		}
	} else if caller.CallerInAgentSession || strings.TrimSpace(caller.CallerTerminal) != "" {
		return nil, botErr("forbidden", "Only the owner or the bot itself can update bot settings")
	}
	keys := make([]string, 0, len(p.Updates))
	for k := range p.Updates {
		if !botUpdatableFields[k] && !botOwnerOnlyFields[k] {
			return nil, botErr("invalid_argument", "Bots cannot change "+k+" here")
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if p.Updates["codeWork"] != nil || p.Updates["questions"] != nil {
		if caller.CallerToolToken != "" {
			_, sid := s.botOfCallerToken(caller.CallerToolToken)
			if !s.activeBotOwnerTurn(sid, id, caller.CallerToolToken) {
				return nil, botErr("forbidden", "Change how you work only while answering your owner")
			}
			for _, key := range keys {
				if key != "codeWork" && key != "questions" {
					return nil, botErr("invalid_argument", "Change work preferences separately")
				}
			}
		} else if err := s.botWorkOwnerCall(ctx, raw); err != nil {
			return nil, err
		}
	} else {
		for _, k := range keys {
			if botOwnerOnlyFields[k] {
				if _, err := s.itemOwnerCall(ctx, raw); err != nil {
					return nil, err
				}
				break
			}
		}
	}
	var agentRaw, modeRaw any
	_, agentGiven := p.Updates["agent"]
	_, modeGiven := p.Updates["permissionMode"]
	if agentGiven && json.Unmarshal(p.Updates["agent"], &agentRaw) != nil || modeGiven && json.Unmarshal(p.Updates["permissionMode"], &modeRaw) != nil {
		return nil, botErr("invalid_argument", "Invalid bot update")
	}
	if agentGiven {
		if a, _ := agentRaw.(string); !isBotAgent(a) {
			return nil, botErr("invalid_argument", "Bots run on "+botAgentsText()+" in GOrca")
		}
	}
	_, hasSetup := p.Updates["setupEdit"]
	_, hasLaunch := p.Updates["launch"]
	// Another permission mode (or switching onto a no-approval agent) is the owner's to pick.
	// Who asks is read before any lock is taken; whether the update really raises/changes the mode is known below.
	var notOwner error
	if modeGiven || agentGiven || hasSetup || hasLaunch {
		notOwner = s.botPermissionOwnerCall(ctx, raw)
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
	launchEdited := false
	if setupRaw, hasSetup := p.Updates["setupEdit"]; hasSetup {
		setupAgent, setupLaunch, setupAgentGiven, sErr := applyBotSetupEdit(s.agentSessions, cur, setupRaw)
		if sErr != nil {
			return nil, sErr
		}
		if setupAgentGiven && !agentGiven {
			agentGiven = true
			agentRaw = setupAgent
		}
		next["agent"] = setupAgent
		writeBotLaunch(next, setupLaunch)
		launchEdited = true
	}
	targetAgent := botString(next, "agent")
	if agentGiven {
		if a, _ := agentRaw.(string); a != "" {
			targetAgent = a
		}
	}
	for _, k := range keys {
		if k == "setupEdit" {
			continue
		}
		var v any
		if json.Unmarshal(p.Updates[k], &v) != nil {
			return nil, botErr("invalid_argument", "Invalid value for "+k)
		}
		switch k {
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
		case "launch":
			parsedLaunch, lErr := parseBotLaunchValue(v)
			if lErr != nil {
				return nil, lErr
			}
			reconciledLaunch, lErr := reconcileBotLaunchCatalog(s.agentSessions, targetAgent, parsedLaunch, true)
			if lErr != nil {
				return nil, lErr
			}
			writeBotLaunch(next, reconciledLaunch)
			launchEdited = true
			continue
		case "permissionMode":
			continue // set with the agent below
		case "codeWork", "questions":
			if v == nil || v == "default" {
				v = nil
			} else if !validBotWorkChoice(k, v) {
				return nil, botErr("invalid_argument", "Invalid value for "+k)
			}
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
			prev, _ := cur["cancelledWaits"].([]any)
			kept := make([]any, 0, len(prev)+1)
			for _, old := range prev {
				if em, ok := old.(map[string]any); ok && em["automationId"] == aid {
					continue
				}
				kept = append(kept, old)
			}
			next["cancelledWaits"] = append(kept, map[string]any{"automationId": aid, "at": at})
			continue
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
			set, err := checkLookAroundSetting(v, s.lookAroundEffective(cur))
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
		}
		if v == nil {
			delete(next, k)
		} else {
			next[k] = v
		}
	}
	if agentGiven || modeGiven {
		change, err := planBotPermissionChange(cur, agentRaw, modeRaw, agentGiven, modeGiven)
		if err != nil {
			return nil, err
		}
		if change.needsOwner() && notOwner != nil {
			return nil, notOwner
		}
		if change.changed() {
			next["agent"] = change.agentTo
			if change.modeTo == "" {
				delete(next, "permissionMode")
			} else {
				next["permissionMode"] = change.modeTo
			}
			next["permissionRevision"] = botPermissionRevision(cur) + 1
		} else if modeGiven {
			if change.modeTo == "" {
				delete(next, "permissionMode")
			} else {
				next["permissionMode"] = change.modeTo
			}
		}
	}
	if botString(next, "agent") != botString(cur, "agent") && !launchEdited {
		delete(next, "launch")
	}
	// Look around follows what the bot's agent can do: it is not turned on for an agent that
	// cannot look, and a bot switched to one stops looking, with the reason as its notice.
	turnedOffWhy := ""
	_, lookGiven := p.Updates["lookAround"]
	if lookGiven || agentGiven {
		wasOn := s.lookAroundEffective(cur).On
		if why := s.lookAgentWhy(botString(next, "agent")); why != "" {
			if set := lookAroundSettingOf(next); set.On {
				if lookGiven && !wasOn {
					return nil, botErr("invalid_argument", why)
				}
				set.On = false
				raw, _ := json.Marshal(set)
				var asMap map[string]any
				_ = json.Unmarshal(raw, &asMap)
				next["lookAround"] = asMap
				if wasOn {
					turnedOffWhy = "Look around turned off: " + why
				}
			}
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
	next["updatedAt"] = nowMillis()
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	// The record first: it is what every later read goes by. The home's generated files follow it
	// and are rewritten from the record on the next write if this one fails.
	err = s.mutateBotDomains(ctx, func(d *botDomains) error {
		i, _ := findBot(d.Bots, id)
		if i < 0 {
			return botErr("not_found", "Bot not found")
		}
		if botPermissionRevision(d.Bots[i]) != botPermissionRevision(cur) {
			return botErr("bot_changed", "This bot's agent or permissions changed meanwhile; choose again")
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
	var consentErr error // told to the owner once the rest of the update is done
	if lookGiven || turnedOffWhy != "" {
		// Consent follows what the owner asked for here, never a setting that was already saved.
		on := lookGiven && lookAroundSettingOf(next).On
		consentErr = s.recordLookConsent(id, on)
		if turnedOffWhy != "" {
			why := turnedOffWhy
			prev := afterUnlock
			afterUnlock = func() {
				if prev != nil {
					prev()
				}
				_ = s.editLookState(context.WithoutCancel(ctx), id, `error = ?`, why)
			}
		}
	}
	if home, ok := botHomeFromWorkspace(s.catalog.currentStore().Workspace(), next, root); ok {
		if err := writeBotHome(root, home, next, nil); err != nil {
			return nil, err
		}
	}
	if paused, _ := next["paused"].(bool); !paused && s.orchestration != nil {
		s.orchestration.kickDelivery() // mail held while the bot was paused goes now
	}
	agent := botString(next, "agent")
	agentChanged := agent != botString(cur, "agent")
	modeChanged := s.resolveBotRuntimePermissionMode(ctx, next) != s.resolveBotRuntimePermissionMode(ctx, cur)
	launchChanged := !readBotLaunch(next).equal(readBotLaunch(cur))
	if agentChanged || modeChanged || launchChanged {
		prev := afterUnlock
		afterUnlock = func() {
			if prev != nil {
				prev()
			}
			ctx := context.WithoutCancel(ctx)
			if modeChanged {
				s.syncBotPermission(ctx, id, "")
			}
			if agentChanged {
				// Its chats and the automations that follow the bot run on its new agent.
				s.followBotChats(ctx, id)
				s.syncBotAutomationsAgent(ctx, id, agent)
			} else if launchChanged {
				s.syncBotLaunchOptions(ctx, id)
			}
		}
	}
	if consentErr != nil {
		return nil, consentErr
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
	b, err := s.normalizedBotLocked(ctx, id)
	if err != nil {
		return nil, err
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
	// Its automations, group memberships, and open requests go with it.
	afterUnlock = func() {
		s.dropDeletedBotRequests(context.WithoutCancel(ctx), id)
		s.removeBotFromGroups(context.WithoutCancel(ctx), id)
		s.removeBotAutomations(context.WithoutCancel(ctx), id)
		// Its tools and their sign-ins too.
		s.dropBotTools(context.WithoutCancel(ctx), id)
		_ = s.forgetBotDiscord(context.WithoutCancel(ctx), id)
		s.botToolsState().cancelFlows(id, "")
		s.lookConsentRevoke(id)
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
	cur, err := s.normalizedBotLocked(ctx, id)
	if err != nil {
		return nil, err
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
	// Orca's Look around setting is not carried: it is off here until its owner turns it on.
	delete(next, "lookAround")
	next[botHomeOriginKey] = "gorca"
	next["paused"] = true
	next["updatedAt"] = nowMillis()
	if !isBotAgent(botString(next, "agent")) {
		next["agent"] = botAgents[0]
	}
	if err := s.homeAndSaveBotLocked(ctx, root, next, got.Files, false); err != nil {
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
	if err := checkBotHomeRemovable(botsRoot, home, botID); err != nil {
		return err
	}
	br, err := os.OpenRoot(botsRoot)
	if err != nil {
		return err
	}
	defer br.Close()
	return rootErr(br.RemoveAll(filepath.Base(home)))
}

// botPermissionModes are the non-bypass modes a bot chat option may take directly;
// Full access is owner-set on the bot record via bots.update / bots.create.
var botPermissionModes = map[string]bool{
	"default":      true,
	"ask":          true,
	"acceptEdits":  true,
	"accept-edits": true,
	"auto":         true,
	"plan":         true,
}

func validBotPermissionMode(mode string) bool { return botPermissionModes[mode] }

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
	cur, err := s.normalizedBotLocked(ctx, id)
	if err != nil {
		return nil, err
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
			d.addBotWorkspace(root, home, fwID, next)
			return d.replaceBot(id, next)
		})
		if err != nil {
			return nil, err
		}
		s.reattachBotChatsToHome(ctx, next, "")
		return map[string]any{"bot": redactSensitiveRPCValue(next), "restored": "existing"}, nil
	}
	if err := s.homeAndSaveBotLocked(ctx, root, next, nil, false); err != nil {
		return nil, err
	}
	s.reattachBotChatsToHome(ctx, next, "")
	return map[string]any{"bot": redactSensitiveRPCValue(next), "restored": "new"}, nil
}
