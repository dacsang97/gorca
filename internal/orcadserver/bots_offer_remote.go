package orcadserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/bottemplates"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

var botOfferUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func (s *runtimeServer) checkOfferDestination(ctx context.Context, selector, name, agent string) (*orcarpc.BotOfferDestination, bool, error) {
	remote := s.remoteOrchestration()
	server, failure := remote.server(selector)
	if failure != nil {
		return nil, false, botErr(failure.Code, failure.Message)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cl, err := remote.connect(ctx, server)
	if err != nil {
		return nil, false, err
	}
	status, err := cl.StatusGet(ctx)
	if err != nil {
		return nil, false, err
	}
	if !slices.Contains(status.Capabilities, "bots.create.v1") || !slices.Contains(status.Capabilities, "bots.remote-offer-accept.v1") {
		return nil, false, botErr("incompatible_runtime", "Update "+server.name+" to accept remote bot offers.")
	}
	host := status.HostDescriptor
	if host == nil || !botOfferUUID.MatchString(host.InstallationID) {
		return nil, false, botErr("invalid_argument", "Could not verify the identity of "+server.name)
	}
	if own := s.currentIdentity(); own != nil && own.Descriptor.InstallationID == host.InstallationID {
		return nil, false, botErr("invalid_argument", "Leave out --on to propose a bot on this computer.")
	}
	var choices orcarpc.BotOfferChoices
	if err = cl.Call(ctx, "bots.agentChoices", map[string]string{"proposedName": name}, &choices); err != nil {
		return nil, false, err
	}
	current, failure := remote.server(selector)
	if failure != nil || current.id != server.id || current.pin != server.pin {
		return nil, false, botErr("server_pairing_changed", "The pairing changed while checking this offer. Check the saved server and try again.")
	}
	d := &orcarpc.BotOfferDestination{Version: 1, InstallationID: host.InstallationID, Label: current.name}
	if choices.Offer != nil && choices.Offer.BotsEnabled && choices.Offer.NameTaken {
		return d, true, nil
	}
	if err = choices.Check(current.name, name, agent); err != nil {
		return nil, false, botErr("invalid_argument", err.Error())
	}
	return d, false, nil
}

func remoteBotOfferBody(offer *orcarpc.ChatBotCreateOffer, text string) map[string]any {
	payload, _ := json.Marshal(offer)
	return map[string]any{"kind": "status", "text": text, "presentation": "turn-notice", "providerFrame": map[string]any{"provider": "orca", "kind": orcarpc.BotOfferDestinationFrame, "payload": map[string]any{"head": string(payload), "byteLength": len(payload), "digest": fmt.Sprintf("%x", sha256.Sum256(payload)), "truncated": false}}}
}

func strictOfferJSON(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil {
		return botErr("invalid_argument", "Invalid bot offer parameters.")
	}
	return nil
}

func (s *runtimeServer) botsRemoteOffer(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	p, _ := ctx.Value(rpcPrincipalKey{}).(*paired.Principal)
	if !s.isBotPermissionPersonCaller(ctx) || (method != "bots.offer.answer" && p != nil && p.Scope == "mobile") {
		return nil, botErr("forbidden", "Only the owner can answer bot offers in the app.")
	}
	if method == "bots.offer.answer" {
		return s.answerBotOffer(ctx, raw)
	}
	identity := s.currentIdentity()
	if identity == nil || !botOfferUUID.MatchString(identity.Descriptor.InstallationID) {
		return nil, botErr("invalid_argument", "Could not verify this installation.")
	}
	host := identity.Descriptor.InstallationID
	var state orcarpc.BotOfferState
	var create json.RawMessage
	r := &state.Reservation
	switch method {
	case "bots.offer.reserve":
		var req struct {
			Offer       orcarpc.BotOfferKey `json:"offer"`
			Destination string              `json:"destinationInstallationId"`
			Create      json.RawMessage     `json:"create"`
		}
		if err := strictOfferJSON(raw, &req); err != nil {
			return nil, err
		}
		r.Offer, r.SourceInstallationID, r.DestinationInstallationID = req.Offer, host, req.Destination
		create = req.Create
	case "bots.offer.reservation":
		if err := strictOfferJSON(raw, &r.Offer); err != nil {
			return nil, err
		}
	case "bots.offer.settle":
		if err := strictOfferJSON(raw, &state); err != nil {
			return nil, err
		}
		res := state.Result
		if res == nil || !(res.State == "abandoned" && res.BotID == "" || (res.State == "created" || res.State == "deleted") && strings.TrimSpace(res.BotID) != "") {
			return nil, botErr("invalid_argument", "Invalid bot offer receipt.")
		}
	case "bots.offer.create":
		var req struct {
			Reservation orcarpc.BotOfferReservation `json:"reservation"`
			Create      json.RawMessage             `json:"create"`
		}
		if err := strictOfferJSON(raw, &req); err != nil {
			return nil, err
		}
		*r, create = req.Reservation, req.Create
	case "bots.offer.lookup", "bots.offer.abandon":
		if err := strictOfferJSON(raw, r); err != nil {
			return nil, err
		}
	default:
		return nil, botErr("invalid_argument", "Unknown bot offer method.")
	}
	if strings.TrimSpace(r.Offer.BotID) == "" || strings.TrimSpace(r.Offer.OfferID) == "" || strings.TrimSpace(r.Offer.BotID) != r.Offer.BotID || strings.TrimSpace(r.Offer.OfferID) != r.Offer.OfferID {
		return nil, botErr("invalid_argument", "A bot and offer ID are required.")
	}
	source := method == "bots.offer.reserve" || method == "bots.offer.settle" || method == "bots.offer.reservation"
	if method != "bots.offer.reservation" {
		if !botOfferUUID.MatchString(r.SourceInstallationID) || !botOfferUUID.MatchString(r.DestinationInstallationID) || r.SourceInstallationID == r.DestinationInstallationID || source && r.SourceInstallationID != host || !source && r.DestinationInstallationID != host {
			return nil, botErr("invalid_argument", "This offer request names a different installation.")
		}
		if method != "bots.offer.reserve" {
			_, err := hex.DecodeString(r.Digest)
			if !botOfferUUID.MatchString(r.AttemptID) || len(r.Digest) != 64 || err != nil || strings.ToLower(r.Digest) != r.Digest {
				return nil, botErr("invalid_argument", "Invalid bot offer reservation.")
			}
		}
	}
	var params botCreateParams
	if method == "bots.offer.reserve" || method == "bots.offer.create" {
		var digest string
		var err error
		params, digest, err = parseRemoteBotCreate(create)
		if err != nil {
			return nil, err
		}
		if source {
			r.Digest = digest
		} else if r.Digest != digest {
			return nil, botErr("invalid_argument", "The bot details do not match the remote offer reservation.")
		}
	}
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	if source {
		return s.sourceBotOfferLocked(ctx, method, *r, state.Result)
	}
	return s.destinationBotOfferLocked(ctx, method, *r, &params)
}

// Use the same sorted-key, non-HTML-escaped JSON as Orca's migration serializer.
// Hash the wire object, not Go's zero-value-expanded create parameters.
func parseRemoteBotCreate(raw json.RawMessage) (botCreateParams, string, error) {
	var p botCreateParams
	var fields map[string]any
	bad := func() (botCreateParams, string, error) {
		return botCreateParams{}, "", botErr("invalid_argument", "Invalid remote bot details.")
	}
	if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(raw, &p) != nil {
		return bad()
	}
	for k, v := range fields {
		if v == nil && k != "avatar" {
			return bad()
		}
		switch k {
		case "name", "launch", "seed", "fromTemplate":
		case "agent", "permissionMode":
			if v == "" {
				return bad()
			}
		case "avatar":
			if v != nil {
				a, ok := v.(string)
				if !ok || a == "" || strings.HasPrefix(a, "upload:") || strings.HasPrefix(a, "mascot:") && !bundleMascot.MatchString(a) {
					return bad()
				}
			}
		case "avatarColor":
			if c, ok := v.(string); !ok || !bundleColor.MatchString(c) {
				return bad()
			}
		case "avatarOutfit":
			if !bundleOutfit.MatchString(p.AvatarOutfit) {
				return bad()
			}
		case "projectId":
			if strings.TrimSpace(p.ProjectID) == "" || len(p.ProjectID) > 256 {
				return bad()
			}
		case "templateNameShown":
			n, ok := v.(string)
			if _, err := validateBotName(n); !ok || err != nil {
				return bad()
			}
		default:
			return bad()
		}
	}
	name, err := validateBotName(p.Name)
	if err != nil || name == "" || p.Agent != "" && !isBotAgent(p.Agent) || p.PermissionMode != "" && !validBotPermissionMode(p.PermissionMode) {
		return bad()
	}
	p.Name = name
	if p.Agent == "" {
		p.Agent = botAgents[0]
	}
	if l, ok := fields["launch"]; ok {
		if _, err := parseBotLaunchValue(l); err != nil {
			return bad()
		}
	}
	if seed := p.Seed; seed != nil {
		if strings.TrimSpace(seed.Purpose) == "" || utf8.RuneCountInString(seed.Purpose) > 1000 || utf8.RuneCountInString(seed.Watches) > 300 || utf8.RuneCountInString(seed.Does) > 500 || utf8.RuneCountInString(seed.Reports) > 200 || len(seed.Automations) > 3 || len(seed.TemplateID) > 64 {
			return bad()
		}
		for _, a := range seed.Automations {
			if strings.TrimSpace(a) == "" || utf8.RuneCountInString(a) > 200 {
				return bad()
			}
		}
	}
	if _, ok := fields["fromTemplate"]; ok {
		var template struct {
			ID     string   `json:"id"`
			Skills []string `json:"skills"`
		}
		b, _ := json.Marshal(fields["fromTemplate"])
		if strictOfferJSON(b, &template) != nil || template.ID == "" || len(template.ID) > 64 || template.Skills == nil || len(template.Skills) > 32 {
			return bad()
		}
		for _, skill := range template.Skills {
			if skill == "" || len(skill) > 64 {
				return bad()
			}
		}
		if t := bottemplates.Find(template.ID); t != nil {
			p.TemplateID = t.ID
			p.OmitSkill = !slices.Contains(template.Skills, t.Skill)
		} else if p.Seed != nil {
			p.Seed.TemplateID = ""
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fields); err != nil {
		return bad()
	}
	return p, fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSuffix(b.Bytes(), []byte("\n")))), nil
}
