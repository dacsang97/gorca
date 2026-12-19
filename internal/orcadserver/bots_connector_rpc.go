package orcadserver

// Dispatch for every connector RPC: Discord, GitHub, webhooks, tool sign-in flows, Connect trips
// and connector offers. Other connectors are not part of GOrca (see botsRemovedMethod).

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// botConnectorMethods is the complete set routed to dispatchBotConnectors.
var botConnectorMethods = map[string]bool{
	"bots.github.state": true, "bots.github.users": true, "bots.github.setDefaultBot": true, "bots.github.unlink": true,
	"bots.discord.state": true, "bots.discord.guilds": true, "bots.discord.install": true, "bots.discord.join": true,
	"bots.discord.disconnect": true, "bots.discord.people": true, "bots.discord.setDefaultBot": true,
	"bots.discord.unlink": true, "bots.discord.connectToken": true,
	"bots.tools.signIn.start": true, "bots.tools.signIn.wait": true, "bots.tools.signIn.finish": true,
	"bots.tools.signIn.cancel": true,
	"bots.connect.start":       true, "bots.connect.wait": true, "bots.connect.cancel": true, "bots.connect.redeem": true,
	"bots.connector.setEnabled": true, "bots.connector.remove": true,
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
		return nil, errBotsMethodNotFound(method), true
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
		"github": "https://github.com/settings/apps",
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
	if !slices.Contains([]string{connDiscord, connGitHub, "webhook", connWebhooks}, p.Source) {
		return nil, botErr("invalid_argument", "GOrca connects Discord, GitHub and webhooks, not "+p.Source)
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
	if !slices.Contains(connectorServices, p.Kind) {
		return nil, botErr("invalid_argument", "Unknown connector: "+p.Kind)
	}
	if err := s.setConnectorOff(ctx, p.BotID, p.Kind, !p.Enabled); err != nil {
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
	case connDiscord:
		if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
			_ = s.deleteConnectorSecret(discordBotSecretName(p.BotID))
			b["discordServers"] = []any{}
			return nil
		}); err != nil {
			return nil, err
		}
	case connGitHub:
		if _, err := s.githubUnlinkRPC(ctx, sub); err != nil {
			return nil, err
		}
	default:
		return nil, botErr("invalid_argument", "Unknown connector: "+p.Kind)
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"ok": true}, nil
}
