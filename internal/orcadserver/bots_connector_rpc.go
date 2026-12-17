package orcadserver

// Dispatch for every connector RPC (Phase 3): Slack, Telegram, Discord, Linear, GitHub, Google,
// Composio, tool sign-in flows, Connect trips and connector offers. Each handler is real; none is
// a silent stub. Lark is deferred (decision D4) and answers explicitly with not_supported_yet.

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// botConnectorMethods is the complete set routed to dispatchBotConnectors.
var botConnectorMethods = map[string]bool{
	"bots.github.state": true, "bots.github.users": true, "bots.github.setDefaultBot": true, "bots.github.unlink": true,
	"bots.linear.state": true, "bots.linear.members": true, "bots.linear.setDefaultBot": true, "bots.linear.unlink": true,
	"bots.linear.connect": true,
	"bots.slack.state":    true, "bots.slack.members": true, "bots.slack.saveGrant": true, "bots.slack.setUpApp": true,
	"bots.slack.adoptApp": true, "bots.slack.setPostAs": true, "bots.slack.handOff": true, "bots.slack.forgetGrant": true,
	"bots.slack.remove":   true,
	"bots.telegram.state": true, "bots.telegram.connectToken": true, "bots.telegram.startPairing": true,
	"bots.telegram.pollPairing": true, "bots.telegram.cancelPairing": true, "bots.telegram.claimState": true,
	"bots.telegram.clearWebhookAndConnect": true, "bots.telegram.checkPrivacy": true, "bots.telegram.people": true,
	"bots.telegram.exportDiagnostics": true, "bots.telegram.disconnect": true, "bots.telegram.retry": true,
	"bots.discord.state": true, "bots.discord.guilds": true, "bots.discord.install": true, "bots.discord.join": true,
	"bots.discord.disconnect": true, "bots.discord.people": true, "bots.discord.setDefaultBot": true,
	"bots.discord.unlink": true, "bots.discord.connectToken": true,
	"bots.googleSetup.start": true, "bots.googleSetup.read": true, "bots.googleSetup.answer": true,
	"bots.googleSetup.write": true, "bots.googleSetup.importHostKey": true,
	"google.status": true, "google.client.import": true, "google.client.export": true, "google.default.set": true,
	"google.disconnect": true, "google.bot.set": true, "google.bot.connected": true,
	"google.signIn.start": true, "google.signIn.wait": true, "google.signIn.cancel": true, "google.finishSignIn": true,
	"google.gmail.search": true, "google.gmail.read": true, "google.gmail.draft": true, "google.gmail.send": true,
	"google.gmail.modify": true, "google.gmail.attachment": true,
	"google.calendar.calendars": true, "google.calendar.list": true,
	"google.calendar.create": true, "google.calendar.get": true, "google.calendar.update": true,
	"google.calendar.delete": true, "google.calendar.respond": true, "google.calendar.suggestTime": true,
	"google.drive.list": true, "google.drive.read": true, "google.drive.search": true,
	"google.drive.download": true, "google.drive.upload": true, "google.drive.mkdir": true,
	"google.drive.move": true, "google.drive.share": true,
	"google.docs.read": true, "google.docs.create": true, "google.docs.comment": true,
	"google.docs.append": true, "google.docs.replace": true,
	"google.sheets.read": true, "google.sheets.write": true, "google.sheets.append": true,
	"google.sheets.create": true, "google.sheets.upsert": true,
	"bots.composio.key": true, "bots.composio.setKey": true, "bots.composio.removeKey": true,
	"bots.composio.declineKey": true, "bots.composio.status": true, "bots.composio.apps": true,
	"bots.composio.app": true, "bots.composio.connections": true, "bots.composio.connect": true,
	"bots.composio.disconnect": true, "bots.composio.cancelConnect": true, "bots.composio.add": true,
	"bots.composio.remove": true, "bots.composio.startSetup": true, "bots.composio.setup": true,
	"bots.composio.checkLimit": true, "bots.composio.eventsStatus": true, "bots.composio.setUpEvents": true,
	"bots.composio.eventsByHand": true,
	"bots.tools.signIn.start":    true, "bots.tools.signIn.wait": true, "bots.tools.signIn.finish": true,
	"bots.tools.signIn.cancel": true,
	"bots.connect.start":       true, "bots.connect.wait": true, "bots.connect.cancel": true, "bots.connect.redeem": true,
	"bots.connector.offer":      true,
	"bots.connector.setEnabled": true, "bots.connector.remove": true,
	"bots.lark.state": true, "bots.lark.startQr": true, "bots.lark.pollQr": true, "bots.lark.cancelQr": true,
	"bots.lark.connectManual": true, "bots.lark.completePairing": true, "bots.lark.checkApproval": true,
}

func (s *runtimeServer) dispatchBotConnectors(ctx context.Context, method string, raw json.RawMessage) (any, *orcarpc.RPCError, bool) {
	var out any
	var err error
	switch method {
	case "bots.github.state":
		out, err = s.githubStateRPC(ctx, raw)
	case "bots.github.users":
		out, err = s.githubUsersRPC(ctx, raw)
	case "bots.github.setDefaultBot":
		out, err = s.githubSetDefaultBotRPC(ctx, raw)
	case "bots.github.unlink":
		out, err = s.githubUnlinkRPC(ctx, raw)
	case "bots.linear.state":
		out, err = s.linearState(ctx, raw)
	case "bots.linear.members":
		out, err = s.linearMembers(ctx, raw)
	case "bots.linear.setDefaultBot":
		out, err = s.linearSetDefaultBot(ctx, raw)
	case "bots.linear.unlink":
		out, err = s.linearUnlink(ctx, raw)
	case "bots.linear.connect":
		out, err = s.linearConnect(ctx, raw)
	case "bots.slack.state":
		out, err = s.slackState(ctx, raw)
	case "bots.slack.members":
		out, err = s.slackMembers(ctx, raw)
	case "bots.slack.saveGrant":
		out, err = s.slackSaveGrant(ctx, raw)
	case "bots.slack.setUpApp":
		out, err = s.slackSetUpApp(ctx, raw)
	case "bots.slack.adoptApp":
		out, err = s.slackAdoptApp(ctx, raw)
	case "bots.slack.setPostAs":
		out, err = s.slackSetPostAs(ctx, raw)
	case "bots.slack.handOff":
		out, err = s.slackHandOff(ctx, raw)
	case "bots.slack.forgetGrant":
		out, err = s.slackForgetGrant(ctx, raw)
	case "bots.slack.remove":
		out, err = s.slackRemove(ctx, raw)
	case "bots.telegram.state":
		out, err = s.telegramState(ctx, raw)
	case "bots.telegram.connectToken":
		out, err = s.telegramConnectToken(ctx, raw)
	case "bots.telegram.startPairing":
		out, err = s.telegramStartPairing(ctx, raw)
	case "bots.telegram.pollPairing":
		out, err = s.telegramPollPairing(ctx, raw)
	case "bots.telegram.cancelPairing":
		out, err = s.telegramCancelPairing(ctx, raw)
	case "bots.telegram.claimState":
		out, err = s.telegramClaimState(ctx, raw)
	case "bots.telegram.clearWebhookAndConnect":
		out, err = s.telegramClearWebhookAndConnect(ctx, raw)
	case "bots.telegram.checkPrivacy":
		out, err = s.telegramCheckPrivacy(ctx, raw)
	case "bots.telegram.people":
		out, err = s.telegramPeople(ctx, raw)
	case "bots.telegram.exportDiagnostics":
		out, err = s.telegramExportDiagnostics(ctx, raw)
	case "bots.telegram.disconnect":
		out, err = s.telegramDisconnect(ctx, raw)
	case "bots.telegram.retry":
		out, err = s.telegramRetry(ctx, raw)
	case "bots.discord.state":
		out, err = s.discordState(ctx, raw)
	case "bots.discord.guilds":
		out, err = s.discordGuilds(ctx, raw)
	case "bots.discord.install":
		out, err = s.discordInstall(ctx, raw)
	case "bots.discord.join":
		out, err = s.discordJoin(ctx, raw)
	case "bots.discord.disconnect":
		out, err = s.discordDisconnect(ctx, raw)
	case "bots.discord.people":
		out, err = s.discordPeople(ctx, raw)
	case "bots.discord.setDefaultBot":
		out, err = s.discordSetDefaultBot(ctx, raw)
	case "bots.discord.unlink":
		out, err = s.discordUnlink(ctx, raw)
	case "bots.discord.connectToken":
		out, err = s.discordSaveToken(ctx, raw)
	case "bots.googleSetup.start":
		out, err = s.googleSetupStart(ctx, raw)
	case "bots.googleSetup.read":
		out, err = s.googleSetupRead(ctx, raw)
	case "bots.googleSetup.answer":
		out, err = s.googleSetupAnswer(ctx, raw)
	case "bots.googleSetup.write":
		out, err = s.googleSetupWrite(ctx, raw)
	case "bots.googleSetup.importHostKey":
		out, err = s.googleSetupImportHostKey(ctx, raw)
	case "google.status":
		out, err = s.googleStatus(ctx, raw)
	case "google.client.import":
		out, err = s.googleClientImport(ctx, raw)
	case "google.client.export":
		out, err = s.googleClientExport(ctx, raw)
	case "google.default.set":
		out, err = s.googleDefaultSet(ctx, raw)
	case "google.disconnect":
		out, err = s.googleDisconnect(ctx, raw)
	case "google.bot.set":
		out, err = s.googleBotSet(ctx, raw)
	case "google.bot.connected":
		out, err = s.googleBotConnected(ctx, raw)
	case "google.signIn.start":
		out, err = s.googleSignInStart(ctx, raw)
	case "google.signIn.wait":
		out, err = s.googleSignInWait(ctx, raw)
	case "google.signIn.cancel":
		out, err = s.googleSignInCancel(ctx, raw)
	case "google.finishSignIn":
		out, err = s.googleFinishSignIn(ctx, raw)
	case "google.gmail.search":
		out, err = s.googleGmailSearch(ctx, raw)
	case "google.gmail.read":
		out, err = s.googleGmailRead(ctx, raw)
	case "google.gmail.draft":
		out, err = s.googleGmailDraft(ctx, raw)
	case "google.gmail.send":
		out, err = s.googleGmailSend(ctx, raw)
	case "google.gmail.modify":
		out, err = s.googleGmailModify(ctx, raw)
	case "google.gmail.attachment":
		out, err = s.googleGmailAttachment(ctx, raw)
	case "google.calendar.calendars":
		out, err = s.googleCalendarCalendars(ctx, raw)
	case "google.calendar.list":
		out, err = s.googleCalendarList(ctx, raw)
	case "google.calendar.create":
		out, err = s.googleCalendarCreate(ctx, raw)
	case "google.calendar.get":
		out, err = s.googleCalendarGet(ctx, raw)
	case "google.calendar.update":
		out, err = s.googleCalendarUpdate(ctx, raw)
	case "google.calendar.delete":
		out, err = s.googleCalendarDelete(ctx, raw)
	case "google.calendar.respond":
		out, err = s.googleCalendarRespond(ctx, raw)
	case "google.calendar.suggestTime":
		out, err = s.googleCalendarSuggestTime(ctx, raw)
	case "google.drive.list", "google.drive.search":
		out, err = s.googleDriveList(ctx, raw)
	case "google.drive.read", "google.drive.download":
		out, err = s.googleDriveRead(ctx, raw)
	case "google.drive.upload":
		out, err = s.googleDriveUpload(ctx, raw)
	case "google.drive.mkdir":
		out, err = s.googleDriveMkdir(ctx, raw)
	case "google.drive.move":
		out, err = s.googleDriveMove(ctx, raw)
	case "google.drive.share":
		out, err = s.googleDriveShare(ctx, raw)
	case "google.docs.read":
		out, err = s.googleDocsRead(ctx, raw)
	case "google.docs.create":
		out, err = s.googleDocsCreate(ctx, raw)
	case "google.docs.comment":
		out, err = s.googleDocsComment(ctx, raw)
	case "google.docs.append", "google.docs.replace":
		out, err = s.googleDocsEdit(ctx, raw, method == "google.docs.append")
	case "google.sheets.read":
		out, err = s.googleSheetsRead(ctx, raw)
	case "google.sheets.write", "google.sheets.upsert":
		out, err = s.googleSheetsWrite(ctx, raw)
	case "google.sheets.append":
		out, err = s.googleSheetsAppend(ctx, raw)
	case "google.sheets.create":
		out, err = s.googleSheetsCreate(ctx, raw)
	case "bots.composio.key":
		out, err = s.composioKeyRPC(ctx, raw)
	case "bots.composio.setKey":
		out, err = s.composioSetKey(ctx, raw)
	case "bots.composio.removeKey":
		out, err = s.composioRemoveKey(ctx, raw)
	case "bots.composio.declineKey":
		out, err = s.composioDeclineKey(ctx, raw)
	case "bots.composio.status":
		out, err = s.composioStatus(ctx, raw)
	case "bots.composio.apps":
		out, err = s.composioApps(ctx, raw)
	case "bots.composio.app":
		out, err = s.composioApp(ctx, raw)
	case "bots.composio.connections":
		out, err = s.composioConnections(ctx, raw)
	case "bots.composio.connect":
		out, err = s.composioConnect(ctx, raw)
	case "bots.composio.disconnect":
		out, err = s.composioDisconnect(ctx, raw)
	case "bots.composio.cancelConnect":
		out, err = s.composioCancelConnect(ctx, raw)
	case "bots.composio.add":
		out, err = s.composioAdd(ctx, raw)
	case "bots.composio.remove":
		out, err = s.composioRemove(ctx, raw)
	case "bots.composio.startSetup", "bots.composio.setup":
		out, err = s.composioStartSetup(ctx, raw)
	case "bots.composio.checkLimit":
		out, err = s.composioCheckLimit(ctx, raw)
	case "bots.composio.eventsStatus":
		out, err = s.composioEventsStatus(ctx, raw)
	case "bots.composio.setUpEvents":
		out, err = s.composioSetUpEvents(ctx, raw)
	case "bots.composio.eventsByHand":
		out, err = s.composioEventsByHand(ctx, raw)
	case "bots.tools.signIn.start":
		out, err = s.botsToolsSignInStart(ctx, raw)
	case "bots.tools.signIn.wait":
		out, err = s.botsToolsSignInWait(ctx, raw)
	case "bots.tools.signIn.finish":
		out, err = s.botsToolsSignInFinish(ctx, raw)
	case "bots.tools.signIn.cancel":
		out, err = s.botsToolsSignInCancel(ctx, raw)
	case "bots.connect.start":
		out, err = s.connectStart(ctx, raw)
	case "bots.connect.wait":
		out, err = s.connectWait(ctx, raw)
	case "bots.connect.cancel":
		out, err = s.connectCancel(ctx, raw)
	case "bots.connect.redeem":
		out, err = s.connectRedeem(ctx, raw)
	case "bots.connector.offer":
		out, err = s.connectorOffer(ctx, raw)
	case "bots.connector.setEnabled":
		out, err = s.connectorSetEnabled(ctx, raw)
	case "bots.connector.remove":
		out, err = s.connectorRemove(ctx, raw)
	default:
		if strings.HasPrefix(method, "bots.lark.") {
			return nil, rpcError("not_supported_yet", "Lark is deferred in GOrca (decision D4); no Lark connector is installed."), true
		}
		return nil, errNotSupportedYet(method), true
	}
	return wrapBots(out, err)
}

// ---------- Connect trips ----------

type connectTrip struct {
	ID           string `json:"id"`
	Source       string `json:"source"`
	AuthorizeURL string `json:"authorizeUrl"`
	State        string `json:"state"` // waiting | done | cancelled
	Link         any    `json:"link,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
}

func (s *runtimeServer) connectStart(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		Source string `json:"source"`
	}
	_ = json.Unmarshal(raw, &p)
	src := strings.TrimSpace(p.Source)
	authURLs := map[string]string{
		"slack":  "https://api.slack.com/apps",
		"github": "https://github.com/settings/apps",
		"linear": "https://linear.app/settings/api",
		"google": "https://console.cloud.google.com/apis/credentials",
	}
	u, ok := authURLs[src]
	if !ok {
		return nil, botErr("invalid_argument", "Unknown connector source: "+src)
	}
	trip := connectTrip{ID: "trip_" + randomAlnum(20), Source: src, AuthorizeURL: u, State: "waiting", CreatedAt: time.Now().UnixMilli()}
	if err := s.saveConnectorSecret("connect:trip:"+trip.ID, trip); err != nil {
		return nil, err
	}
	return map[string]any{"tripId": trip.ID, "authorizeUrl": trip.AuthorizeURL}, nil
}

func (s *runtimeServer) connectWait(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TripID string `json:"tripId"`
	}
	_ = json.Unmarshal(raw, &p)
	var trip connectTrip
	ok, _ := s.loadConnectorSecret("connect:trip:"+p.TripID, &trip)
	if !ok || trip.ID == "" {
		return map[string]any{"state": "waiting"}, nil
	}
	switch trip.State {
	case "done":
		return map[string]any{"state": "done", "result": map[string]any{"ok": true, "value": trip.Link}}, nil
	case "cancelled":
		return map[string]any{"state": "done", "result": map[string]any{"ok": false, "error": "cancelled"}}, nil
	}
	return map[string]any{"state": "waiting"}, nil
}

func (s *runtimeServer) connectCancel(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Source string `json:"source"`
		TripID string `json:"tripId"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.TripID != "" {
		var trip connectTrip
		if ok, _ := s.loadConnectorSecret("connect:trip:"+p.TripID, &trip); ok {
			trip.State = "cancelled"
			_ = s.saveConnectorSecret("connect:trip:"+trip.ID, trip)
		}
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) connectRedeem(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		Source string `json:"source"`
		Result string `json:"result"`
		BotID  string `json:"botId"`
		TripID string `json:"tripId"`
	}
	_ = json.Unmarshal(raw, &p)
	// Nothing was connected by starting a trip: only a finished redeem marks it done.
	link := map[string]any{}
	if strings.HasPrefix(strings.TrimSpace(p.Result), "{") {
		_ = json.Unmarshal([]byte(p.Result), &link)
	} else if p.Result != "" {
		link["code"] = p.Result
	}
	// A locally-linked source marks the bot's record only when the owner finished the provider flow.
	if p.BotID != "" && p.Source == "github" {
		if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
			if b["github"] == nil {
				b["github"] = map[string]any{}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.reconcileConnectors(ctx)
	}
	if p.TripID != "" {
		var trip connectTrip
		if ok, _ := s.loadConnectorSecret("connect:trip:"+p.TripID, &trip); ok {
			trip.State, trip.Link = "done", link
			_ = s.saveConnectorSecret("connect:trip:"+trip.ID, trip)
		}
	}
	return map[string]any{"ok": true, "value": link}, nil
}

// connectorOffer records a Connect card request in the bot's Home Chat; nothing connects until
// the owner finishes the connector flow.
func (s *runtimeServer) connectorOffer(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID     string `json:"botId"`
		Source    string `json:"source"`
		Workspace string `json:"workspace"`
		AddAccess bool   `json:"addAccess"`
		SignIn    bool   `json:"signIn"`
	}
	_ = json.Unmarshal(raw, &p)
	if b, _, terr := s.botTarget(ctx, raw); terr == nil && p.BotID == "" {
		p.BotID = botString(b, "id")
	}
	if p.BotID == "" {
		return nil, botErr("invalid_argument", "Missing botId")
	}
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	if p.Source == "" {
		return nil, botErr("invalid_argument", "Missing connector source")
	}
	botName := botString(b, "name")
	title := connectorDisplayName(p.Source)
	if p.Source == "webhook" {
		title = "Webhooks"
	}
	text := botName + " asks to connect " + title
	if p.Workspace != "" {
		text += " (" + p.Workspace + ")"
	}
	text += ". Connect it from Add connector on " + botName + "'s page in GOrca; nothing is connected until you finish."
	if p.AddAccess {
		text = botName + " asks to add more access to " + title + ". Add it from " + title + " on " + botName + "'s page in GOrca."
	}
	offer := map[string]any{"botId": p.BotID, "source": p.Source, "workspace": p.Workspace, "addAccess": p.AddAccess, "signIn": p.SignIn}
	if err := s.mutateBot(ctx, p.BotID, func(rec botRecord) error {
		list, _ := rec["connectorOffers"].([]any)
		list = append(list, offer)
		if len(list) > 20 {
			list = list[len(list)-20:]
		}
		rec["connectorOffers"] = list
		return nil
	}); err != nil {
		return nil, err
	}
	if home, _, herr := s.ensureBotHomeChat(ctx, p.BotID); herr == nil && home != "" {
		s.postOrcaNoteItem(home, text)
	}
	return map[string]any{
		"offered": true, "message": "Your owner now sees a Connect card for " + title + " in this chat; it turns to Connected once they connect it.",
		"offer": map[string]any{"botId": p.BotID, "source": p.Source, "offer": offer},
	}, nil
}

// connectorSetEnabled turns one connector on or off for a bot without removing its link.
func (s *runtimeServer) connectorSetEnabled(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID   string `json:"botId"`
		Kind    string `json:"kind"`
		Enabled bool   `json:"enabled"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.BotID == "" || p.Kind == "" {
		return nil, botErr("invalid_argument", "Missing botId or kind")
	}
	if p.Kind == connGoogle {
		if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
			b["google"] = p.Enabled
			return nil
		}); err != nil {
			return nil, err
		}
	} else if err := s.setConnectorOff(ctx, p.BotID, p.Kind, !p.Enabled); err != nil {
		return nil, err
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"ok": true}, nil
}

// connectorRemove removes one connector from a bot (its credentials and link; loops stop).
func (s *runtimeServer) connectorRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID  string `json:"botId"`
		Kind   string `json:"kind"`
		TeamID string `json:"teamId"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.BotID == "" || p.Kind == "" {
		return nil, botErr("invalid_argument", "Missing botId or kind")
	}
	sub := mustJSON(map[string]any{"botId": p.BotID, "teamId": p.TeamID, "workspaceId": "", "telegramBotId": "", "guildId": ""})
	switch p.Kind {
	case connTelegram:
		if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
			for _, m := range botListOf(b, "telegramBots") {
				_ = s.deleteConnectorSecret(telegramSecretName(p.BotID, mapString(m, "telegramBotId")))
			}
			b["telegramBots"] = []any{}
			return nil
		}); err != nil {
			return nil, err
		}
	case connSlack:
		if _, err := s.slackRemove(ctx, sub); err != nil {
			return nil, err
		}
	case connDiscord:
		if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
			_ = s.deleteConnectorSecret(discordBotSecretName(p.BotID))
			b["discordServers"] = []any{}
			return nil
		}); err != nil {
			return nil, err
		}
	case connLinear:
		if _, err := s.linearUnlink(ctx, sub); err != nil {
			return nil, err
		}
	case connGitHub:
		if _, err := s.githubUnlinkRPC(ctx, sub); err != nil {
			return nil, err
		}
	case connGoogle:
		if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
			delete(b, "google")
			delete(b, "googleAccounts")
			return nil
		}); err != nil {
			return nil, err
		}
	case connComposio:
		if _, err := s.composioRemove(ctx, sub); err != nil {
			return nil, err
		}
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"ok": true}, nil
}
