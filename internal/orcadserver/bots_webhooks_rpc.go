package orcadserver

// webhooks.* (P8), Orca's method names and shapes. The owner (Orca's app, or this computer's shell
// with no agent or worker behind the call) does everything; a bot's own chat lists, reads, checks,
// pauses and deletes its hooks; only the owner reveals, rotates or sets a secret, or moves the
// listener. No result here carries a key except webhooks.reveal and a generated webhooks.secret.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type webhookParams struct {
	HookID            string          `json:"hookId"`
	CallID            string          `json:"callId"`
	BotID             string          `json:"botId"`
	Bot               string          `json:"bot"`
	Paused            *bool           `json:"paused"`
	StopNow           bool            `json:"stopNow"`
	Secret            string          `json:"secret"`
	Generate          bool            `json:"generate"`
	Filters           json.RawMessage `json:"filters"`
	On                string          `json:"on"`
	Bind              string          `json:"bind"`
	PlainKeys         *bool           `json:"plainKeys"`
	AllowOtherAddress *bool           `json:"allowOtherAddress"`
	CallerToolToken   string          `json:"callerToolToken"`
}

func (s *runtimeServer) dispatchWebhooksDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	if !s.botsEnabled(ctx) {
		switch req.Method {
		case "webhooks.list":
			return map[string]any{"hooks": []any{}}, nil, true
		case "webhooks.calls":
			return map[string]any{"calls": []any{}}, nil, true
		}
		return nil, errBotsDisabled(), true
	}
	var p webhookParams
	_ = json.Unmarshal(req.Params, &p)
	var out any
	var err error
	switch req.Method {
	case "webhooks.cloudTargets", "webhooks.cloudDeliver":
		out, err = s.desktopWebhooks(ctx, req.Method, req.Params)
	case "webhooks.list":
		out, err = s.webhooksList(ctx, req.Params, p)
	case "webhooks.card":
		out, err = s.webhookCard(ctx, req.Params, p)
	case "webhooks.calls":
		out, err = s.webhookCalls(ctx, req.Params, p)
	case "webhooks.call":
		out, err = s.webhookCallShow(ctx, req.Params, p)
	case "webhooks.check":
		out, err = s.webhookCheck(ctx, req.Params, p)
	case "webhooks.sample":
		out, err = s.webhookSample(ctx, req.Params, p)
	case "webhooks.pause":
		out, err = s.webhookPause(ctx, req.Params, p)
	case "webhooks.delete":
		out, err = s.webhookDelete(ctx, req.Params, p)
	case "webhooks.rotate":
		out, err = s.webhookRotate(ctx, req.Params, p)
	case "webhooks.secret":
		out, err = s.webhookSetSecret(ctx, req.Params, p)
	case "webhooks.reveal":
		out, err = s.webhookReveal(ctx, req.Params, p)
	case "webhooks.listener":
		out, err = s.webhookListenerRPC(ctx, req.Params, p)
	default:
		return nil, errNotSupportedYet(req.Method), true
	}
	return wrapBots(out, err)
}

// errWebhookAppOnly: seeing or setting a key, and moving the listener, are done in Orca's app
// (a paired device), never from a shell an agent could reach.
func errWebhookAppOnly() error {
	return botErr("forbidden", "Only the owner sees or sets a webhook's key or moves the webhook listener. "+appOnlyGuidance)
}

// webhookAppCall: the call comes from Orca's app.
func webhookAppCall(ctx context.Context) bool { return rpcPrincipalOf(ctx) != nil }

// webhookAccess is the hook a call names, when the caller may use it: the owner, or (unless
// ownerOnly) the hook's bot's own chat.
func (s *runtimeServer) webhookAccess(ctx context.Context, raw json.RawMessage, p webhookParams, ownerOnly bool) (webhookRow, error) {
	if !webhookHookIDText.MatchString(p.HookID) {
		return webhookRow{}, botErr("invalid_argument", "Missing hook id")
	}
	row, err := s.webhookRowOf(ctx, p.HookID)
	if err != nil {
		return row, err
	}
	if !ownerOnly && strings.TrimSpace(p.CallerToolToken) != "" {
		if bot, _ := s.botOfCallerToken(p.CallerToolToken); bot != "" && bot == row.BotID {
			return row, nil
		}
		return row, botErr("forbidden", "A bot uses only its own webhooks")
	}
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		if ownerOnly {
			return row, botErr("forbidden", "Only the owner sees or changes a webhook's key, in Orca")
		}
		return row, err
	}
	return row, nil
}

func (s *runtimeServer) webhookSummary(ctx context.Context, row webhookRow) map[string]any {
	auto, rule, ok := s.webhookAutomation(ctx, row)
	state := "live"
	url := s.webhookCloudURL(row.HookID)
	if url == "" {
		url = s.webhookURL(row.HookID)
	}
	switch {
	case !ok:
		state = "orphaned"
	case !auto.Enabled:
		state = "paused"
	case url == "":
		state = "pending"
	}
	var lastCall any
	if db, err := s.botItemsDB(); err == nil {
		var at int64
		var st string
		var sig bool
		if db.QueryRowContext(ctx, `SELECT received_at, state, signature_valid FROM webhook_calls WHERE hook_id = ? ORDER BY received_at DESC LIMIT 1`, row.HookID).Scan(&at, &st, &sig) == nil {
			lastCall = map[string]any{"at": at, "state": st, "signatureValid": sig}
		}
	}
	sec, _ := s.webhookSecret(row.HookID)
	var prevUntil any
	if sec.Previous != "" && sec.PreviousUntil > time.Now().UnixMilli() {
		prevUntil = sec.PreviousUntil
	}
	filters := map[string]any{}
	resultsTo := any("chat")
	if ok {
		if rule.Where != nil {
			filters["where"] = rule.Where
		}
		if rule.TextContains != "" {
			filters["textContains"] = rule.TextContains
		}
		if rule.Pick != nil {
			filters["pick"] = rule.Pick
		}
		if rule.SubjectFrom != "" {
			filters["subjectFrom"] = rule.SubjectFrom
		}
		if rule.Subject != "" {
			filters["subject"] = rule.Subject
		}
		if t := auto.botTarget(); t != nil {
			resultsTo = t.ResultsTo
		}
	}
	return map[string]any{
		"hookId": row.HookID, "botId": row.BotID, "automationId": row.AutomationID, "state": state,
		"url": url, "adapter": nil, "lastCall": lastCall, "host": "online", "automationName": auto.Name,
		"deletesAutomation": ok && webhookOnlyStart(auto), "resultsTo": resultsTo, "filters": filters,
		"pendingCalls": 0, "keyGeneration": sec.Generation, "previousKeyExpiresAt": prevUntil,
		"listenerError": s.webhookListenError(), "listenerNote": webhookListenerNote(s.webhookListenerConfig(ctx)),
	}
}

// webhookOnlyStart: nothing but its webhook starts the automation.
func webhookOnlyStart(a Automation) bool {
	return !a.hasBotSchedule() && a.onceWait() == nil && len(a.githubTriggers()) == 0 && len(a.discordTriggers()) == 0
}

func (s *runtimeServer) webhooksList(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	b, _, err := s.botTarget(ctx, raw)
	if err != nil {
		return nil, err
	}
	botID := botString(b, "id")
	hooks, err := s.visibleWebhookRows(ctx, raw, p, botID)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, r := range hooks {
		out = append(out, s.webhookSummary(ctx, r))
	}
	return map[string]any{"hooks": out}, nil
}

func (s *runtimeServer) visibleWebhookRows(ctx context.Context, raw json.RawMessage, p webhookParams, botID string) ([]webhookRow, error) {
	if caller, _ := s.botOfCallerToken(p.CallerToolToken); caller == "" {
		if _, err := s.itemOwnerCall(ctx, raw); err != nil {
			return nil, err
		}
	} else if caller != botID {
		return nil, botErr("forbidden", "A bot lists only its own webhooks")
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT hook_id, bot_id, automation_id, created_at FROM webhooks WHERE bot_id = ? ORDER BY created_at`, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hooks []webhookRow
	for rows.Next() {
		var r webhookRow
		if err := rows.Scan(&r.HookID, &r.BotID, &r.AutomationID, &r.CreatedAt); err != nil {
			return nil, err
		}
		hooks = append(hooks, r)
	}
	return hooks, rows.Err()
}

func (s *runtimeServer) webhookCard(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	row, err := s.webhookAccess(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	return s.webhookSummary(ctx, row), nil
}

func (s *runtimeServer) webhookCalls(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	row, err := s.webhookAccess(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	type entry struct {
		at  int64
		row map[string]any
	}
	var all []entry
	rows, err := db.QueryContext(ctx, `SELECT call_id, received_at, state, sample, COALESCE(run_id, ''), COALESCE(reason, '') FROM webhook_calls WHERE hook_id = ? ORDER BY received_at DESC`, row.HookID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, st, runID, reason string
		var at int64
		var sample bool
		if rows.Scan(&id, &at, &st, &sample, &runID, &reason) != nil {
			continue
		}
		r := map[string]any{"kind": "call", "callId": id, "receivedAt": at, "state": st}
		if sample {
			r["sample"] = true
		}
		if runID != "" {
			r["runId"] = runID
		}
		if reason != "" {
			r["reason"] = reason
		}
		all = append(all, entry{at, r})
	}
	_ = rows.Close()
	rows, err = db.QueryContext(ctx, `SELECT minute, kind, count FROM webhook_refusals WHERE hook_id = ? ORDER BY minute DESC LIMIT 100`, row.HookID)
	if err == nil {
		for rows.Next() {
			var minute int64
			var kind string
			var n int
			if rows.Scan(&minute, &kind, &n) == nil {
				all = append(all, entry{minute, map[string]any{"kind": kind, "minute": minute, "count": n}})
			}
		}
		_ = rows.Close()
	}
	for i := 1; i < len(all); i++ {
		for j := i; j > 0 && all[j].at > all[j-1].at; j-- {
			all[j], all[j-1] = all[j-1], all[j]
		}
	}
	out := []any{}
	for _, e := range all {
		out = append(out, e.row)
	}
	return map[string]any{"calls": out}, nil
}

func (s *runtimeServer) webhookCallShow(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	row, err := s.webhookAccess(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	if !webhookCallIDText.MatchString(p.CallID) {
		return nil, botErr("invalid_argument", "Missing call id")
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	var body []byte
	var st string
	err = db.QueryRowContext(ctx, `SELECT body, state FROM webhook_calls WHERE hook_id = ? AND call_id = ?`, row.HookID, p.CallID).Scan(&body, &st)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, botErr("not_found", "No such call")
	}
	if err != nil {
		return nil, err
	}
	if body == nil {
		return map[string]any{"callId": p.CallID, "text": "Orca kept no body for this call (" + st + ").", "ignored": true}, nil
	}
	return map[string]any{"callId": p.CallID, "text": quotePersonText(string(body))}, nil
}

func (s *runtimeServer) webhookCheck(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	row, err := s.webhookAccess(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	var rule webhookTrigger
	if spec := strings.TrimSpace(p.On); spec != "" {
		w, e := parseWebhookOnSpec(spec)
		if e == nil {
			e = checkWebhookTrigger(&w)
		}
		if e != nil {
			return nil, botErr(e.Code, e.Message)
		}
		rule = w
	} else if rawJSONSet(p.Filters) {
		if json.Unmarshal(p.Filters, &rule) != nil {
			return nil, botErr("invalid_argument", "Malformed filters")
		}
		rule.Source, rule.Event = "webhook", "call"
		if e := checkWebhookTrigger(&rule); e != nil {
			return nil, botErr(e.Code, e.Message)
		}
	} else if _, r, ok := s.webhookAutomation(ctx, row); ok {
		rule = *r
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT body, state FROM webhook_calls WHERE hook_id = ? AND sample = 0`, row.HookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matched, unmatched, unknown, ignored := 0, 0, 0, 0
	for rows.Next() {
		var body []byte
		var st string
		if rows.Scan(&body, &st) != nil {
			continue
		}
		switch {
		case body == nil:
			unknown++
			if st == "ignored" {
				ignored++
			}
		case webhookMatches(rule, body):
			matched++
		default:
			unmatched++
		}
	}
	return map[string]any{"matched": matched, "unmatched": unmatched, "unknown": unknown, "ignored": ignored}, nil
}

func (s *runtimeServer) webhookSample(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	row, err := s.webhookAccess(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	body := []byte(`{"sample":true,"note":"A sample call from the hook's card."}`)
	callID, st, _ := s.takeWebhookCall(ctx, row, body, false, true)
	return map[string]any{"callId": callID, "state": st}, nil
}

// webhookPause pauses or resumes the hook's automation, and so the hook.
func (s *runtimeServer) webhookPause(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	row, err := s.webhookAccess(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	if p.Paused == nil {
		return nil, botErr("invalid_argument", "Missing paused")
	}
	if err := s.editWebhookAutomation(ctx, row, p, func(a *Automation) bool { a.Enabled = !*p.Paused; return true }); err != nil {
		return nil, err
	}
	return s.webhookSummary(ctx, row), nil
}

// webhookDelete deletes the hook; its automation goes too when nothing else starts it.
func (s *runtimeServer) webhookDelete(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	row, err := s.webhookAccess(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	deleted := false
	err = s.editWebhookAutomation(ctx, row, p, func(a *Automation) bool {
		if webhookOnlyStart(*a) {
			deleted = true
			return false
		}
		var keep onRules
		keep.github = a.githubTriggers()
		keep.discord = a.discordTriggers()
		a.On = keep.marshal()
		return true
	})
	if err != nil && !errors.Is(err, errWebhookOrphan) {
		return nil, err
	}
	s.dropWebhookHook(ctx, row.HookID)
	return map[string]any{"deleted": true, "automationDeleted": deleted}, nil
}

var errWebhookOrphan = errors.New("webhook's automation is gone")

// editWebhookAutomation changes the hook's automation; false from edit removes it.
func (s *runtimeServer) editWebhookAutomation(ctx context.Context, row webhookRow, p webhookParams, edit func(*Automation) bool) error {
	store := s.catalog.currentStore()
	svc := s.ensureAutomations()
	if store == nil || svc == nil {
		return errBotsStoreUnavailable
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	found := false
	err := mutateAutomationsInStore(ctx, store, store.ActiveProfileID(), true, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		out := autos[:0:0]
		for _, a := range autos {
			if a.ID == row.AutomationID {
				if w := a.webhookTrigger(); w != nil && w.hookID() == row.HookID {
					if threadTarget(a) && strings.TrimSpace(p.CallerToolToken) != "" {
						return nil, nil, false, false, botErr("forbidden", "Only the owner can change an automation that posts replies.")
					}
					found = true
					a.UpdatedAt = max(time.Now().UnixMilli(), a.UpdatedAt+1)
					if !edit(&a) {
						continue
					}
				}
			}
			out = append(out, a)
		}
		return out, runs, found, false, nil
	})
	if err == nil && !found {
		return errWebhookOrphan
	}
	s.emitAutomationsChanged(toChangeSelector(AutomationListItemSelector{Kind: "self"}), "mutation")
	return err
}

func (s *runtimeServer) webhookRotate(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	row, err := s.webhookAccess(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	gen := 0
	err = s.editWebhookSecret(row.HookID, func(e *webhookSecretEntry, _ bool) bool {
		e.Previous, e.PreviousUntil = e.Secret, time.Now().Add(webhookRotateOverlap).UnixMilli()
		if p.StopNow {
			e.Previous, e.PreviousUntil = "", 0
		}
		e.Secret = newWebhookSecret()
		e.Generation++
		gen = e.Generation
		return true
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"cancelledCalls": 0, "keyGeneration": gen}, nil
}

// webhookSetSecret sets a pasted secret, or generates one and shows it this once.
func (s *runtimeServer) webhookSetSecret(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	if !webhookAppCall(ctx) {
		return nil, errWebhookAppOnly()
	}
	row, err := s.webhookAccess(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	if err := s.confirmOwnerAction(ctx, rpcPrincipalOf(ctx), "GOrca: set a webhook key", "set the key of webhook "+row.HookID, "Set a new key for webhook "+row.HookID+"."); err != nil {
		return nil, err
	}
	secret := strings.TrimSpace(p.Secret)
	switch {
	case p.Generate && secret != "":
		return nil, botErr("invalid_argument", "Paste a secret or generate one, not both")
	case p.Generate:
		secret = newWebhookSecret()
	case len(secret) < webhookPastedSecretMn:
		return nil, botErr("invalid_argument", fmt.Sprintf("A webhook secret is at least %d characters", webhookPastedSecretMn))
	}
	if err := s.editWebhookSecret(row.HookID, func(e *webhookSecretEntry, _ bool) bool {
		e.Previous, e.PreviousUntil = "", 0
		e.Secret = secret
		e.Generation++
		return true
	}); err != nil {
		return nil, err
	}
	if p.Generate {
		return map[string]any{"secret": secret}, nil
	}
	return map[string]any{}, nil
}

// webhookReveal is the key and URL, on the owner's click only.
func (s *runtimeServer) webhookReveal(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	if !webhookAppCall(ctx) {
		return nil, errWebhookAppOnly()
	}
	row, err := s.webhookAccess(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	sec, ok := s.webhookSecret(row.HookID)
	if !ok {
		return nil, botErr("webhook_not_found", "No such webhook")
	}
	if err := s.confirmOwnerAction(ctx, rpcPrincipalOf(ctx), "GOrca: show a webhook key", "show the key of webhook "+row.HookID, "Show the key of webhook "+row.HookID+"."); err != nil {
		return nil, err
	}
	return map[string]any{"key": sec.Secret, "url": s.webhookURL(row.HookID)}, nil
}

// webhookListenerRPC reads or (with bind/plainKeys) sets where the listener binds; owner only.
func (s *runtimeServer) webhookListenerRPC(ctx context.Context, raw json.RawMessage, p webhookParams) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	c := s.webhookListenerConfig(ctx)
	if p.Bind != "" || p.PlainKeys != nil || p.AllowOtherAddress != nil {
		if !webhookAppCall(ctx) {
			return nil, errWebhookAppOnly()
		}
		if p.AllowOtherAddress != nil {
			c.AllowOther = *p.AllowOtherAddress
		}
		if p.Bind != "" {
			c.Bind = p.Bind
		}
		if p.PlainKeys != nil {
			c.PlainKeys = *p.PlainKeys
		}
		if err := checkWebhookListenerConfig(c); err != nil {
			return nil, err
		}
		if !webhookBindLoopback(c.Bind) {
			if err := s.confirmOwnerAction(ctx, rpcPrincipalOf(ctx), "GOrca: open the webhook listener", "webhook listener at "+c.Bind, "Let the webhook listener take calls at "+c.Bind+", beyond this computer."); err != nil {
				return nil, err
			}
		}
		if err := s.saveWebhookListenerConfig(ctx, c); err != nil {
			return nil, err
		}
		s.ensureWebhookListener(ctx)
	}
	running, why := "", ""
	w := s.webhooks()
	w.lmu.Lock()
	if w.server != nil {
		running = w.server.baseURL()
	}
	why = w.listenErr
	w.lmu.Unlock()
	return map[string]any{
		"bind": c.Bind, "plainKeys": c.PlainKeys, "loopback": webhookBindLoopback(c.Bind),
		"tailnet": webhookBindTailnet(c.Bind), "allowOtherAddress": c.AllowOther, "url": running, "error": why,
	}, nil
}

// webhookListenError is why the listener is not up, for the card ("" when it is, or nothing tried).
func (s *runtimeServer) webhookListenError() string {
	w := s.webhooks()
	w.lmu.Lock()
	defer w.lmu.Unlock()
	return w.listenErr
}
