package orcadserver

// Importing an exported bot makes a new bot from a zip (package botbundle) that may come from anyone.
// Every setting is checked as if typed by hand, and nothing in it starts by itself: automations come
// in turned off, a command's tool waits for the owner's approval, look around stays off, and how much
// the bot may do without asking is this computer's default.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/botbundle"
	"github.com/dacsang97/gorca/internal/bottemplates"
)

var (
	bundleMascot = regexp.MustCompile(`^mascot:[A-Za-z0-9_-]{1,40}$`)
	bundleColor  = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	bundleOutfit = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
)

// botsImportBundle takes a zip in pieces: {size, data} starts one and answers its uploadId, then
// {uploadId, offset, data} goes on. The last piece makes the bot.
func (s *runtimeServer) botsImportBundle(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		UploadID string `json:"uploadId"`
		Size     int    `json:"size"`
		Offset   int    `json:"offset"`
		Data     []byte `json:"data"` // base64
	}
	if json.Unmarshal(raw, &p) != nil || len(p.Data) == 0 || len(p.Data) > botbundle.ChunkBytes {
		return nil, botErr("invalid_argument", "A bot file comes in pieces: {size, data}, then {uploadId, offset, data}")
	}
	if p.UploadID == "" {
		if p.Size <= 0 || p.Size > botbundle.MaxZipBytes {
			return nil, bundleErr(botbundle.ErrTooLarge)
		}
		p.UploadID = s.botTransfers.add(&botTransfer{size: p.Size})
	}
	var zip []byte
	received := 0
	err := s.botTransfers.with(p.UploadID, func(x *botTransfer) (bool, error) {
		if p.Offset != len(x.data) || len(x.data)+len(p.Data) > x.size {
			return false, botErr("invalid_argument", "The bot file did not arrive whole. Try again.")
		}
		x.data = append(x.data, p.Data...)
		received = len(x.data)
		if received == x.size {
			zip = x.data
		}
		return zip == nil, nil
	})
	if err != nil {
		return nil, err
	}
	if zip == nil {
		return map[string]any{"uploadId": p.UploadID, "received": received}, nil
	}
	bundle, err := botbundle.Read(zip)
	if err != nil {
		return nil, bundleErr(err)
	}
	return s.createBotFromBundle(ctx, bundle)
}

func (s *runtimeServer) createBotFromBundle(ctx context.Context, bundle botbundle.Bundle) (any, error) {
	b, seeded, notes, err := s.botFromBundle(bundle)
	if err != nil {
		return nil, err
	}
	if err := s.saveImportedBundle(ctx, b, seeded); err != nil {
		return nil, err
	}
	// The bot is here now; what cannot come along is told, not a reason to fail.
	id := botString(b, "id")
	notes = append(notes, s.importBundleTools(ctx, id, bundle.Tools)...)
	notes = append(notes, s.importBundleAutomations(ctx, id, bundle.Automations)...)
	if notes == nil {
		notes = []string{}
	}
	return map[string]any{"bot": redactSensitiveRPCValue(b), "notes": notes}, nil
}

// botFromBundle is the new bot's record and home files, and notes on settings this computer can't take.
func (s *runtimeServer) botFromBundle(bundle botbundle.Bundle) (botRecord, map[string][]byte, []string, error) {
	var notes []string
	in := bundle.Bot
	name, err := validateBotName(in.Name)
	if err != nil || name == "" {
		return nil, nil, nil, botErr("invalid_argument", "The exported bot has no name GOrca can use")
	}
	now := nowMillis()
	b := botRecord{
		"id": newBotID(), "name": name, "hostId": "local", "agent": in.Agent, "avatar": nil, "paused": false,
		"notifications": map[string]any{}, "members": []any{}, "slack": nil, "linear": nil, "github": nil,
		"chatSessionId": nil, "firstRun": false, "createdAt": now, "updatedAt": now, botHomeOriginKey: "gorca",
	}
	if !isBotAgent(in.Agent) {
		b["agent"], in.Launch = botAgents[0], nil
		notes = append(notes, "Its agent is not one bots run on here, so it runs on "+botAgentLabel(botAgents[0])+".")
	}
	if in.Launch != nil {
		opts := map[string]any{}
		for k, v := range in.Launch.Options {
			opts[k] = v
		}
		launch, lErr := parseBotLaunchValue(map[string]any{"model": in.Launch.Model, "options": opts})
		if lErr == nil {
			launch, lErr = reconcileBotLaunchCatalog(s.agentSessions, botString(b, "agent"), launch, true)
		}
		if lErr != nil {
			notes = append(notes, "Its model is not offered here, so it uses your default.")
		} else {
			writeBotLaunch(b, launch)
		}
	}
	notify := b["notifications"].(map[string]any)
	for _, k := range botNotificationKeys {
		on, given := in.Notifications[k]
		notify[k] = on || !given
	}
	switch d := in.ItemsStale.(type) {
	case string:
		if d == "never" {
			b["itemsStale"] = d
		}
	case float64:
		if d >= 1 && d <= 36500 && d == float64(int(d)) {
			b["itemsStale"] = d
		}
	}
	if t := in.TidyUp; t != nil {
		set := map[string]any{"on": t.On, "every": t.Every, "at": t.At}
		if checkTidyUpSetting(set) == nil {
			// Only times from now on run, as when the owner turns it on.
			set["since"], set["atSince"] = float64(now), float64(now)
			b["tidyUp"] = set
		}
	}
	if l := in.LookAround; l != nil {
		if set, lErr := checkLookAroundSetting(map[string]any{"on": false, "every": l.Every, "weekdaysOnly": l.WeekdaysOnly, "focus": l.Focus}, lookAroundSettingOf(nil)); lErr == nil {
			b["lookAround"] = set
		}
	}
	if bottemplates.Find(in.TemplateID) != nil {
		b["templateId"] = in.TemplateID
	}
	if bundleMascot.MatchString(in.Avatar) {
		b["avatar"] = in.Avatar
	}
	if bundleColor.MatchString(in.AvatarColor) {
		b["avatarColor"] = in.AvatarColor
	}
	if bundleOutfit.MatchString(in.AvatarOutfit) {
		b["avatarOutfit"] = in.AvatarOutfit
	}
	seeded := map[string][]byte{}
	for name, data := range bundle.Files {
		if name != botbundle.AvatarName {
			seeded[name] = data
			continue
		}
		pic, pErr := decodeBotAvatar(data)
		if pErr != nil {
			notes = append(notes, "Its picture could not be read.")
			continue
		}
		seeded[botAvatarFile], b["avatar"] = pic, botAvatarVersion(pic)
	}
	return b, seeded, notes, nil
}

// saveImportedBundle saves the bot, under a free name if another bot has its own.
func (s *runtimeServer) saveImportedBundle(ctx context.Context, b botRecord, seeded map[string][]byte) error {
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		return err
	}
	base := []rune(botString(b, "name"))
	for n := 2; botNameTaken(bots, botString(b, "name"), ""); n++ {
		suffix := fmt.Sprintf(" %d", n)
		b["name"] = strings.TrimSpace(string(base[:min(len(base), botNameMaxLength-len(suffix))])) + suffix
	}
	root, err := s.botsRoot()
	if err != nil {
		return err
	}
	if err := s.homeAndSaveBotLocked(ctx, root, b, seeded, true); err != nil {
		return err
	}
	if refreshed, rErr := s.readBots(ctx); rErr == nil {
		s.refreshBotSenderCache(refreshed)
	}
	return nil
}

func (s *runtimeServer) importBundleTools(ctx context.Context, botID string, tools []botbundle.Tool) []string {
	var notes []string
	_, home, _, _ := s.botHomeOf(ctx, botID)
	parsed := make([]botTool, len(tools))
	refused := make([]error, len(tools))
	var probes sync.WaitGroup
	for i, in := range tools {
		if botbundle.ToolSecret(in) {
			refused[i] = botErr("invalid_argument", "its address or command may hold a secret")
			continue
		}
		cfg := toolConfig{URL: in.URL}
		if in.URL == "" && len(in.Command) > 0 {
			cfg.Command, cfg.Args = in.Command[0], in.Command[1:]
		}
		raw, _ := json.Marshal(cfg)
		t, _, err := botToolFromConfig(raw, in.Name)
		if err == nil && !t.remote() {
			if why := toolCommandRefusal(t.Command[0], home); why != "" {
				err = botErr("invalid_argument", why)
			}
		}
		if refused[i] = err; err != nil {
			continue
		}
		t.BotID, t.Version, t.AddedAt, t.Pending = botID, 1, time.Now().UnixMilli(), !t.remote()
		parsed[i] = t
		if t.remote() {
			probes.Go(func() { parsed[i].NeedsSignIn = probeNeedsSignIn(ctx, t.URL) })
		}
	}
	probes.Wait()
	for i, in := range tools {
		err := refused[i]
		if err == nil {
			err = s.insertBotTool(ctx, parsed[i])
		}
		switch {
		case err != nil:
			notes = append(notes, fmt.Sprintf("Tool %s was not added: %s", in.Name, botsRPCError(err).Message))
		case parsed[i].Pending && len(in.EnvNames) > 0:
			notes = append(notes, fmt.Sprintf("Tool %s waits for your approval and needs %s.", in.Name, strings.Join(in.EnvNames, ", ")))
		case parsed[i].Pending:
			notes = append(notes, fmt.Sprintf("Tool %s waits for your approval.", in.Name))
		case parsed[i].NeedsSignIn:
			notes = append(notes, fmt.Sprintf("Tool %s needs you to sign in.", in.Name))
		}
	}
	return notes
}

// importBundleAutomations adds the automations turned off. It runs without botsMu, which the
// automations lock is never taken under.
func (s *runtimeServer) importBundleAutomations(ctx context.Context, botID string, autos []botbundle.Automation) []string {
	if len(autos) == 0 {
		return nil
	}
	var notes []string
	svc := s.ensureAutomations()
	added := 0
	for _, a := range autos {
		if a.RunsIn != "chat" {
			a.RunsIn = "new"
		}
		if a.ResultsTo != "none" {
			a.ResultsTo = "chat"
		}
		params := map[string]any{
			"name": a.Name, "prompt": a.Prompt, "rrule": a.RRule, "enabled": false,
			"bot": map[string]any{"botId": botID, "runsIn": a.RunsIn, "resultsTo": a.ResultsTo},
		}
		if a.DTStart > 0 {
			params["dtstart"] = a.DTStart
		}
		if a.Timezone != "" {
			params["timezone"], params["timezoneExplicit"] = a.Timezone, true
		}
		if a.MissedRunGraceMinutes > 0 {
			params["missedRunGraceMinutes"] = a.MissedRunGraceMinutes
		}
		if a.RunTimeoutMinutes != nil {
			params["runTimeoutMinutes"] = *a.RunTimeoutMinutes
		}
		var fields map[string]json.RawMessage
		raw, _ := json.Marshal(params)
		_ = json.Unmarshal(raw, &fields)
		if botImportHasSecret([]byte(a.Prompt)) {
			notes = append(notes, fmt.Sprintf("Automation %s was not added: it may hold a secret.", a.Name))
		} else if _, err := svc.handleBotCreate(ctx, rpcPrincipalOf(ctx), fields); err != nil {
			notes = append(notes, fmt.Sprintf("Automation %s was not added: %s", a.Name, err.Message))
		} else {
			added++
		}
	}
	if added > 0 {
		notes = append(notes, "Its automations are off until you turn them on.")
	}
	return notes
}
