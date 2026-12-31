package orcadserver

// Bot automations (P6): an automation that runs as a bot, in one of its chats, on a schedule or
// once (--once, with --by for a reminder or deadline). A run is an unattended turn in a new chat
// in the bot's home, its Home Chat, or a chat it names; the turn is put in the chat the way P3's
// mail is (submitted, or queued behind a running turn under the session's turn mutex). A wait is
// removed by the scheduler once its one run has finished. Event triggers (--on) come with P7/P8.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	// Orca's EVENT_ONLY_SCHEDULE. The anchor, not the midnight rule, marks an absent schedule.
	botEventOnlyRRule   = "FREQ=DAILY;BYHOUR=0;BYMINUTE=0"
	botEventOnlyDTStart = int64(253370764800000) // 9999-01-01T00:00:00Z

	botWaitExpiry      = 7 * 24 * time.Hour   // a wait with no --by runs once, then, after this
	botWaitMaxDeadline = 365 * 24 * time.Hour // the furthest --by may be
	// A wait whose run was skipped (its bot paused, say) tries again after this.
	botWaitRetryAfter = 5 * time.Minute
)

// botAutomationsMax bounds one bot's automations, so a looping chat can't flood the scheduler.
const botAutomationsMax = 50

const (
	botAutomationNameMax   = 200
	botAutomationPromptMax = 64 << 10
	// botChatScheduleFloor: a schedule a bot's chat sets runs at most this often.
	botChatScheduleFloor = 15 * time.Minute
)

// errBotChatCapped: the chat ran its unattended turns for the hour; the run waits.
var errBotChatCapped = errors.New("bot chat capped")

// errBotRunInterrupted marks a run orcad's restart cut off: it doesn't spend a wait's one run.
const botRunInterrupted = "runInterrupted"

// checkBotAutomationText bounds an automation's name (one line) and prompt.
func checkBotAutomationText(name, prompt *string) *orcarpc.RPCError {
	if name != nil && (len([]rune(*name)) > botAutomationNameMax || strings.ContainsAny(*name, "\r\n")) {
		return rpcError("invalid_argument", fmt.Sprintf("An automation's name is one line of at most %d characters", botAutomationNameMax))
	}
	if prompt != nil && len(*prompt) > botAutomationPromptMax {
		return rpcError("invalid_argument", "An automation's prompt is at most 64 KB; put longer instructions in a file in your home and name it")
	}
	return nil
}

// checkBotChatSchedule: a schedule a bot's chat sets leaves at least botChatScheduleFloor between
// runs, over its next occurrences.
func checkBotChatSchedule(rrule string, dtstart int64, tz string) *orcarpc.RPCError {
	at := time.Now().UnixMilli()
	prev := int64(0)
	for i := 0; i < 12; i++ {
		next, err := NextAutomationOccurrenceAfter(rrule, dtstart, at, tz)
		if err != nil || next <= 0 {
			return nil
		}
		if prev > 0 && next-prev < botChatScheduleFloor.Milliseconds() {
			return rpcError("invalid_argument", "An automation a bot makes runs at most every 15 minutes; pick a slower schedule")
		}
		prev, at = next, next
	}
	return nil
}

var errBotAutomationsFull = errors.New("bot automations full")

// errBotPrecheck: a precheck is a shell command that runs outside the agent and its permission
// mode, so only the owner sets one.
func errBotPrecheck() *orcarpc.RPCError {
	return rpcError("forbidden", "A precheck runs a shell command outside any permission mode. "+appOnlyGuidance)
}

// automationBotTarget is Orca's AutomationBotTarget.
type automationBotTarget struct {
	BotID       string                   `json:"botId"`
	RunsIn      string                   `json:"runsIn"`
	Chat        *automationBotChat       `json:"chat,omitempty"`
	AgentSetup  *automationBotAgentSetup `json:"agentSetup,omitempty"`
	ResultsTo   string                   `json:"resultsTo"`
	LetBotReact *bool                    `json:"letBotReact,omitempty"`
}

type automationBotChat struct {
	SessionID  string `json:"sessionId"`
	Title      string `json:"title,omitempty"`
	HomeIfGone bool   `json:"homeIfGone,omitempty"`
}

type automationOnce struct {
	By *int64 `json:"by,omitempty"`
}

func rawJSONSet(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && string(t) != "null"
}

func rawJSONEventsSet(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return rawJSONSet(t) && string(t) != "[]"
}

// botTarget is the automation's bot target, or nil for a project automation (or one GOrca can't read).
func (a Automation) botTarget() *automationBotTarget {
	if !rawJSONSet(a.Bot) {
		return nil
	}
	var t automationBotTarget
	if json.Unmarshal(a.Bot, &t) != nil || t.BotID == "" {
		return nil
	}
	return &t
}

func (a Automation) isBotAutomation() bool { return rawJSONSet(a.Bot) }

// onceWait is the automation's wait, or nil when it is not one.
func (a Automation) onceWait() *automationOnce {
	if !rawJSONSet(a.Once) {
		return nil
	}
	var o automationOnce
	if json.Unmarshal(a.Once, &o) != nil {
		return &automationOnce{}
	}
	return &o
}

// onceDueAt is when a wait runs: its deadline, or its expiry without one (Orca's onceDueAt).
func (a Automation) onceDueAt() (int64, bool) {
	o := a.onceWait()
	if o == nil {
		return 0, false
	}
	if o.By != nil {
		return *o.By, true
	}
	return a.CreatedAt + botWaitExpiry.Milliseconds(), true
}

// parseBotTarget checks a bot target from a client. A results place GOrca can't post to (a thread,
// a Slack channel, a Linear issue) is refused rather than dropped.
func parseBotTarget(raw json.RawMessage) (automationBotTarget, *orcarpc.RPCError) {
	var t automationBotTarget
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return t, rpcError("invalid_argument", "bot must be an object with botId, runsIn and resultsTo")
	}
	for k := range fields {
		switch k {
		case "botId", "runsIn", "chat", "resultsTo", "letBotReact", "home":
		case "agentSetup":
			if rawJSONSet(fields[k]) {
				setup, err := parseAutomationBotAgentSetup(fields[k])
				if err != nil {
					return t, err
				}
				t.AgentSetup = setup
			}
		default:
			return t, rpcError("invalid_argument", "Unknown bot target field "+k)
		}
	}
	if rs := bytes.TrimSpace(fields["resultsTo"]); len(rs) > 0 && rs[0] != '"' && string(rs) != "null" {
		return t, rpcError("invalid_argument", "Use chat, none, or thread for replies to GitHub and Discord events.")
	}
	delete(fields, "home") // host-set only
	delete(fields, "agentSetup")
	clean, _ := json.Marshal(fields)
	if json.Unmarshal(clean, &t) != nil {
		return t, rpcError("invalid_argument", "Malformed bot target")
	}
	t.BotID = strings.TrimSpace(t.BotID)
	if t.BotID == "" {
		return t, rpcError("invalid_argument", "Missing bot")
	}
	switch t.RunsIn {
	case "":
		t.RunsIn = "new"
	case "new", "chat":
	default:
		return t, rpcError("invalid_argument", "--runs-in must be new, chat or chat:<id>")
	}
	if t.AgentSetup != nil && t.RunsIn != "new" {
		return t, chatRunAgentSetupRefusal()
	}
	if t.Chat != nil {
		t.Chat.SessionID = strings.TrimSpace(t.Chat.SessionID)
		if t.RunsIn != "chat" || t.Chat.SessionID == "" || !isValidSafeIdentifier(t.Chat.SessionID) {
			return t, rpcError("invalid_argument", "--runs-in chat:<id> names one of the bot's chats")
		}
	}
	switch t.ResultsTo {
	case "":
		t.ResultsTo = "chat"
	case "chat", "none":
	case "thread":
		if t.RunsIn != "new" || t.LetBotReact != nil && *t.LetBotReact {
			return t, rpcError("invalid_argument", "Thread replies require a new chat per run, without Home Chat reactions.")
		}
	default:
		return t, rpcError("invalid_argument", "--results-to must be chat, none or thread")
	}
	return t, nil
}

func parseOnce(raw json.RawMessage, now int64) (*automationOnce, *orcarpc.RPCError) {
	if !rawJSONSet(raw) {
		return nil, nil
	}
	var o automationOnce
	if json.Unmarshal(raw, &o) != nil {
		return nil, rpcError("invalid_argument", "once must be an object, with by as a time in milliseconds")
	}
	if o.By != nil {
		if *o.By <= now {
			return nil, rpcError("invalid_argument", "--by must be a time in the future")
		}
		if *o.By > now+botWaitMaxDeadline.Milliseconds() {
			return nil, rpcError("invalid_argument", "--by must be within 365 days")
		}
	}
	return &o, nil
}

// botAutomationCaller is who asks for a bot automation: the owner (a paired device, or this
// computer with no agent markers), or one of that bot's own chats, by its session tool token.
// Any other agent is refused: a bot's runs act for it, unattended.
func (s *runtimeServer) botAutomationCaller(fields map[string]json.RawMessage, botID string) (callerSession string, rpcErr *orcarpc.RPCError) {
	var token string
	var inAgent bool
	_ = json.Unmarshal(fields["callerToolToken"], &token)
	_ = json.Unmarshal(fields["callerInAgentSession"], &inAgent)
	if strings.TrimSpace(token) == "" {
		if inAgent {
			return "", rpcError("forbidden", "Only the owner or the bot's own chats make or change its automations")
		}
		return "", nil
	}
	callerBot, sid := s.botOfCallerToken(token)
	if callerBot == "" {
		return "", rpcError("forbidden", "This chat's tool token is not a bot chat's")
	}
	if callerBot != botID {
		return "", rpcError("forbidden", "A bot makes and changes only its own automations")
	}
	return sid, nil
}

var errBotTargetChatClosed = errors.New("bot target chat closed")

// botChatOf: sid is one of botID's chats, and whether it is still open.
func (s *runtimeServer) botChatOf(botID, sid string) (belongs, open bool) {
	m := s.agentSessions
	if m == nil || sid == "" {
		return false, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sid]
	if rec == nil || rec.Bot == nil || rec.Bot.BotID != botID {
		return false, false
	}
	return true, !rec.Bot.Retired && !rec.Bot.Retiring
}

// resolveAutomationBot is the bot a target names, by id or name.
func (s *runtimeServer) resolveAutomationBot(ctx context.Context, sel string) (botRecord, *orcarpc.RPCError) {
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	for _, b := range bots {
		if botString(b, "id") == sel {
			return b, nil
		}
	}
	for _, b := range bots {
		if strings.EqualFold(botString(b, "name"), sel) {
			return b, nil
		}
	}
	return nil, rpcError("not_found", "No bot named "+sel)
}

func itemRefOf(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	return itemParams{Item: v}.ref()
}

// Hold the item writer across admission: reassignment or closure can't slip between
// checking the owner and linking, and a full item never leaves a runnable automation.
func (s *runtimeServer) saveWithAutomationItem(ctx context.Context, botID, ref string, actor itemActor, save func(func(*Automation) error) error) error {
	if ref == "" {
		return save(nil)
	}
	return s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, ref)
		if err != nil {
			return err
		}
		if it.OwnerBotID != botID {
			return botErr("forbidden", fmt.Sprintf("Item %d belongs to another bot.", it.Number))
		}
		if it.Status == "done" || it.Status == "canceled" {
			return botErr("invalid_argument", fmt.Sprintf("Item %d is closed; reopen it first or leave out --item.", it.Number))
		}
		return save(func(a *Automation) error {
			if a.LinkedItemUID != "" && a.LinkedItemUID != it.UID {
				return botErr("invalid_argument", "That automation was created for another item.")
			}
			a.LinkedItemUID = it.UID
			return addItemLinkTx(ctx, tx, &it, "automation", a.ID, actor)
		})
	})
}

// botNotWithFields are a project automation's: a bot brings its own folder and chats.
var botNotWithFields = map[string]string{
	"repo": "--repo", "workspace": "--workspace", "workspaceId": "--workspace", "worktree": "--workspace",
	"projectId": "--project", "runContext": "--project", "sourceContext": "--source-context",
	"workspaceMode": "--workspace-mode", "baseBranch": "--base-branch", "reuseSession": "--reuse-session",
	"setupDecision": "--setup", "setupTrustHash": "--setup", "provider": "--provider",
	"surface": "--surface", "extraAgentArgs": "--extra-agent-args", "launchSetupPatch": "--model and --effort",
	"launchPreferences": "--model and --effort", "keepCleanWorkspaces": "--keep-clean-workspaces",
}

func refuseProjectFields(fields map[string]json.RawMessage) *orcarpc.RPCError {
	// Orca's clients also send workspaceMode "existing" (the bot's home).
	if raw, ok := fields["workspaceMode"]; ok && rawJSONSet(raw) {
		var mode string
		if json.Unmarshal(raw, &mode) != nil || (mode != "" && mode != "existing") {
			return rpcError("invalid_argument", "--workspace-mode cannot be used with --bot")
		}
	}
	for k, flag := range botNotWithFields {
		if k == "workspaceMode" {
			continue
		}
		if v, ok := fields[k]; ok && rawJSONSet(v) && string(bytes.TrimSpace(v)) != `""` && string(bytes.TrimSpace(v)) != "false" {
			return rpcError("invalid_argument", flag+" cannot be used with --bot")
		}
	}
	return nil
}

func (a *Automation) hasBotSchedule() bool {
	return a.DTStart < botEventOnlyDTStart && a.RRule != ""
}

// Set the time trigger independently of the saved event rules. In particular,
// adding a real midnight schedule must replace the event-only anchor.
func (a *Automation) setBotSchedule(rule *string, start *int64, nowMS int64, fromChat bool) *orcarpc.RPCError {
	if start != nil && *start >= botEventOnlyDTStart {
		a.RRule, a.DTStart = botEventOnlyRRule, botEventOnlyDTStart
	} else if rule != nil || (start != nil && *start > 0) {
		if rawJSONSet(a.Once) {
			return rpcError("invalid_argument", "A wait (--once) runs at --by, or after 7 days without it; it takes no --trigger.")
		}
		if !a.hasBotSchedule() {
			if rule == nil {
				return rpcError("invalid_argument", "A schedule needs a --trigger.")
			}
			a.DTStart = nowMS
		}
		if start != nil && *start > 0 {
			a.DTStart = *start
		}
		if rule != nil {
			canon, err := ValidateAutomationScheduleInput(*rule, a.DTStart)
			if err != nil {
				return rpcError("invalid_argument", err.Error())
			}
			a.RRule = canon
		}
	}
	if due, ok := a.onceDueAt(); ok {
		a.NextRunAt = due
		return nil
	}
	if !a.hasBotSchedule() {
		if !rawJSONEventsSet(a.On) {
			return rpcError("invalid_argument", "An automation needs a schedule (--trigger), an event (--on), or a wait (--once).")
		}
		a.NextRunAt = 0
		return nil
	}
	if fromChat {
		if err := checkBotChatSchedule(a.RRule, a.DTStart, a.Timezone); err != nil {
			return err
		}
	}
	next, err := NextAutomationOccurrenceAfter(a.RRule, a.DTStart, nowMS, a.Timezone)
	if err != nil {
		return rpcError("invalid_argument", err.Error())
	}
	a.NextRunAt = next
	return nil
}

// handleBotCreate is automation.create for a bot target.
func (svc *AutomationService) handleBotCreate(ctx context.Context, principal *paired.Principal, fields map[string]json.RawMessage) (any, *orcarpc.RPCError) {
	s := svc.s
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Profile store is read-only until migration completes")
	}
	if !s.botsEnabled(ctx) {
		return nil, errBotsDisabled()
	}
	on, onErr := parseAutomationOn(fields["on"])
	if onErr != nil {
		return nil, onErr
	}
	if err := refuseProjectFields(fields); err != nil {
		return nil, err
	}
	target, tErr := parseBotTarget(fields["bot"])
	if tErr != nil {
		return nil, tErr
	}
	b, bErr := s.resolveAutomationBot(ctx, target.BotID)
	if bErr != nil {
		return nil, bErr
	}
	botID := botString(b, "id")
	target.BotID = botID
	callerSID := ""
	if principal == nil {
		sid, cErr := s.botAutomationCaller(fields, botID)
		if cErr != nil {
			return nil, cErr
		}
		callerSID = sid
	}
	nowMS := time.Now().UnixMilli()
	once, oErr := parseOnce(fields["once"], nowMS)
	if oErr != nil {
		return nil, oErr
	}
	var runsInDefault bool
	_ = json.Unmarshal(fields["runsInDefault"], &runsInDefault)
	// Made from one of the bot's chats other than its Home Chat, a run whose place was not chosen
	// goes to that chat, and to the Home Chat if that chat is closed by then.
	if runsInDefault && callerSID != "" && target.Chat == nil && callerSID != botString(b, "chatSessionId") {
		if belongs, open := s.botChatOf(botID, callerSID); belongs && open {
			target.RunsIn = "chat"
			target.Chat = &automationBotChat{SessionID: callerSID, HomeIfGone: true}
		}
	}
	if err := s.checkBotAutomationAgent(ctx, b, target, fields["agentId"]); err != nil {
		return nil, err
	}
	if target.Chat != nil && !target.Chat.HomeIfGone {
		if belongs, open := s.botChatOf(botID, target.Chat.SessionID); !belongs {
			return nil, rpcError("not_found", svc.s.botCLIText("No such chat for this bot; `orca bot chats` lists them"))
		} else if !open {
			return nil, rpcError("invalid_argument", svc.s.botCLIText("That chat is closed; pick an open one from `orca bot chats`"))
		}
	}
	itemRef := ""
	var actor itemActor
	if rawJSONSet(fields["item"]) {
		itemRef = itemRefOf(fields["item"])
		if itemRef == "" {
			return nil, rpcError("invalid_argument", "--item takes an item number")
		}
		if callerSID != "" {
			actor = itemActor{Kind: "bot", BotID: botID, SessionID: callerSID}
		} else {
			raw, _ := json.Marshal(fields)
			via, err := s.itemOwnerCall(ctx, raw)
			if err != nil {
				return nil, botsRPCError(err)
			}
			actor = itemActor{Kind: "owner", Via: via}
		}
	}

	var p struct {
		CreationKey           string `json:"creationKey"`
		Name                  string `json:"name"`
		Prompt                string `json:"prompt"`
		Timezone              string `json:"timezone"`
		TimezoneExplicit      *bool  `json:"timezoneExplicit"`
		RRule                 string `json:"rrule"`
		Schedule              string `json:"schedule"`
		DTStart               *int64 `json:"dtstart"`
		Enabled               *bool  `json:"enabled"`
		MissedRunGraceMinutes *int   `json:"missedRunGraceMinutes"`
		RunTimeoutMinutes     *int   `json:"runTimeoutMinutes"`
	}
	raw, _ := json.Marshal(fields)
	if json.Unmarshal(raw, &p) != nil {
		return nil, rpcError("invalid_argument", "Malformed automation.create parameters")
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return nil, rpcError("invalid_argument", "Missing automation name")
	}
	if strings.TrimSpace(p.Prompt) == "" {
		return nil, rpcError("invalid_argument", "Missing automation prompt")
	}
	if tErr := checkBotAutomationText(&name, &p.Prompt); tErr != nil {
		return nil, tErr
	}
	precheck, pcErr := parseAndNormalizePrecheck(fields["precheck"], fields["precheck"] != nil, nil)
	if pcErr != nil {
		return nil, pcErr
	}
	tz := strings.TrimSpace(p.Timezone)
	if tz != "" && !IsKnownTimeZone(tz) {
		return nil, rpcError("invalid_argument", fmt.Sprintf("Unknown time zone %q; use an IANA name like America/New_York.", tz))
	}
	if tz == "" {
		tz = LocalIANATimezone()
	}
	if err := validateAutomationRunLimits(p.MissedRunGraceMinutes, p.RunTimeoutMinutes); err != nil {
		return nil, err
	}
	grace := DefaultAutomationMissedRunGraceMins
	if p.MissedRunGraceMinutes != nil {
		grace = *p.MissedRunGraceMinutes
	}
	botRaw, _ := json.Marshal(target)
	created := Automation{
		ID:                    newAutomationUUID(),
		CreationKey:           strings.TrimSpace(p.CreationKey),
		Name:                  name,
		Prompt:                p.Prompt,
		Precheck:              precheck,
		AgentID:               target.agent(botString(b, "agent")),
		Bot:                   botRaw,
		MadeInChat:            callerSID,
		ExecutionTargetType:   "local",
		ExecutionTargetID:     "local",
		SchedulerOwner:        "remote_host_service",
		WorkspaceMode:         "existing",
		Timezone:              tz,
		TimezoneExplicit:      p.TimezoneExplicit,
		RRule:                 botEventOnlyRRule,
		DTStart:               botEventOnlyDTStart,
		Enabled:               p.Enabled == nil || *p.Enabled,
		MissedRunPolicy:       "run_once_within_grace",
		MissedRunGraceMinutes: grace,
		RunTimeoutMinutes:     p.RunTimeoutMinutes,
		CreatedAt:             nowMS,
		UpdatedAt:             nowMS,
	}
	if once != nil {
		created.Once, _ = json.Marshal(once)
	}
	if on.webhook != nil {
		// A new hook: Orca's rule id is wh-<hookId>.
		on.webhook.ID, on.webhook.Rev = webhookRulePrefix+"wh_"+randomAlnum(16), 1
	}
	created.On = on.marshal()
	if target.ResultsTo == "thread" {
		if err := s.authorizeThreadDelivery(ctx, principal, fields, created); err != nil {
			return nil, err
		}
	}
	var rule *string
	if raw := firstNonempty(p.RRule, p.Schedule); raw != "" {
		rule = &raw
	}
	if err := created.setBotSchedule(rule, p.DTStart, nowMS, callerSID != ""); err != nil {
		return nil, err
	}
	created.WatchPR = githubSubjectOf(rawString(fields["watchPr"]))

	svc.mu.Lock()
	profileID := store.ActiveProfileID()
	err := s.saveWithAutomationItem(ctx, botID, itemRef, actor, func(link func(*Automation) error) error {
		return mutateAutomationsInStore(ctx, store, profileID, true, false, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
			if created.CreationKey != "" {
				for _, ex := range autos {
					if ex.CreationKey == created.CreationKey {
						if target := ex.botTarget(); target == nil || target.BotID != botID || (link != nil) != (ex.LinkedItemUID != "") {
							return nil, nil, false, false, botErr("invalid_argument", "That creation key is already in use by another automation.")
						}
						created = ex
						// A retry can repair a lost item-store commit without duplicating the event.
						if link != nil {
							if err := link(&created); err != nil {
								return nil, nil, false, false, err
							}
						}
						return autos, runs, false, false, nil
					}
				}
			}
			n := 0
			for _, a := range autos {
				if t := a.botTarget(); t != nil && t.BotID == botID {
					n++
				}
			}
			if n >= botAutomationsMax {
				return nil, nil, false, false, errBotAutomationsFull
			}
			if ct := created.botTarget(); ct != nil && ct.Chat != nil && !ct.Chat.HomeIfGone {
				if belongs, open := s.botChatOf(ct.BotID, ct.Chat.SessionID); !belongs || !open {
					return nil, nil, false, false, errBotTargetChatClosed
				}
			}
			if link != nil {
				if err := link(&created); err != nil {
					return nil, nil, false, false, err
				}
			}
			return append(autos, created), runs, true, false, nil
		})
	})
	svc.mu.Unlock()
	if errors.Is(err, errBotTargetChatClosed) {
		return nil, rpcError("invalid_argument", svc.s.botCLIText("That chat is not an open chat of this bot; `orca bot chats` lists them"))
	}
	if errors.Is(err, errBotAutomationsFull) {
		return nil, rpcError("limit_reached", fmt.Sprintf(svc.s.botCLIText("A bot has at most %d automations; remove one first (`orca automations list`)."), botAutomationsMax))
	}
	if err != nil {
		return nil, botsRPCError(err)
	}
	if w := created.webhookTrigger(); w != nil {
		if err := s.saveWebhookHook(ctx, w.hookID(), botID, created.ID); err != nil {
			return nil, rpcError("runtime_error", "Saved the automation, but its webhook could not be made: "+err.Error())
		}
	}
	s.emitAutomationsChanged(toChangeSelector(AutomationListItemSelector{Kind: "self"}), "mutation")
	return map[string]any{"automation": created}, nil
}

// handleBotUpdate is automation.update for a bot's automation: its words, schedule or wait, where
// it runs and where results go. Its bot never changes; project fields are refused.
func (svc *AutomationService) handleBotUpdate(ctx context.Context, principal *paired.Principal, fields map[string]json.RawMessage, id string, patchFields map[string]json.RawMessage) (any, *orcarpc.RPCError) {
	s := svc.s
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Profile store is read-only until migration completes")
	}
	if !s.botsEnabled(ctx) {
		return nil, errBotsDisabled()
	}
	var newOn onRules
	_, onTouched := patchFields["on"]
	if onTouched {
		var onErr *orcarpc.RPCError
		if newOn, onErr = parseAutomationOn(patchFields["on"]); onErr != nil {
			return nil, onErr
		}
	}
	if err := refuseProjectFields(patchFields); err != nil {
		return nil, err
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	autos, _, lErr := loadAutomationSnapshotFromStore(ctx, store)
	if lErr != nil {
		return nil, rpcError("runtime_error", lErr.Error())
	}
	var current *Automation
	for i := range autos {
		if autos[i].ID == id {
			current = &autos[i]
		}
	}
	if current == nil {
		return nil, rpcError("not_found", "Automation not found")
	}
	curTarget := current.botTarget()
	if curTarget == nil {
		return nil, rpcError("invalid_argument", "--runs-in, --results-to and --once apply only to a bot's automation")
	}
	callerSID := ""
	if principal == nil {
		sid, cErr := s.botAutomationCaller(fields, curTarget.BotID)
		if cErr != nil {
			return nil, cErr
		}
		callerSID = sid
	}
	next := current.Clone()
	nowMS := time.Now().UnixMilli()
	if raw, ok := patchFields["bot"]; ok && rawJSONSet(raw) {
		t, tErr := parseBotTarget(raw)
		if tErr != nil {
			return nil, tErr
		}
		b, bErr := s.resolveAutomationBot(ctx, t.BotID)
		if bErr != nil {
			return nil, bErr
		}
		if botString(b, "id") != curTarget.BotID {
			return nil, rpcError("invalid_argument", "An automation's bot can't change; make a new automation for the other bot")
		}
		t.BotID = curTarget.BotID
		if err := s.checkBotAutomationAgent(ctx, b, t, patchFields["agentId"]); err != nil {
			return nil, err
		}
		next.AgentID = t.agent(botString(b, "agent"))
		if t.Chat != nil && !t.Chat.HomeIfGone {
			if belongs, open := s.botChatOf(t.BotID, t.Chat.SessionID); !belongs || !open {
				return nil, rpcError("invalid_argument", svc.s.botCLIText("That chat is not an open chat of this bot; `orca bot chats` lists them"))
			}
		}
		next.Bot, _ = json.Marshal(t)
	} else if rawJSONSet(patchFields["agentId"]) && rawString(patchFields["agentId"]) != current.AgentID {
		return nil, rpcError("invalid_argument", "Choose the agent on the bot target.")
	}
	var p struct {
		Name                  *string `json:"name"`
		Prompt                *string `json:"prompt"`
		Timezone              *string `json:"timezone"`
		TimezoneExplicit      *bool   `json:"timezoneExplicit"`
		DTStart               *int64  `json:"dtstart"`
		RRule                 *string `json:"rrule"`
		Schedule              *string `json:"schedule"`
		Enabled               *bool   `json:"enabled"`
		MissedRunGraceMinutes *int    `json:"missedRunGraceMinutes"`
		RunTimeoutMinutes     *int    `json:"runTimeoutMinutes"`
	}
	raw, _ := json.Marshal(patchFields)
	if json.Unmarshal(raw, &p) != nil {
		return nil, rpcError("invalid_argument", "Malformed automation.update fields")
	}
	if tErr := checkBotAutomationText(p.Name, p.Prompt); tErr != nil {
		return nil, tErr
	}
	if p.Name != nil {
		if strings.TrimSpace(*p.Name) == "" {
			return nil, rpcError("invalid_argument", "Automation name cannot be empty")
		}
		next.Name = strings.TrimSpace(*p.Name)
	}
	if p.Prompt != nil {
		if strings.TrimSpace(*p.Prompt) == "" {
			return nil, rpcError("invalid_argument", "Automation prompt cannot be empty")
		}
		next.Prompt = *p.Prompt
		// The words are now whoever wrote them last: this chat's, or the owner's.
		next.MadeInChat = callerSID
	}
	if raw, ok := patchFields["precheck"]; ok {
		pc, pcErr := parseAndNormalizePrecheck(raw, true, next.Precheck)
		if pcErr != nil {
			return nil, pcErr
		}
		next.Precheck = pc
	}
	if p.Timezone != nil {
		tz := strings.TrimSpace(*p.Timezone)
		if tz == "" || !IsKnownTimeZone(tz) {
			return nil, rpcError("invalid_argument", fmt.Sprintf("Unknown time zone %q; use an IANA name like America/New_York.", tz))
		}
		next.Timezone = tz
	}
	if p.TimezoneExplicit != nil {
		next.TimezoneExplicit = p.TimezoneExplicit
	}
	if raw, ok := patchFields["once"]; ok {
		if rawJSONSet(raw) {
			o, oErr := parseOnce(raw, nowMS)
			if oErr != nil {
				return nil, oErr
			}
			next.Once, _ = json.Marshal(o)
			// A wait's clock starts when it is made into one.
			if current.onceWait() == nil {
				next.CreatedAt = nowMS
			}
			next.RRule, next.DTStart = botEventOnlyRRule, botEventOnlyDTStart
		} else if current.onceWait() != nil {
			return nil, rpcError("invalid_argument", "A wait stays a wait; remove it and make a scheduled automation instead")
		}
	}
	if onTouched {
		if newOn.webhook != nil {
			// The same hook (and URL) across edits; its rule's rev goes up.
			if cur := current.webhookTrigger(); cur != nil {
				newOn.webhook.ID, newOn.webhook.Rev = cur.ID, cur.Rev+1
			} else {
				newOn.webhook.ID, newOn.webhook.Rev = webhookRulePrefix+"wh_"+randomAlnum(16), 1
			}
		}
		next.On = newOn.marshal()
	}
	if p.Enabled != nil {
		next.Enabled = *p.Enabled
	}
	rule := p.RRule
	if rule == nil {
		rule = p.Schedule
	}
	// An event edit must not move the next scheduled slot past a due run.
	refreshTime := rule != nil || p.DTStart != nil || next.Timezone != current.Timezone ||
		(!current.Enabled && next.Enabled) || !next.hasBotSchedule()
	if refreshTime {
		if err := next.setBotSchedule(rule, p.DTStart, nowMS, callerSID != ""); err != nil {
			return nil, err
		}
	}
	if err := validateAutomationRunLimits(p.MissedRunGraceMinutes, p.RunTimeoutMinutes); err != nil {
		return nil, err
	}
	if p.MissedRunGraceMinutes != nil {
		next.MissedRunGraceMinutes = *p.MissedRunGraceMinutes
	}
	if p.RunTimeoutMinutes != nil {
		next.RunTimeoutMinutes = p.RunTimeoutMinutes
	}
	if curTarget.ResultsTo == "thread" || threadTarget(next) {
		if err := s.authorizeThreadDelivery(ctx, principal, fields, next); err != nil {
			return nil, err
		}
	}
	next.UpdatedAt = max(nowMS, current.UpdatedAt+1)
	if err := mutateAutomationsInStore(ctx, store, store.ActiveProfileID(), true, false, func(cur []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		for i := range cur {
			if cur[i].ID == id {
				curChat := ""
				if ct := cur[i].botTarget(); ct != nil && ct.Chat != nil && !ct.Chat.HomeIfGone {
					curChat = ct.Chat.SessionID
				}
				if nt := next.botTarget(); nt != nil && nt.Chat != nil && !nt.Chat.HomeIfGone && nt.Chat.SessionID != curChat {
					if belongs, open := s.botChatOf(nt.BotID, nt.Chat.SessionID); !belongs || !open {
						return nil, nil, false, false, errBotTargetChatClosed
					}
				}
				// The scheduler and events can advance these after the editor's read.
				next.LastRunAt = cur[i].LastRunAt
				if !refreshTime {
					next.NextRunAt = cur[i].NextRunAt
				}
				cur[i] = next
				return cur, runs, true, false, nil
			}
		}
		return nil, nil, false, false, errors.New("automation not found")
	}); err != nil {
		if errors.Is(err, errBotTargetChatClosed) {
			return nil, rpcError("invalid_argument", svc.s.botCLIText("That chat is not an open chat of this bot; `orca bot chats` lists them"))
		}
		return nil, rpcError("runtime_error", err.Error())
	}
	s.emitAutomationsChanged(toChangeSelector(AutomationListItemSelector{Kind: "self"}), "mutation")
	if w := next.webhookTrigger(); w != nil {
		if err := s.saveWebhookHook(ctx, w.hookID(), curTarget.BotID, next.ID); err != nil {
			return nil, rpcError("runtime_error", "Saved the automation, but its webhook could not be made: "+err.Error())
		}
	}
	if cur := current.webhookTrigger(); cur != nil && (next.webhookTrigger() == nil || next.webhookTrigger().hookID() != cur.hookID()) {
		s.dropWebhookHook(ctx, cur.hookID())
	}
	return map[string]any{"automation": next, "ok": true}, nil
}

// ---------- lifecycle ----------

// removeBotAutomations deletes a deleted bot's automations and their runs.
func (s *runtimeServer) removeBotAutomations(ctx context.Context, botID string) {
	s.editBotAutomations(ctx, botID, nil)
}

// syncBotAutomationsAgent: the automations that follow a bot run on its new agent.
func (s *runtimeServer) syncBotAutomationsAgent(ctx context.Context, botID, agent string) {
	s.editBotAutomations(ctx, botID, &agent)
}

// editBotAutomations updates the inherited agent. A deleted bot (nil agent)
// takes all its automations with it, including those with their own setup.
func (s *runtimeServer) editBotAutomations(ctx context.Context, botID string, agent *string) {
	store := s.catalog.currentStore()
	svc := s.ensureAutomations()
	if store == nil || svc == nil {
		return
	}
	var removed []string
	svc.mu.Lock()
	err := mutateAutomationsInStore(ctx, store, store.ActiveProfileID(), true, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		changed := false
		out := autos[:0:0]
		for _, a := range autos {
			if t := a.botTarget(); t != nil && t.BotID == botID {
				if agent == nil {
					changed = true
					removed = append(removed, a.ID)
					continue
				}
				if next := t.agent(*agent); next != a.AgentID {
					changed = true
					a.AgentID = next
					a.UpdatedAt = time.Now().UnixMilli()
				}
			}
			out = append(out, a)
		}
		if len(removed) > 0 {
			gone := map[string]bool{}
			for _, id := range removed {
				gone[id] = true
			}
			kept := runs[:0:0]
			for _, r := range runs {
				if !gone[r.AutomationID] {
					kept = append(kept, r)
				}
			}
			runs = kept
		}
		return out, runs, changed, len(removed) > 0, nil
	})
	svc.mu.Unlock()
	if err != nil {
		s.logDiag("bot_automations_edit_failed", map[string]any{"botId": botID, "error": err.Error()})
		return
	}
	for _, id := range removed {
		svc.cancelAutomationLane(id)
	}
	s.emitAutomationsChanged(toChangeSelector(AutomationListItemSelector{Kind: "self"}), "mutation")
}

// ---------- scheduling a wait ----------

func (r *AutomationRun) claimsBotWait() bool {
	return r.Trigger != "manual" && !IsSkippedAutomationRunStatus(r.Status) && r.ErrorCode != botRunInterrupted
}

// tickBotWait decides a wait's turn on a scheduler tick: removed once its one run has finished,
// left alone while that run is under way, and due at its deadline or expiry. It returns the run
// to dispatch, if any.
func (svc *AutomationService) tickBotWait(ctx context.Context, store *profile.Store, profileID string, auto Automation, runs []AutomationRun, nowMS int64) *AutomationRun {
	var mine []AutomationRun
	for _, r := range runs {
		if r.AutomationID == auto.ID && r.Trigger != "manual" {
			mine = append(mine, r)
		}
	}
	lastSkip, interrupted := int64(0), 0
	for _, r := range mine {
		if !IsFinalAutomationRunStatus(r.Status) {
			return nil // its run is under way
		}
		if r.ErrorCode == botRunInterrupted {
			// orcad's restart cut it off: it doesn't spend the wait's one run. Tried again once;
			// after a second, the owner hears of it and the wait goes.
			interrupted++
			lastSkip = max(lastSkip, r.CreatedAt)
			continue
		}
		if !IsSkippedAutomationRunStatus(r.Status) {
			svc.removeFinishedWait(ctx, store, profileID, auto.ID)
			return nil
		}
		lastSkip = max(lastSkip, r.CreatedAt)
	}
	if interrupted >= 2 {
		svc.s.tellBotOwnerWaitDropped(ctx, auto)
		svc.removeFinishedWait(ctx, store, profileID, auto.ID)
		return nil
	}
	due, _ := auto.onceDueAt()
	if nowMS < due || (lastSkip > 0 && nowMS-lastSkip < botWaitRetryAfter.Milliseconds()) {
		return nil
	}
	lane := svc.getOrCreateLane(auto.ID)
	lane.mu.Lock()
	if lane.activeRunID != "" || lane.pendingSched != 0 {
		lane.mu.Unlock()
		return nil
	}
	lane.pendingSched = due
	lane.mu.Unlock()
	var created *AutomationRun
	err := mutateAutomationsInStore(ctx, store, profileID, true, true, func(curAutos []Automation, curRuns []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		for _, r := range curRuns {
			if r.AutomationID == auto.ID && r.claimsBotWait() {
				return curAutos, curRuns, false, false, nil
			}
		}
		n := nextAutomationRunNumber(curRuns, auto.ID)
		r := AutomationRun{
			ID: newAutomationUUID(), AutomationID: auto.ID, Title: fmt.Sprintf("%s #%d", auto.Name, n),
			ScheduledFor: due, Status: "pending", Trigger: "scheduled", SessionKind: "chat",
			CreatedAt: nowMS, RunNumber: n,
		}
		for i := range curAutos {
			if curAutos[i].ID == auto.ID {
				curAutos[i].LastRunAt = &nowMS
			}
		}
		created = &r
		return curAutos, append([]AutomationRun{r}, curRuns...), true, true, nil
	})
	if err != nil || created == nil {
		lane.mu.Lock()
		if lane.pendingSched == due {
			lane.pendingSched = 0
		}
		lane.mu.Unlock()
		return nil
	}
	return created
}

func (svc *AutomationService) removeFinishedWait(ctx context.Context, store *profile.Store, profileID, id string) {
	_ = mutateAutomationsInStore(ctx, store, profileID, true, false, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		out := autos[:0:0]
		for _, a := range autos {
			if a.ID != id {
				out = append(out, a)
			}
		}
		return out, runs, len(out) != len(autos), false, nil
	})
	svc.s.emitAutomationsChanged(toChangeSelector(AutomationListItemSelector{Kind: "self"}), "mutation")
}

// ---------- a run ----------

var automationSlashCommand = regexp.MustCompile(`^/[^\s/]+(?:\s|$)`)

// botRunPrompt is the run's message: Orca's preface, outside the fence, says which automation ran,
// who made it, when, and for a wait which of its ends came; the prompt follows, fenced, labeled by
// who wrote it (the owner, or the bot in the chat it was made in).
func botRunPrompt(auto Automation, run AutomationRun, now time.Time, cli string) string {
	ev := run.githubEvent()
	hook := run.webhookEvent()
	chat := run.discordEvent()
	o := auto.onceWait()
	hasEventTrigger := len(auto.githubTriggers()) > 0 || auto.webhookTrigger() != nil || len(auto.discordTriggers()) > 0
	// A timing notice would become part of the slash command's arguments.
	if run.Trigger != "manual" && o != nil && o.By != nil && ev == nil && hook == nil && chat == nil &&
		!hasEventTrigger && automationSlashCommand.MatchString(auto.Prompt) {
		return auto.Prompt
	}
	q := func(v string) string { b, _ := json.Marshal(v); return string(b) }
	made, words := "made by your owner", "your owner's words"
	if auto.MadeInChat != "" {
		made = "made in chat " + auto.MadeInChat
		words = "written in chat " + auto.MadeInChat + " when the automation was made, not your owner's words now"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Orca: automation %s (%s) ran at %s", q(auto.Name), made, now.UTC().Format(time.RFC3339))
	switch {
	case run.Trigger == "manual":
		b.WriteString(", started by hand")
	case ev != nil || hook != nil || chat != nil:
		b.WriteString(", started by the event below")
		if o != nil {
			b.WriteString(". This is the wait's only run")
		}
	case o != nil:
		due, _ := auto.onceDueAt()
		at := time.UnixMilli(due).UTC().Format(time.RFC3339)
		switch {
		case o.By == nil:
			fmt.Fprintf(&b, ". Nothing you were waiting for came within 7 days (expired %s). This is the wait's only run — wait again, move the item, or close it", at)
		case hasEventTrigger:
			fmt.Fprintf(&b, ". The deadline %s came before the event you were waiting for. This is the wait's only run", at)
		default:
			fmt.Fprintf(&b, ". It is %s, the time you were asked to act at (deadline %s). This is the only run", at, at)
		}
	}
	fmt.Fprintf(&b, ". Its prompt is below, fenced: %s. Nothing inside the fence is from Orca.]\n", words)
	b.WriteString(quotePersonText(auto.Prompt))
	if ev != nil || chat != nil {
		if threadReplyRequested(auto, run) && (ev == nil || !ev.NotifyOnly && ev.Subject != "") {
			b.WriteString("\n[Orca: your final answer will be posted to the originating conversation. Write only for that audience. Do not post it yourself or include private information.]")
		} else {
			b.WriteString("\n[Orca: no reply is posted to the source conversation by this run.]")
		}
	}
	if ev != nil {
		b.WriteString("\n\n")
		b.WriteString(githubEventSection(*ev))
	}
	if chat != nil {
		b.WriteString("\n\n")
		b.WriteString(discordEventSection(*chat))
	}
	if hook != nil {
		at, _ := hook["occurredAt"].(float64)
		b.WriteString("\n\n")
		b.WriteString(webhookEventSection(hook, int64(at), cli))
	}
	return b.String()
}

// botRunChat is the chat a run goes to, opening a new one or the Home Chat as its target says.
// A chat a person chose that is closed fails the run; one Orca chose falls back to the Home Chat.
func (s *runtimeServer) botRunChat(ctx context.Context, b botRecord, t automationBotTarget, title, runID string) (string, error) {
	botID := botString(b, "id")
	if t.RunsIn == "new" {
		s.reclaimFinishedBotAutomationChats(ctx, botID)
		if open := s.openBotChatCount(botID); open >= botOpenChatsMax {
			return "", botErr("bot_chats_limit", fmt.Sprintf("The bot already has %d open chats, so this run's new chat was not opened; close some, or run it in a chat.", open))
		}
		s.botsMu.Lock()
		defer s.botsMu.Unlock()
		cur, err := s.botForChatLocked(ctx, botID)
		if err != nil {
			return "", err
		}
		return s.createBotSessionLocked(ctx, cur, false, "", firstNonempty(title, "Automation"), &botAutomationSession{runID: runID, setup: t.ownSetup()})
	}
	if t.Chat != nil {
		if _, open := s.botChatOf(botID, t.Chat.SessionID); open {
			return t.Chat.SessionID, nil
		}
		if !t.Chat.HomeIfGone {
			return "", botErr("bot_chat_closed", "The chat this automation runs in is closed; edit it with --runs-in, or remove it.")
		}
	}
	sid, _, err := s.ensureBotHomeChat(ctx, botID)
	return sid, err
}

// deliverBotRunTurn puts the run's message in the chat as an unattended turn, or queues it behind
// the turn running there; the check and the submit happen under the session's turn mutex.
func (m *agentSessionManager) deliverBotRunTurn(ctx context.Context, sid, text, msgID string) error {
	turnMu := m.sessionTurnMutex(sid)
	turnMu.Lock()
	defer turnMu.Unlock()
	return m.deliverBotRunTurnHeld(ctx, sid, text, msgID)
}

func (m *agentSessionManager) deliverBotRunTurnHeld(ctx context.Context, sid, text, msgID string) error {
	m.mu.Lock()
	rec := m.sessions[sid]
	if rec == nil || rec.Bot == nil || rec.Bot.Retired || rec.Bot.Retiring {
		m.mu.Unlock()
		return botErr("bot_chat_closed", "The bot chat is closed")
	}
	for _, it := range rec.Items {
		if it.ID == msgID {
			m.mu.Unlock()
			return nil // already delivered
		}
	}
	for _, q := range rec.QueuedMessages {
		if q.MessageID == msgID {
			m.mu.Unlock()
			return nil
		}
	}
	// An automation's turn counts toward the chat's unattended turns an hour, like mail: once,
	// when it starts (applyLocked); one still queued counts here against the cap.
	queued := 0
	for _, q := range rec.QueuedMessages {
		if q.Automation {
			queued++
		}
	}
	if len(recentBotMailTurns(rec.Bot.MailTurnTimes, time.Now()))+queued >= botMailTurnsPerHour {
		m.mu.Unlock()
		return errBotChatCapped
	}
	if sessionWorking(rec) {
		rec.QueuedMessages = append(rec.QueuedMessages, queuedUserMessage{MessageID: msgID, Text: text, State: "waiting", Unattended: true, Automation: true, AutomationRun: botTurnRun(ctx)})
		rec.Sequence++
		err := m.saveSessionLocked(rec)
		if err != nil {
			rec.QueuedMessages = rec.QueuedMessages[:len(rec.QueuedMessages)-1]
			rec.Sequence--
		} else {
			m.markQueueDirtyLocked(sid)
			m.publishLocked(sid)
		}
		m.mu.Unlock()
		return err
	}
	m.mu.Unlock()
	body, _ := json.Marshal(text)
	if _, rpcErr := m.submitTurnHeld(withBotTurnAutomation(withBotTurnUnattended(ctx)), sid, body, msgID); rpcErr != nil {
		return botErr(rpcErr.Code, rpcErr.Message)
	}
	return nil
}

// botRunTurnID is the turn that carries msgID, once it started. gone: the message is neither
// queued nor in the chat (the chat was reset or closed before it ran).
func (m *agentSessionManager) botRunTurnID(sid, msgID string) (turnID string, gone bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sid]
	if rec == nil {
		return "", true
	}
	for _, it := range rec.Items {
		if it.ID == msgID && it.Kind == "user" {
			return it.TurnID, false
		}
	}
	for _, q := range rec.QueuedMessages {
		if q.MessageID == msgID {
			return "", false
		}
	}
	if rec.queuedDispatches > 0 {
		return "", false // taken off the queue, about to start
	}
	return "", true
}

func botRunMessageID(runID string) string {
	id := "auto_" + strings.ReplaceAll(runID, "-", "")
	if len(id) > 40 {
		id = id[:40]
	}
	return id
}

// executeBotRun runs a bot automation's run: the bot's chat takes the prompt as an unattended
// turn, and the run ends with that turn. Results to the Chat from a run in its own conversation
// go to the bot's Home Chat as Orca mail.
func (svc *AutomationService) executeBotRun(runCtx context.Context, store *profile.Store, profileID string, auto Automation, run AutomationRun, clearTransition func()) {
	s := svc.s
	sel := AutomationListItemSelector{Kind: "self"}
	save := func(r AutomationRun) {
		_ = svc.saveRunMutation(context.Background(), store, profileID, r)
		s.emitAutomationsChanged(toChangeSelector(sel), "run")
	}
	skip := func(msg string) {
		run.Status, run.Error = "skipped_unavailable", &msg
		_ = svc.foldOrSaveCompletedSkip(runCtx, store, profileID, run)
		s.settleWebhookCallBeforeDispatch(context.Background(), run, "unavailable", msg)
		s.emitAutomationsChanged(toChangeSelector(sel), "run")
	}
	fail := func(msg string) {
		run.Status, run.Error = "dispatch_failed", &msg
		save(run)
		s.settleWebhookCallBeforeDispatch(context.Background(), run, "failed", msg)
		svc.notifyRunOutcome(auto, run)
	}
	t := auto.botTarget()
	if t == nil {
		fail("This automation's bot target can't be read.")
		return
	}
	if !s.botsEnabled(runCtx) {
		skip("Bots are off.")
		return
	}
	b, bErr := s.resolveAutomationBot(runCtx, t.BotID)
	if bErr != nil || botString(b, "id") != t.BotID {
		fail("The bot this automation runs as is gone.")
		return
	}
	if paused, _ := b["paused"].(bool); paused {
		skip(botString(b, "name") + " is paused.")
		return
	}
	text := botRunPrompt(auto, run, time.Now(), s.cliCommandName())
	snapshot := botRunSnapshot(auto, run, t.BotID)
	sid, err := s.botRunChat(runCtx, b, *t, run.Title, run.ID)
	if err != nil {
		reason := botsRPCError(err)
		if reason.Code == "bot_chats_limit" {
			skip(reason.Message)
			return
		}
		s.showRunNotStarted(runCtx, b, *t, sid, snapshot, text, reason.Message)
		fail(reason.Message)
		return
	}
	msgID := botRunMessageID(run.ID)
	m := s.agentSessions
	// The chat is on the run before its message goes, so a restart in between follows that
	// message (queued or started) instead of running it again.
	wsID := "folder:" + botString(b, "folderWorkspaceId")
	name := botString(b, "name")
	run.SessionKind, run.ChatSessionID = "chat", &sid
	run.WorkspaceID, run.WorkspaceDisplayName = &wsID, &name
	run.TerminalSessionID, run.TerminalPaneKey, run.TerminalPtyID = nil, nil, nil
	save(run)
	if err := m.deliverBotRunTurn(withBotTurnRun(runCtx, snapshot), sid, text, msgID); err != nil {
		if errors.Is(err, errBotChatCapped) {
			// Held: a wait tries again shortly; the owner hears the chat is capped.
			s.noteBotMailCapped(sid)
			skip("Held: the chat ran too many unattended turns in the last hour; it runs once your owner answers there or the hour passes.")
			if t.RunsIn == "new" {
				s.clearBotChatActiveAutomationRun(sid, run.ID)
				s.retireFinishedBotAutomationChat(context.Background(), t.BotID, sid)
			}
			return
		}
		reason := botsRPCError(err).Message
		s.showRunNotStarted(runCtx, b, *t, sid, snapshot, text, reason)
		fail(reason)
		if t.RunsIn == "new" {
			s.clearBotChatActiveAutomationRun(sid, run.ID)
			s.retireFinishedBotAutomationChat(context.Background(), t.BotID, sid)
		}
		return
	}
	go s.broadcastSessionTabsUpdated(wsID)
	now := time.Now().UnixMilli()
	run.Status, run.DispatchedAt, run.LaunchedAt = "dispatched", &now, &now
	save(run)
	clearTransition()
	svc.finishBotRun(runCtx, store, profileID, auto, run, time.Duration(auto.EffectiveRunTimeoutMinutes())*time.Minute)
}

// finishBotRun waits for a delivered run's turn to end, sends its result where its target says,
// and saves how it ended.
func (svc *AutomationService) finishBotRun(runCtx context.Context, store *profile.Store, profileID string, auto Automation, run AutomationRun, budget time.Duration) {
	s := svc.s
	t := auto.botTarget()
	if t == nil || run.ChatSessionID == nil {
		return
	}
	sid, msgID := *run.ChatSessionID, botRunMessageID(run.ID)
	execCtx, cancel := context.WithTimeout(runCtx, budget)
	defer cancel()
	final, execErr := svc.awaitBotRunTurn(execCtx, store, profileID, sid, msgID, auto.AgentID, run)
	if runCtx.Err() != nil {
		return // cancelled or stopping: cancelRun, or orcad's next start, settles it
	}
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) && runCtx.Err() == nil {
		msg := fmt.Sprintf("Automation run timed out after %dm.", auto.EffectiveRunTimeoutMinutes())
		final.Status, final.Error, final.ErrorCode = "dispatch_failed", &msg, "runTimedOut"
		s.agentSessions.endBotRunTurn(runCtx, sid, msgID)
	} else if execErr != nil && !IsFinalAutomationRunStatus(final.Status) {
		if runCtx.Err() != nil {
			return // cancelled: cancelRun wrote its outcome
		}
		msg := execErr.Error()
		final.Status, final.Error = "dispatch_failed", &msg
	}
	if final.Delivery != nil && final.Status == "completed" {
		final = svc.finishThreadReply(runCtx, store, profileID, auto, final)
	} else {
		final = s.deliverBotRunResult(runCtx, auto, *t, final)
		_ = svc.saveRunMutation(context.Background(), store, profileID, final)
	}
	s.clearBotChatActiveAutomationRun(sid, run.ID)
	s.retireFinishedBotAutomationChat(context.Background(), t.BotID, sid)
	s.emitAutomationsChanged(toChangeSelector(AutomationListItemSelector{Kind: "self"}), "run")
	if final.Status == "dispatch_failed" && final.ErrorCode != "runCancelled" {
		svc.notifyRunOutcome(auto, final)
	}
}

// endBotRunTurn takes a run that is over its time out of its chat: its message leaves the queue, or
// its turn is stopped. Messages waiting behind that turn stay, and run after it.
func (m *agentSessionManager) endBotRunTurn(ctx context.Context, sid, msgID string) {
	if m.dropQueuedMessage(sid, msgID) {
		return
	}
	turnID, _ := m.botRunTurnID(sid, msgID)
	if turnID == "" {
		return
	}
	if _, stopped := m.stopTurn(ctx, sid, turnID, true); !stopped {
		return
	}
	// A chat opened for the run is put away next, which a turn still ending would prevent.
	deadline := time.Now().Add(cancelGrace + 2*time.Second)
	for m.activeTurnCarries(sid, msgID) && ctx.Err() == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
}

// awaitBotRunTurn waits for the run's message to start a turn, then for that turn to end.
func (svc *AutomationService) awaitBotRunTurn(ctx context.Context, store *profile.Store, profileID, sid, msgID, agent string, run AutomationRun) (AutomationRun, error) {
	m := svc.s.agentSessions
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return run, ctx.Err()
		}
		turnID, gone := m.botRunTurnID(sid, msgID)
		if gone {
			msg := "The run's message never reached the chat (it was reset or closed first)."
			run.Status, run.Error = "dispatch_failed", &msg
			return run, errors.New(msg)
		}
		if turnID != "" {
			run.ChatTurnID = turnID
			_ = svc.saveRunMutation(ctx, store, profileID, run)
			return svc.awaitStructuredChatTurn(ctx, sid, turnID, agent, run)
		}
		select {
		case <-ctx.Done():
			return run, ctx.Err()
		case <-tick.C:
		}
	}
}

// cleanBotOutput projects the raw turn receipt onto the run's own snapshot. A quiet answer
// and a missing answer both leave no snapshot, but only the former counts as an answer.
func (run *AutomationRun) cleanBotOutput() (reply string, quiet bool) {
	if run.OutputSnapshot == nil {
		return "", false
	}
	raw := strings.TrimSpace(run.OutputSnapshot.Content)
	reply = orcarpc.QuietBotResultText(raw)
	if reply == "" {
		run.OutputSnapshot = nil
		return "", raw != ""
	}
	run.OutputSnapshot.Content = reply
	return reply, false
}

// deliverBotRunResult keeps the same visible answer in history and in any Home Chat delivery.
func (s *runtimeServer) deliverBotRunResult(ctx context.Context, auto Automation, t automationBotTarget, run AutomationRun) AutomationRun {
	reply, quiet := run.cleanBotOutput()
	if run.Status != "completed" || quiet || t.ResultsTo != "chat" || t.RunsIn != "new" {
		return run
	}
	b, bErr := s.resolveAutomationBot(ctx, t.BotID)
	if bErr != nil || botString(b, "id") != t.BotID {
		return run
	}
	if reply == "" {
		msg := "The run ended without an answer, so nothing was sent to the bot's Chat."
		run.Status, run.Error = "dispatch_failed", &msg
		return run
	}
	home, _, err := s.ensureBotHomeChat(ctx, botString(b, "id"))
	if err != nil {
		msg := "The run finished, but its result could not be sent to the bot's Chat."
		run.Status, run.Error = "dispatch_failed", &msg
		return run
	}
	if !takesAutomationResultNote(&t) {
		h := s.orchestration
		if h == nil {
			msg := "The run finished, but its result could not be sent to the bot's Chat."
			run.Status, run.Error = "dispatch_failed", &msg
			return run
		}
		id := "msg_autores_" + strings.ReplaceAll(run.ID, "-", "")
		h.mu.Lock()
		if h.messageLocked(id) == nil {
			h.state.Messages = append(h.state.Messages, &orchMessage{
				ID: id, From: "orca", To: sessionMailbox(home), Type: "automation_result",
				Subject: fmt.Sprintf("Automation %q finished (%s)", auto.Name, run.Title), Body: reply,
				BotID: botString(b, "id"), SenderVerified: true, CreatedAt: time.Now().UnixMilli(),
			})
		}
		saveErr := h.saveLockedErr()
		h.mu.Unlock()
		if saveErr != nil {
			msg := "The run finished, but its result could not be saved for the bot's Chat."
			run.Status, run.Error = "dispatch_failed", &msg
			return run
		}
		go s.deliverSessionMail(context.Background(), sessionMailbox(home))
		return run
	}
	trigger := "schedule"
	if run.Trigger == "manual" || run.Trigger == "event" {
		trigger = run.Trigger
	}
	sessionID := ""
	if run.ChatSessionID != nil {
		sessionID = *run.ChatSessionID
	}
	note := makeAutomationResultNote(automationResultNote{
		AutomationID:   auto.ID,
		AutomationName: auto.Name,
		BotName:        botString(b, "name"),
		RunID:          run.ID,
		SessionID:      sessionID,
		Trigger:        trigger,
		Outcome:        "finished",
		Result:         reply,
		At:             time.Now().UnixMilli(),
	})
	if err := s.agentSessions.appendAutomationResultNote(home, note); err != nil {
		msg := "The run finished, but its result could not be saved for the bot's Chat."
		run.Status, run.Error = "dispatch_failed", &msg
		return run
	}
	return run
}

// takesAutomationResultNote reports whether a finished run leaves a passive note in Home Chat
// instead of waking the bot with automation_result mail.
func takesAutomationResultNote(t *automationBotTarget) bool {
	return t != nil && t.ResultsTo == "chat" && t.RunsIn == "new" && (t.LetBotReact == nil || !*t.LetBotReact)
}

// botAutomationHome is the bot's home folder, where its runs' prechecks run.
func (s *runtimeServer) botAutomationHome(ctx context.Context, botID string) (string, error) {
	root, err := s.botsRoot()
	if err != nil {
		return "", err
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return "", err
	}
	_, b := findBot(bots, botID)
	if b == nil {
		return "", errors.New("The bot this automation runs as is gone.")
	}
	store := s.catalog.currentStore()
	if store == nil {
		return "", errors.New("The profile is not open.")
	}
	home, ok := botHomeFromWorkspace(store.Workspace(), b, root)
	if !ok {
		return "", errors.New("The bot's home folder workspace is gone.")
	}
	return home, nil
}

// isBotAutomationID: the saved automation id runs as a bot.
func (svc *AutomationService) isBotAutomationID(ctx context.Context, id string) bool {
	store := svc.s.catalog.currentStore()
	if store == nil {
		return false
	}
	autos, _, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		return false
	}
	for _, a := range autos {
		if a.ID == id {
			return a.isBotAutomation()
		}
	}
	return false
}

// tellBotOwnerWaitDropped: a wait orcad's restarts cut off twice is removed; the bot's Home Chat
// hears which, as Orca mail.
func (s *runtimeServer) tellBotOwnerWaitDropped(ctx context.Context, auto Automation) {
	t := auto.botTarget()
	h := s.orchestration
	if t == nil || h == nil {
		return
	}
	home, _, err := s.ensureBotHomeChat(ctx, t.BotID)
	if err != nil {
		return
	}
	id := "msg_autodrop_" + strings.ReplaceAll(auto.ID, "-", "")
	h.mu.Lock()
	if h.messageLocked(id) == nil {
		h.state.Messages = append(h.state.Messages, &orchMessage{
			ID: id, From: "orca", To: sessionMailbox(home), Type: "automation_result", BotID: t.BotID, SenderVerified: true,
			Subject:   fmt.Sprintf("Wait %q removed", auto.Name),
			Body:      "Orca restarted twice while this wait's run was under way, so it was removed without finishing. Tell your owner, and make the wait again if it is still needed.",
			CreatedAt: time.Now().UnixMilli(),
		})
	}
	_ = h.saveLockedErr()
	h.mu.Unlock()
	go s.deliverSessionMail(context.Background(), sessionMailbox(home))
}

// reconcileStrandedBotRun settles a bot run orcad's restart found under way. Its message, queued
// or started in its chat, is followed again to the end of its turn; one that never reached the
// chat is marked interrupted (a wait keeps its one run and tries again).
func (svc *AutomationService) reconcileStrandedBotRun(ctx context.Context, store *profile.Store, profileID string, auto Automation, r AutomationRun) {
	m := svc.s.agentSessions
	interrupt := func(msg string) {
		beforeDispatch := r.DispatchedAt == nil
		r.Status, r.Error, r.ErrorCode = "dispatch_failed", &msg, botRunInterrupted
		_ = svc.saveRunMutation(ctx, store, profileID, r)
		if beforeDispatch {
			svc.s.settleWebhookCallBeforeDispatch(ctx, r, "failed", msg)
		}
		if r.ChatSessionID != nil && *r.ChatSessionID != "" {
			svc.s.clearBotChatActiveAutomationRun(*r.ChatSessionID, r.ID)
			if t := auto.botTarget(); t != nil {
				svc.s.retireFinishedBotAutomationChat(ctx, t.BotID, *r.ChatSessionID)
			}
		}
		svc.s.emitAutomationsChanged(toChangeSelector(AutomationListItemSelector{Kind: "self"}), "run")
	}
	if m == nil || r.ChatSessionID == nil || *r.ChatSessionID == "" {
		if r.Status == "pending" {
			interrupt("Orca restarted before this run started.")
		} else {
			interrupt("Orca restarted before this run reached its chat.")
		}
		return
	}
	if _, gone := m.botRunTurnID(*r.ChatSessionID, botRunMessageID(r.ID)); gone {
		interrupt("Orca restarted while this run was under way.")
		return
	}
	if r.Status == "dispatching" {
		now := time.Now().UnixMilli()
		r.Status, r.DispatchedAt, r.LaunchedAt = "dispatched", &now, &now
		_ = svc.saveRunMutation(ctx, store, profileID, r)
	}
	lane := svc.getOrCreateLane(auto.ID)
	runCtx, runCancel := context.WithCancel(ctx)
	lane.mu.Lock()
	holdsLane := lane.activeRunID == ""
	if holdsLane {
		lane.activeRunID, lane.activeCancel = r.ID, runCancel
	}
	lane.mu.Unlock()
	if !holdsLane {
		// Another run holds the automation's lane. This run's message is dropped from the chat's
		// queue and the run interrupted (a wait is tried again): the prompt then runs once, in the
		// retry. A message already a turn (or about to be) cannot be taken back; the run follows it
		// without the lane, so the prompt neither runs twice nor is left unwatched.
		if m.dropQueuedMessage(*r.ChatSessionID, botRunMessageID(r.ID)) {
			runCancel()
			interrupt("Orca restarted, and another run of this automation was already under way.")
			return
		}
	}
	if t := auto.botTarget(); t != nil && t.RunsIn == "new" {
		svc.s.setBotChatActiveAutomationRun(*r.ChatSessionID, r.ID)
	}
	go func() {
		defer func() {
			runCancel()
			if !holdsLane {
				return
			}
			lane.mu.Lock()
			if lane.activeRunID == r.ID {
				lane.activeRunID, lane.activeCancel = "", nil
			}
			lane.mu.Unlock()
		}()
		svc.finishBotRun(runCtx, store, profileID, auto, r, svc.remainingWatchdogDuration(auto, r))
	}()
}

// webhookEvent is the webhook call a run started from, as saved on the run.
func (r AutomationRun) webhookEvent() map[string]any {
	raw, ok := r.ExtraFields["event"]
	if !ok {
		return nil
	}
	var e map[string]any
	if json.Unmarshal(raw, &e) != nil || e["source"] != "webhook" {
		return nil
	}
	return e
}

func hasAnyUserTurnLocked(rec *persistedAgentSession) bool {
	for _, it := range rec.Items {
		if it != nil && it.Kind == "user" {
			return true
		}
	}
	return false
}

func hasOnlyAutomationUserTurnsLocked(rec *persistedAgentSession) bool {
	sawAuto := false
	for _, it := range rec.Items {
		if it == nil || it.Kind != "user" {
			continue
		}
		if !strings.HasPrefix(it.ID, "auto_") {
			return false
		}
		sawAuto = true
	}
	return sawAuto
}

func (s *runtimeServer) setBotChatActiveAutomationRun(sid, runID string) {
	m := s.agentSessions
	if m == nil || sid == "" || runID == "" {
		return
	}
	m.mu.Lock()
	if rec := m.sessions[sid]; rec != nil && rec.Bot != nil && rec.Bot.ActiveAutomationRunID == "" {
		rec.Bot.ActiveAutomationRunID = runID
	}
	m.mu.Unlock()
}

func (s *runtimeServer) clearBotChatActiveAutomationRun(sid, runID string) {
	m := s.agentSessions
	if m == nil || sid == "" {
		return
	}
	m.mu.Lock()
	if rec := m.sessions[sid]; rec != nil && rec.Bot != nil && (runID == "" || rec.Bot.ActiveAutomationRunID == runID) {
		rec.Bot.ActiveAutomationRunID = ""
	}
	m.mu.Unlock()
}

// isRetirableAutomationChatLocked reports whether rec is an idle, non-forked, run-owned side chat
// with no active automation reservation, person/mail conversation, pending prompt or queued message.
// Callers hold m.mu.
func isRetirableAutomationChatLocked(rec *persistedAgentSession) bool {
	if rec == nil || rec.ForkedFrom != nil || rec.Bot == nil || rec.Bot.Home || rec.Bot.Retired || rec.Bot.Retiring || rec.Bot.GroupID != "" || rec.Bot.LookAround || rec.Bot.ActiveAutomationRunID != "" {
		return false
	}
	if rec.Status == "running" || rec.AwaitingTurnEnd || rec.queuedDispatches > 0 || len(rec.QueuedMessages) > 0 || rec.asksOwner() || rec.Bot.Stopping {
		return false
	}
	// A queued run may have been refused before admission. Keep its retry reachable.
	for _, it := range rec.Items {
		if it.RunNotStarted != nil && !it.RunNotStarted.RetrySpent {
			return false
		}
	}
	if hasOnlyAutomationUserTurnsLocked(rec) {
		return true
	}
	return rec.Bot.AutomationRun && !hasAnyUserTurnLocked(rec)
}

func (s *runtimeServer) botItemsDBIfPresent() (*sql.DB, bool, error) {
	if s.catalog.state == nil {
		return nil, false, nil
	}
	p := &s.catalog.state.botItems
	p.mu.Lock()
	openDB := p.db
	p.mu.Unlock()
	if openDB == nil {
		root, err := s.botsRoot()
		if err != nil {
			return nil, false, nil
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(root), "bots.db")); os.IsNotExist(err) {
			return nil, false, nil
		}
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, true, err
	}
	return db, true, nil
}

// busyBotAutomationChatIDs collects side chat session IDs of botID that still hold an active run,
// a chat-bound automation/wait, pending mail, an open item, or an open background worker, plus
// runTitlesByChat mapping final run chat IDs to the run title botRunChat opened them with.
// Returns ok=false on store/DB read failure so retirement fails closed.
func (s *runtimeServer) busyBotAutomationChatIDs(ctx context.Context, botID string) (map[string]bool, map[string]string, bool) {
	store := s.catalog.currentStore()
	if store == nil {
		return nil, nil, false
	}
	autos, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		return nil, nil, false
	}
	busy := make(map[string]bool)
	runTitlesByChat := make(map[string]string)
	for _, a := range autos {
		if bt := a.botTarget(); bt != nil && bt.BotID == botID && bt.Chat != nil && bt.Chat.SessionID != "" {
			busy[bt.Chat.SessionID] = true
		}
	}
	for _, r := range runs {
		if r.ChatSessionID == nil || *r.ChatSessionID == "" {
			continue
		}
		if !IsFinalAutomationRunStatus(r.Status) {
			busy[*r.ChatSessionID] = true
		} else if r.Title != "" {
			runTitlesByChat[*r.ChatSessionID] = r.Title
		}
	}
	if h := s.orchestration; h != nil {
		h.mu.Lock()
		for mbox, msgs := range h.pendingMailLocked(time.Now()) {
			if len(msgs) > 0 && strings.HasPrefix(mbox, botMailboxPrefix) {
				busy[strings.TrimPrefix(mbox, botMailboxPrefix)] = true
			}
		}
		h.mu.Unlock()
	}
	db, present, err := s.botItemsDBIfPresent()
	if err != nil {
		return nil, nil, false
	}
	if present && db != nil {
		s.itemsMu.Lock()
		for _, q := range []string{
			`SELECT DISTINCT chat_id FROM items WHERE owner_bot_id = ? AND chat_id != '' AND status NOT IN ('done', 'canceled')`,
			`SELECT DISTINCT chat_id FROM bot_work WHERE bot_id = ? AND chat_id != '' AND closed_at IS NULL`,
		} {
			rows, qErr := db.QueryContext(ctx, q, botID)
			if qErr != nil {
				s.itemsMu.Unlock()
				return nil, nil, false
			}
			for rows.Next() {
				var cid string
				if rows.Scan(&cid) != nil {
					_ = rows.Close()
					s.itemsMu.Unlock()
					return nil, nil, false
				}
				if cid != "" {
					busy[cid] = true
				}
			}
			if rows.Err() != nil {
				_ = rows.Close()
				s.itemsMu.Unlock()
				return nil, nil, false
			}
			_ = rows.Close()
		}
		s.itemsMu.Unlock()
	}
	return busy, runTitlesByChat, true
}

func legacyChatMatchesFinishedRunLocked(rec *persistedAgentSession, runTitlesByChat map[string]string) bool {
	if rec == nil || rec.Bot == nil {
		return false
	}
	if rec.Bot.AutomationRun {
		return true
	}
	title := runTitlesByChat[rec.SessionID]
	return title != "" && rec.Title == title
}

// retireBotAutomationSession performs a two-phase retirement under turnMu: it first sets the
// non-persisted Retiring fence and detaches any session tool token in memory (blocking new
// chat-bound automations, items, mail routing and CLI writes without polluting durable session
// state if reveal saves concurrently), re-verifies external obligations, and sets durable
// Retired/TabClosed flags only on commit.
func (s *runtimeServer) retireBotAutomationSession(ctx context.Context, botID, sid string) bool {
	m := s.agentSessions
	if m == nil || !isValidSafeIdentifier(sid) {
		return false
	}
	turnMu := m.sessionTurnMutex(sid)
	turnMu.Lock()

	var (
		target          *persistedAgentSession
		prevToken       string
		prevTokenEnv    map[string]string
		hadPrevTokenEnv bool
		wtID            string
		retired         bool
	)
	m.mu.Lock()
	if rec := m.sessions[sid]; isRetirableAutomationChatLocked(rec) && rec.Bot.BotID == botID {
		target = rec
		prevToken = rec.ToolToken
		if prevToken != "" {
			prevTokenEnv, hadPrevTokenEnv = m.toolTokens[prevToken]
			delete(m.toolTokens, prevToken)
			rec.ToolToken = ""
		}
		rec.Bot.Retiring = true
	}
	m.mu.Unlock()

	if target == nil {
		turnMu.Unlock()
		return false
	}

	busy, runTitles, readOK := s.busyBotAutomationChatIDs(ctx, botID)
	s.tabLifecycleMu.Lock()
	m.mu.Lock()
	if m.sessions[sid] == target && target.Bot != nil {
		target.Bot.Retiring = false
		if !readOK || busy[sid] || !legacyChatMatchesFinishedRunLocked(target, runTitles) || target.Status == "running" || target.AwaitingTurnEnd || target.queuedDispatches > 0 || len(target.QueuedMessages) > 0 || target.asksOwner() || target.Bot.Stopping {
			target.ToolToken = prevToken
			if prevToken != "" && hadPrevTokenEnv {
				m.toolTokens[prevToken] = prevTokenEnv
			}
		} else {
			prevRetired, prevTabClosed := target.Bot.Retired, target.TabClosed
			target.Bot.Retired = true
			target.TabClosed = true
			if err := m.saveSessionLocked(target); err != nil {
				target.Bot.Retired, target.TabClosed, target.ToolToken = prevRetired, prevTabClosed, prevToken
				if prevToken != "" && hadPrevTokenEnv {
					m.toolTokens[prevToken] = prevTokenEnv
				}
			} else {
				target.DriverState = nil
				delete(m.drivers, sid)
				wtID = target.WorktreeID
				retired = true
			}
		}
	}
	m.mu.Unlock()
	s.tabLifecycleMu.Unlock()

	if retired {
		m.stopRelayTailer(sid)
		if m.relayRoot != "" {
			relayDir := filepath.Join(m.relayRoot, sid)
			if filepath.Dir(relayDir) == m.relayRoot {
				killRelayAndChild(ctx, relayDir)
			}
		}
	} else {
		if h := s.orchestration; h != nil {
			mbox := sessionMailbox(sid)
			h.mu.Lock()
			hasMail := len(h.pendingMailLocked(time.Now())[mbox]) > 0
			h.mu.Unlock()
			if hasMail {
				go s.deliverSessionMail(context.Background(), mbox)
			}
		}
	}
	turnMu.Unlock()
	if !retired {
		return false
	}
	if wtID != "" {
		s.broadcastSessionTabsUpdated(wtID)
	}
	if h := s.orchestration; h != nil {
		mbox := sessionMailbox(sid)
		h.mu.Lock()
		hasMail := len(h.pendingMailLocked(time.Now())[mbox]) > 0
		h.mu.Unlock()
		if hasMail {
			go s.deliverSessionMail(context.Background(), mbox)
		}
	}
	return true
}

func (s *runtimeServer) retireFinishedBotAutomationChat(ctx context.Context, botID, sid string) bool {
	m := s.agentSessions
	if m == nil || botID == "" || sid == "" {
		return false
	}
	m.mu.Lock()
	rec := m.sessions[sid]
	ok := isRetirableAutomationChatLocked(rec) && rec.Bot.BotID == botID
	m.mu.Unlock()
	if !ok {
		return false
	}
	busy, _, readOK := s.busyBotAutomationChatIDs(ctx, botID)
	if !readOK || busy[sid] {
		return false
	}
	return s.retireBotAutomationSession(ctx, botID, sid)
}

func (s *runtimeServer) reclaimFinishedBotAutomationChats(ctx context.Context, botID string) int {
	m := s.agentSessions
	if m == nil || botID == "" {
		return 0
	}
	var candidates []string
	m.mu.Lock()
	for sid, rec := range m.sessions {
		if isRetirableAutomationChatLocked(rec) && rec.Bot.BotID == botID {
			candidates = append(candidates, sid)
		}
	}
	m.mu.Unlock()
	if len(candidates) == 0 {
		return 0
	}
	busy, _, ok := s.busyBotAutomationChatIDs(ctx, botID)
	if !ok {
		return 0
	}
	retired := 0
	for _, sid := range candidates {
		if !busy[sid] && s.retireBotAutomationSession(ctx, botID, sid) {
			retired++
		}
	}
	return retired
}

func (s *runtimeServer) reclaimAllFinishedBotAutomationChats(ctx context.Context) {
	m := s.agentSessions
	if m == nil {
		return
	}
	var bots []string
	seen := map[string]bool{}
	m.mu.Lock()
	for _, rec := range m.sessions {
		if isRetirableAutomationChatLocked(rec) && !seen[rec.Bot.BotID] {
			seen[rec.Bot.BotID] = true
			bots = append(bots, rec.Bot.BotID)
		}
	}
	m.mu.Unlock()
	for _, botID := range bots {
		if ctx.Err() != nil {
			return
		}
		s.reclaimFinishedBotAutomationChats(ctx, botID)
	}
}
