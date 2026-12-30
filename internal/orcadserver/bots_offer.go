package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/bottemplates"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// botSenderIdentity caches lightweight bot display metadata for lock-free wire enrichment
// under agentSessionManager.mu (so historical `[Orca: mail for you...]` rows resolve live bot names & avatars).
type botSenderIdentity struct {
	Name   string
	Agent  string
	Avatar string
	Color  string
	Outfit string
}

func (m *agentSessionManager) cachedBotSenders() map[string]botSenderIdentity {
	if m == nil {
		return nil
	}
	if p := m.botSenders.Load(); p != nil {
		return *p
	}
	return nil
}

func (s *runtimeServer) refreshBotSenderCache(bots []botRecord) {
	if s == nil || s.agentSessions == nil {
		return
	}
	snap := make(map[string]botSenderIdentity, len(bots))
	for _, b := range bots {
		id := botString(b, "id")
		if id == "" {
			continue
		}
		snap[id] = botSenderIdentity{
			Name:   firstNonempty(botString(b, "name"), id),
			Agent:  botString(b, "agent"),
			Avatar: botAvatarWireString(b["avatar"]),
			Color:  botString(b, "avatarColor"),
			Outfit: botString(b, "avatarOutfit"),
		}
	}
	s.agentSessions.botSenders.Store(&snap)
}

type botProposalSeed struct {
	Purpose     string   `json:"purpose"`
	Watches     string   `json:"watches,omitempty"`
	Does        string   `json:"does,omitempty"`
	Reports     string   `json:"reports,omitempty"`
	Automations []string `json:"automations,omitempty"`
	TemplateID  string   `json:"templateId,omitempty"`
}

const proposalReadOnlyRule = "- Change anything (comments, labels, pull requests, posts anywhere but here) until my owner says I can. I start by reading and reporting only."

func cleanOneLine(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

// buildProposalSoul formats SOUL.md identically to Orca's `proposalSoul(name, seed)`.
func buildProposalSoul(name string, seed botProposalSeed) string {
	var how []string
	if w := cleanOneLine(seed.Watches); w != "" {
		how = append(how, "- Watches: "+w)
	}
	if d := cleanOneLine(seed.Does); d != "" {
		how = append(how, "- Does: "+d)
	}
	if r := cleanOneLine(seed.Reports); r != "" {
		how = append(how, "- Reports: "+r)
	}
	if len(seed.Automations) > 0 {
		var autos []string
		for _, a := range seed.Automations {
			if ca := cleanOneLine(a); ca != "" {
				autos = append(autos, ca)
			}
		}
		if len(autos) > 0 {
			how = append(how, "- Automations to set up once my owner agrees: "+strings.Join(autos, "; "))
		}
	}
	if tmpl := bottemplates.Find(seed.TemplateID); tmpl != nil {
		how = append(how, "- Started from the "+tmpl.Name+" template.")
	}
	var sections []string
	sections = append(sections, "# "+name, cleanOneLine(seed.Purpose))
	if len(how) > 0 {
		sections = append(sections, "## How I work\n\n"+strings.Join(how, "\n"))
	}
	sections = append(sections, "## Never\n\n"+proposalReadOnlyRule)
	return strings.Join(sections, "\n\n") + "\n"
}

func botCreateOfferRunText(p orcarpc.ChatBotProposal) string {
	if p.Agent == "" {
		return ""
	}
	parts := []string{orcarpc.AgentCLIName(p.Agent)}
	if p.Launch != nil {
		if p.Launch.Model != "" {
			parts = append(parts, p.Launch.Model)
		}
		if eff := p.Launch.Options["effort"]; eff != "" {
			parts = append(parts, eff)
		}
	}
	return strings.Join(parts, " · ")
}

func botCreateOfferWireText(offer *orcarpc.ChatBotCreateOffer, proposerName string) string {
	if offer == nil {
		return ""
	}
	p := offer.Proposal
	who := firstNonempty(strings.TrimSpace(proposerName), "Bot")
	var takes string
	if len(p.Worktrees) > 0 {
		names := make([]string, 0, len(p.Worktrees))
		for _, w := range p.Worktrees {
			names = append(names, firstNonempty(w.Name, w.ID))
		}
		takes = " It would take over " + strings.Join(names, ", ") + "."
	}
	var runs string
	if setup := botCreateOfferRunText(p); setup != "" {
		runs = " It would run on " + setup + "."
	}
	if d := p.Destination; d != nil {
		return fmt.Sprintf("%s suggests a new bot, %s: %s%s Proposed computer: %s. Accepting this offer requires remote bot creation support.", who, p.Name, p.Purpose, runs, d.Label)
	}
	return fmt.Sprintf("%s suggests a new bot, %s: %s%s%s Create it from New bot in Orca.", who, p.Name, p.Purpose, takes, runs)
}

var defaultOfferMascots = []string{"A1", "B1", "D1", "E1", "F1", "G1", "H1", "H2", "I1", "J1", "K2", "L2", "M1", "N1", "O1", "P3", "Q1", "R3", "T1"}

// botsCreateOffer handles `bots.createOffer` (`gorca bot create --offer ...`), appending an
// Orca-compatible `bot-create-offer` status card to the proposing bot's chat journal.
func (s *runtimeServer) botsCreateOffer(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		CallerToolToken string          `json:"callerToolToken"`
		CallerSessionID string          `json:"callerSessionId"`
		On              *string         `json:"on"`
		Name            string          `json:"name"`
		Purpose         string          `json:"purpose"`
		Watches         string          `json:"watches"`
		Does            string          `json:"does"`
		Reports         string          `json:"reports"`
		Automations     []string        `json:"automations"`
		TemplateID      string          `json:"templateId"`
		Template        string          `json:"template"`
		Mascot          string          `json:"mascot"`
		Agent           string          `json:"agent"`
		Launch          json.RawMessage `json:"launch"`
		Worktrees       json.RawMessage `json:"worktrees"`
		Worktree        any             `json:"worktree"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid bot offer payload")
	}
	if principal, _ := ctx.Value(rpcPrincipalKey{}).(*paired.Principal); principal != nil {
		return nil, botErr("forbidden", "Propose a bot from a chat on this computer.")
	}
	sid := s.sessionOfToolToken(p.CallerToolToken)
	if p.On != nil {
		if strings.TrimSpace(*p.On) == "" || p.Worktree != nil || len(p.Worktrees) > 0 && string(p.Worktrees) != "[]" {
			return nil, botErr("invalid_argument", "--on needs a saved server and cannot be combined with --worktree.")
		}
		if sid == "" {
			return nil, botErr("forbidden", "Run this from a bot's chat on this computer.")
		}
	} else if sid == "" && p.CallerToolToken == "" {
		sid = strings.TrimSpace(p.CallerSessionID)
	}
	botID := s.botOfChat(sid)
	if sid == "" || botID == "" {
		return nil, botErr("invalid_argument", "Run this from a bot's chat.")
	}
	if s.chatGroupID(sid) != "" {
		return nil, botErr("forbidden", "Propose new bots from your own chat, not a group room.")
	}
	if s.isLookAroundSession(sid) {
		return nil, botErr("forbidden", "Look-around runs cannot propose new bots.")
	}

	tmplID := firstNonempty(strings.TrimSpace(p.TemplateID), strings.TrimSpace(p.Template))
	if tmplID != "" && bottemplates.Find(tmplID) == nil {
		return nil, botErr("invalid_argument", "Unknown bot template "+tmplID)
	}
	purpose := cleanOneLine(p.Purpose)
	if purpose == "" && tmplID != "" {
		if tmpl := bottemplates.Find(tmplID); tmpl != nil {
			purpose = tmpl.Line
		}
	}
	if purpose == "" && cleanOneLine(p.Does) != "" {
		purpose = cleanOneLine(p.Does)
	}
	if purpose == "" {
		return nil, botErr("invalid_argument", "--purpose is required (one sentence describing what the bot is for)")
	}
	if len([]rune(purpose)) > 1000 {
		return nil, botErr("invalid_argument", "Bot purpose must be at most 1,000 characters")
	}
	rawName := strings.TrimSpace(p.Name)
	if rawName == "" && tmplID != "" {
		if tmpl := bottemplates.Find(tmplID); tmpl != nil {
			rawName = tmpl.Name
		}
	}
	name, err := validateBotName(rawName)
	if err != nil {
		return nil, botErr("invalid_argument", err.Error())
	}

	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, err
	}
	_, proposer := findBot(bots, botID)
	if proposer == nil {
		return nil, botErr("not_found", "Proposing bot not found")
	}
	proposerName := firstNonempty(botString(proposer, "name"), botID)
	if p.On == nil && botNameTaken(bots, name, "") {
		return map[string]any{
			"offered": false,
			"message": fmt.Sprintf("Your owner already has a bot named %s; no card was shown. Pick another name.", name),
		}, nil
	}

	reqAgent := strings.TrimSpace(p.Agent)
	effectiveAgent := firstNonempty(reqAgent, botString(proposer, "agent"), botAgents[0])
	if !isBotAgent(effectiveAgent) {
		return nil, botErr("invalid_argument", "Bots run on "+botAgentsText()+" in GOrca")
	}
	var offerLaunch *orcarpc.ChatBotLaunch
	if len(p.Launch) > 0 && string(p.Launch) != "null" {
		var rawLaunch any
		if json.Unmarshal(p.Launch, &rawLaunch) != nil {
			return nil, botErr("invalid_argument", "Invalid bot launch payload")
		}
		parsedLaunch, lErr := parseBotLaunchValue(rawLaunch)
		if lErr != nil {
			return nil, lErr
		}
		reconciled := parsedLaunch
		if p.On == nil {
			reconciled, lErr = reconcileBotLaunchCatalog(s.agentSessions, effectiveAgent, parsedLaunch, true)
			if lErr != nil {
				return nil, lErr
			}
		}
		if !reconciled.empty() {
			offerLaunch = &orcarpc.ChatBotLaunch{
				Model:   reconciled.Model,
				Options: reconciled.Options,
			}
		}
	}
	proposalAgent := reqAgent
	if offerLaunch != nil && proposalAgent == "" {
		proposalAgent = effectiveAgent
	}

	var destination *orcarpc.BotOfferDestination
	if p.On != nil {
		if name == "" {
			return nil, botErr("invalid_argument", "Name the proposed bot.")
		}
		var taken bool
		destination, taken, err = s.checkOfferDestination(ctx, *p.On, name, effectiveAgent)
		if err != nil {
			return nil, err
		}
		if taken {
			return map[string]any{"offered": false, "message": fmt.Sprintf("%s already has a bot named %s; no offer was shown. Pick another name.", destination.Label, name)}, nil
		}
		proposalAgent = effectiveAgent
	}
	handed := s.resolveOfferWorktrees(ctx, p.Worktrees, p.Worktree)
	now := time.Now().UnixMilli()
	offerID := newBotID()
	mascot := strings.TrimSpace(p.Mascot)
	if mascot == "" || destination != nil {
		mascot = defaultOfferMascots[int(now%int64(len(defaultOfferMascots)))]
	}
	offer := &orcarpc.ChatBotCreateOffer{
		BotID:   botID,
		OfferID: offerID,
		Proposal: orcarpc.ChatBotProposal{
			Name:        name,
			Purpose:     purpose,
			Watches:     cleanOneLine(p.Watches),
			Does:        cleanOneLine(p.Does),
			Reports:     cleanOneLine(p.Reports),
			Automations: p.Automations,
			TemplateID:  tmplID,
			Mascot:      mascot,
			Worktrees:   handed,
			Agent:       proposalAgent,
			Launch:      offerLaunch,
			Destination: destination,
		},
		OfferedAt: now,
	}
	if destination != nil {
		if payload, _ := json.Marshal(offer); len(payload) > 16<<10 {
			return nil, botErr("invalid_argument", "This remote bot offer is too long to save.")
		}
	}
	text := botCreateOfferWireText(offer, proposerName)
	if m := s.agentSessions; m != nil {
		m.mu.Lock()
		rec := m.sessions[sid]
		if rec == nil || rec.Bot == nil || rec.Bot.Retired || rec.Bot.BotID != botID || destination != nil && rec.ToolToken != strings.TrimSpace(p.CallerToolToken) {
			m.mu.Unlock()
			return nil, botErr("invalid_argument", "Your asking chat changed before the offer could be shown.")
		}
		it := &agentRenderItem{
			ID:             "bot-create-offer:" + offerID,
			TurnID:         rec.ActiveTurnID,
			Kind:           rowBotCreateOffer,
			Text:           text,
			BotCreateOffer: offer,
			ObservedAt:     now,
		}
		prev := rec.UpdatedAt
		rec.Items = append(rec.Items, it)
		rec.Sequence++
		rec.UpdatedAt = now
		if err := m.saveSessionLocked(rec); err != nil {
			rec.Items = rec.Items[:len(rec.Items)-1]
			rec.Sequence--
			rec.UpdatedAt = prev
			m.mu.Unlock()
			return nil, err
		}
		m.markDirtyLocked(sid, it.ID)
		m.publishSoonLocked(sid)
		m.mu.Unlock()
	}
	if destination != nil {
		return map[string]any{"offered": true, "offerId": offerID, "message": fmt.Sprintf("Your owner now sees an offer for %s on %s. Nothing is created until they accept it.", name, destination.Label)}, nil
	}

	setup := botCreateOfferRunText(offer.Proposal)
	var agentLabel string
	if setup != "" {
		agentLabel = " on " + setup
	}
	var wtSuffix string
	if len(handed) > 0 {
		wtSuffix = " and takes over those workspaces"
	}
	return map[string]any{
		"offered": true,
		"offerId": offerID,
		"message": fmt.Sprintf("Your owner now sees a card proposing %s%s. Nothing is created until they press Create bot; if they create it, it starts with this purpose in its SOUL.md%s.", name, agentLabel, wtSuffix),
	}, nil
}

func (s *runtimeServer) isLookAroundSession(sid string) bool {
	if s.agentSessions == nil || sid == "" {
		return false
	}
	s.agentSessions.mu.Lock()
	defer s.agentSessions.mu.Unlock()
	rec := s.agentSessions.sessions[sid]
	return rec != nil && rec.Bot != nil && rec.Bot.LookAround
}

func (s *runtimeServer) resolveOfferWorktrees(ctx context.Context, rawList json.RawMessage, rawSingle any) []orcarpc.ChatBotProposalHandedWorkspace {
	var out []orcarpc.ChatBotProposalHandedWorkspace
	if len(rawList) > 0 && string(rawList) != "null" {
		if json.Unmarshal(rawList, &out) == nil && len(out) > 0 {
			return out
		}
		var selectors []string
		if json.Unmarshal(rawList, &selectors) == nil {
			for _, sel := range selectors {
				if wt, rpcErr := s.catalog.resolveWorktree(ctx, sel); rpcErr == nil {
					out = append(out, orcarpc.ChatBotProposalHandedWorkspace{
						ID:   wt.ID,
						Name: firstNonempty(wt.DisplayName, wt.Branch, wt.ID),
					})
				}
			}
		}
	}
	switch v := rawSingle.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			if wt, rpcErr := s.catalog.resolveWorktree(ctx, v); rpcErr == nil {
				out = append(out, orcarpc.ChatBotProposalHandedWorkspace{
					ID:   wt.ID,
					Name: firstNonempty(wt.DisplayName, wt.Branch, wt.ID),
				})
			}
		}
	case []any:
		for _, item := range v {
			if sel, ok := item.(string); ok && strings.TrimSpace(sel) != "" {
				if wt, rpcErr := s.catalog.resolveWorktree(ctx, sel); rpcErr == nil {
					out = append(out, orcarpc.ChatBotProposalHandedWorkspace{
						ID:   wt.ID,
						Name: firstNonempty(wt.DisplayName, wt.Branch, wt.ID),
					})
				}
			}
		}
	}
	return out
}

func lookupAcceptedOfferLocked(bots []botRecord, ref *orcarpc.BotOfferKey) (proposer botRecord, existingBot botRecord, alreadyAccepted bool) {
	if ref == nil || strings.TrimSpace(ref.BotID) == "" || strings.TrimSpace(ref.OfferID) == "" {
		return nil, nil, false
	}
	_, proposer = findBot(bots, strings.TrimSpace(ref.BotID))
	if proposer == nil {
		return nil, nil, false
	}
	accepted, _ := proposer["acceptedOffers"].([]any)
	for _, entry := range accepted {
		m, _ := entry.(map[string]any)
		if m == nil {
			continue
		}
		if oid, _ := m["offerId"].(string); oid == strings.TrimSpace(ref.OfferID) {
			bid, _ := m["botId"].(string)
			_, existingBot = findBot(bots, bid)
			return proposer, existingBot, true
		}
	}
	return proposer, nil, false
}

func recordAcceptedOffer(proposer botRecord, offerID, botID string) {
	list, _ := proposer["acceptedOffers"].([]any)
	proposer["acceptedOffers"] = append(list, map[string]any{"offerId": offerID, "botId": botID})
}
