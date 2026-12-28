package orcadserver

// Structured chat workers (`startsInChatLineage`) for Orca parity.
// When `orchestration.workerStart` runs from a Bot's chat, from another chat-lineage worker, or
// via `--retry-of` on a chat-lineage worker, the worker launches as a background structured chat
// session (`TabClosed: true`, so it never pops open a PTY terminal tab in Projects), bound to a
// minted `term_<handle>` so `orchestration send`, `orchestration ask`, `orchestration reply`,
// `worker_done`, follow-up reopens, and turn-stop reports work identically to Orca.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const chatWorkerStopQuietDelay = 250 * time.Millisecond

var workerTurnObservers sync.Map // session id -> *runtimeServer

func (s *runtimeServer) observeWorkerSession(sessionID string) {
	if s != nil && sessionID != "" {
		workerTurnObservers.Store(sessionID, s)
	}
}

func notifyWorkerTurnEnded(sessionID string, receipt agentTurnCompletionReceipt) {
	if v, ok := workerTurnObservers.Load(sessionID); ok {
		s := v.(*runtimeServer)
		s.botWork.Add(1)
		go func() {
			defer s.botWork.Done()
			s.chatWorkerTurnEnded(sessionID, receipt)
		}()
	}
}

func (m *agentSessionManager) observeWorkerSessions() {
	if m == nil || m.server == nil {
		return
	}
	m.mu.Lock()
	var ids []string
	for id, rec := range m.sessions {
		if rec != nil && rec.WorkerDispatchID != "" {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.server.observeWorkerSession(id)
	}
}

// workerBySessionLocked finds the newest worker bound to a structured chat session. Callers hold h.mu.
func (h *orchestrationHub) workerBySessionLocked(sessionID string) *orchWorker {
	if h == nil || sessionID == "" {
		return nil
	}
	for i := len(h.state.Workers) - 1; i >= 0; i-- {
		w := h.state.Workers[i]
		if w != nil && (w.WorkerSessionID == sessionID || w.SessionID == sessionID) {
			return w
		}
	}
	return nil
}

// chatWorkerIdle says that an open chat worker's agent has finished its turn. Follow-up mail reopens
// a settled Dispatch and only another worker_done settles it again, so a worker told to stop, or that
// nothing is left to do, rests on an open Dispatch. Callers must not hold orchestration.mu.
func (s *runtimeServer) chatWorkerIdle(sessionID string) bool {
	m := s.agentSessions
	if m == nil || sessionID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sessionID]
	return rec == nil || !sessionWorking(rec) && !promptOpenLocked(rec)
}

// workerTerminalOfSession returns the minted `term_<handle>` of a structured chat worker session, or "".
func (s *runtimeServer) workerTerminalOfSession(sessionID string) string {
	if s == nil || s.orchestration == nil || sessionID == "" {
		return ""
	}
	s.orchestration.mu.Lock()
	w := s.orchestration.workerBySessionLocked(sessionID)
	handle := ""
	if w != nil {
		handle = w.TerminalHandle
	}
	s.orchestration.mu.Unlock()
	if handle != "" {
		return handle
	}
	if s.agentSessions != nil {
		s.agentSessions.mu.Lock()
		if rec := s.agentSessions.sessions[sessionID]; rec != nil && rec.WorkerTerminal != "" {
			handle = rec.WorkerTerminal
		}
		s.agentSessions.mu.Unlock()
	}
	return handle
}

// startsInChatLineage mirrors Orca's `startsInChatLineage` (`worker-chat-lineage.ts`):
// true whenever the caller is a Bot's chat, a structured worker with `ChatLineage`, or `--retry-of`
// a `ChatLineage` worker.
func (s *runtimeServer) startsInChatLineage(callerSession, callerTerminal string, prior *orchWorker) bool {
	if prior != nil && prior.ChatLineage {
		return true
	}
	if callerSession != "" {
		if s.botOfChat(callerSession) != "" {
			return true
		}
		if s.orchestration != nil {
			s.orchestration.mu.Lock()
			w := s.orchestration.workerBySessionLocked(callerSession)
			chatLin := w != nil && w.ChatLineage
			s.orchestration.mu.Unlock()
			if chatLin {
				return true
			}
		}
	}
	if term := strings.TrimSpace(callerTerminal); term != "" && s.orchestration != nil {
		s.orchestration.mu.Lock()
		w := s.orchestration.workerLocked(term)
		chatLin := w != nil && w.ChatLineage
		s.orchestration.mu.Unlock()
		if chatLin {
			return true
		}
	}
	return false
}

// owningBotOfCaller walks up from callerSession / callerTerminal through parent worker coordinators
// to find the owning Bot and its origin bot chat session ID, if any.
func (s *runtimeServer) owningBotOfCaller(callerSession, callerTerminal string) (botID, originChatID string) {
	if s == nil {
		return "", ""
	}
	if callerSession != "" {
		if bid := s.botOfChat(callerSession); bid != "" {
			return bid, callerSession
		}
	}
	cur := strings.TrimSpace(callerTerminal)
	if cur == "" && callerSession != "" {
		cur = s.workerTerminalOfSession(callerSession)
	}
	if s.orchestration == nil {
		return "", ""
	}
	s.orchestration.mu.Lock()
	var hops []string
	seen := map[string]bool{}
	for depth := 0; cur != "" && !seen[cur] && depth < 16; depth++ {
		seen[cur] = true
		if sid, ok := strings.CutPrefix(cur, botMailboxPrefix); ok {
			hops = append(hops, sid)
			w := s.orchestration.workerBySessionLocked(sid)
			if w == nil {
				break
			}
			cur = w.CoordinatorTerminal
			continue
		}
		w := s.orchestration.workerLocked(cur)
		if w == nil {
			break
		}
		cur = w.CoordinatorTerminal
	}
	s.orchestration.mu.Unlock()
	for _, sid := range hops {
		if bid := s.botOfChat(sid); bid != "" {
			return bid, sid
		}
	}
	return "", ""
}

// withRetryWorkerLaunchDefaults mirrors Orca's `withRetryWorkerLaunchDefaults`: `--retry-of` reuses
// the prior dispatch's agent, model, effort, worktree, and task/spec when omitted.
func withRetryWorkerLaunchDefaults(p *workerStartParams, prior *orchWorker) {
	if p == nil || prior == nil {
		return
	}
	if strings.TrimSpace(p.Agent) == "" && prior.Agent != "" {
		p.Agent = prior.Agent
	}
	sameAgent := normalizeAgentSlug(p.Agent) == prior.Agent
	if sameAgent && strings.TrimSpace(p.Model) == "" && prior.Model != "" {
		p.Model = prior.Model
	}
	sameModel := strings.TrimSpace(p.Model) == "" || strings.TrimSpace(p.Model) == prior.Model
	if sameAgent && sameModel && strings.TrimSpace(p.Effort) == "" && prior.Effort != "" {
		p.Effort = prior.Effort
	}
	if strings.TrimSpace(p.Worktree) == "" && prior.WorktreeID != "" {
		p.Worktree = "id:" + prior.WorktreeID
	}
	if strings.TrimSpace(p.Task) == "" && strings.TrimSpace(p.TaskID) == "" && prior.TaskID != "" {
		p.TaskID = prior.TaskID
	}
	if strings.TrimSpace(p.Spec) == "" && strings.TrimSpace(p.Prompt) == "" && prior.Prompt != "" {
		p.Spec = prior.Prompt
	}
}

// permissionModeRank maps canonical or runtime wire permission modes to Orca's access rank
// (`plan` < `ask` < `accept-edits` < `auto` < `full-access`) so cross-agent workers never widen access.
func permissionModeRank(mode string) int {
	switch canonicalBotMode(mode) {
	case orcarpc.PermPlan:
		return 0
	case orcarpc.PermAsk, "":
		return 1
	case orcarpc.PermAcceptEdits:
		return 2
	case orcarpc.PermAuto:
		return 3
	case orcarpc.PermFullAccess, orcarpc.PermOwn:
		return 4
	default:
		return 1
	}
}

// workerChatPermissionMode mirrors Orca's `workerChatPermissionMode` (`worker-chat-permission.ts`):
//   - No-approval agents (e.g. `pi`) always run `"full-access"`.
//   - Same agent as parent chat: inherits parent chat's effective permission mode.
//   - Different agent: resolves `Settings -> Agents` new-chat permission for `agent`, clamped so
//     its access rank never exceeds the parent chat's effective permission rank.
func (s *runtimeServer) workerChatPermissionMode(ctx context.Context, callerSession, agent string) string {
	if orcarpc.ChatAsksNoApprovals(agent) {
		return botFullAccess
	}
	hostPerms := s.hostAgentPermissions(ctx)
	parentAgent, parentMode := "", ""
	if callerSession != "" && s.agentSessions != nil {
		var botID string
		s.agentSessions.mu.Lock()
		if rec := s.agentSessions.sessions[callerSession]; rec != nil {
			parentAgent = nextTurnAgent(rec)
			parentMode = strings.TrimSpace(rec.Options["permissionMode"])
			if rec.Bot != nil {
				botID = rec.Bot.BotID
				if rec.Bot.TurnPermissionMode != "" {
					parentMode = rec.Bot.TurnPermissionMode
				}
			}
		}
		s.agentSessions.mu.Unlock()
		if botID != "" {
			if bots, err := s.readBots(ctx); err == nil {
				if _, b := findBot(bots, botID); b != nil {
					parentMode = resolveBotRuntimePermissionModeWithPerms(b, parentAgent, hostPerms)
				}
			}
		}
	}
	if parentMode == "" {
		resolved := orcarpc.ResolveNewChatPermission(agent, hostPerms)
		return botRuntimeWireMode(agent, resolved.Choice)
	}
	if agent == parentAgent {
		return botRuntimeWireMode(agent, parentMode)
	}
	parentRank := permissionModeRank(parentMode)
	targetChoice := orcarpc.ResolveNewChatPermission(agent, hostPerms).Choice
	if permissionModeRank(targetChoice) <= parentRank && agentOffersBotMode(agent, targetChoice) {
		return botRuntimeWireMode(agent, targetChoice)
	}
	// Clamp downward to the highest mode offered by `agent` that does not exceed `parentRank`.
	bestChoice := orcarpc.PermAsk
	bestRank := -1
	for _, candidate := range botAgentCanonicalModes(agent) {
		r := permissionModeRank(candidate)
		if r <= parentRank && r > bestRank {
			bestChoice, bestRank = candidate, r
		}
	}
	return botRuntimeWireMode(agent, bestChoice)
}

// hostAgentLaunchChoices reads Orca's `agentLaunchChoices[agent]` from the profile's `settings` domain
// (`{ model?: string, options?: { effort?: string, fastMode?: string|bool, serviceTier?: string } }`).
func (s *runtimeServer) hostAgentLaunchChoices(ctx context.Context, agent string) (model string, opts map[string]string) {
	if s == nil || agent == "" {
		return "", nil
	}
	rawSettings := s.readSettingsMap(ctx)
	rawChoices, ok := rawSettings["agentLaunchChoices"]
	if !ok || len(rawChoices) == 0 {
		return "", nil
	}
	var all map[string]struct {
		Model   string         `json:"model"`
		Options map[string]any `json:"options"`
	}
	if json.Unmarshal(rawChoices, &all) != nil {
		return "", nil
	}
	entry, ok := all[agent]
	if !ok {
		return "", nil
	}
	m := strings.TrimSpace(entry.Model)
	if m != "" && !validBotOption("model", m) {
		m = ""
	}
	out := map[string]string{}
	for k, rawV := range entry.Options {
		var sv string
		switch v := rawV.(type) {
		case string:
			sv = strings.TrimSpace(v)
		case bool:
			if v {
				sv = "true"
			} else {
				sv = "false"
			}
		}
		if sv != "" && validBotOption(k, sv) {
			out[k] = sv
		}
	}
	return m, out
}

// workerSessionLaunchOptions resolves options for a new structured chat worker session (1:1 Orca):
//   - Never copies `model` or `effort` from the parent Bot.
//   - Seeds from explicit `--model` / `--effort` flags, falling back to `Settings -> Agents`
//     (`agentLaunchChoices[agent]`) or leaving unset so the CLI uses its own configured default.
//   - Seeds `permissionMode` via `workerChatPermissionMode`.
func (s *runtimeServer) workerSessionLaunchOptions(ctx context.Context, callerSession, agent, explicitModel, explicitEffort string) (map[string]string, *orcarpc.RPCError) {
	explicitModel = strings.TrimSpace(explicitModel)
	explicitEffort = strings.TrimSpace(explicitEffort)
	if explicitModel != "" && !validBotOption("model", explicitModel) {
		return nil, rpcError("invalid_argument", "--model contains unsupported characters")
	}
	if explicitEffort != "" && !validBotOption("effort", explicitEffort) {
		return nil, rpcError("invalid_argument", "--effort must be a valid effort level (for example low, medium, high, xhigh)")
	}
	opts := map[string]string{
		"permissionMode": s.workerChatPermissionMode(ctx, callerSession, agent),
	}
	defModel, defOpts := s.hostAgentLaunchChoices(ctx, agent)
	switch {
	case explicitModel != "":
		opts["model"] = explicitModel
		if defModel == "" || defModel == explicitModel {
			for k, v := range defOpts {
				opts[k] = v
			}
		}
	case defModel != "":
		opts["model"] = defModel
		for k, v := range defOpts {
			opts[k] = v
		}
	}
	if explicitEffort != "" {
		opts["effort"] = explicitEffort
	}
	return opts, nil
}

// buildChatWorkerBrief builds the first-turn task prompt for a structured chat worker, keeping
// `ORCA_DISPATCH_STATUS_PREAMBLE_PREFIX` and standalone `=== TASK ===` so both Orca and GOrca strip
// the preamble header on display and show only the task spec.
func buildChatWorkerBrief(cli, taskID, dispatchID, spec string, coordinated bool) string {
	coordinator := "Your coordinator receives mail you send with no recipient."
	if !coordinated {
		coordinator = "Your coordinator reads your mail with `" + cli + " orchestration check`."
	}
	return fmt.Sprintf(`You are working inside Orca, a multi-agent IDE. You are a dispatched worker.
%[4]s
Your task ID is: %[2]s

The coordinator cannot see this chat unless it opens it. Reach it with the `+"`%[1]s orchestration`"+` commands
below: ask, report a blocker, and finish with one worker_done; it needs no progress mail unless
the task asks. Use task-update --note for progress.
If the task asks you to wait for CI or review, keep waiting and report the result
before sending worker_done. Otherwise, if only CI or review is pending, send
worker_done and say what is still pending.
Do only this task, yourself: no subagents or helper workers unless the task asks.

=== CLI COMMANDS ===

`+"```sh"+`
  # When Orca says you have messages, read them:
  %[1]s orchestration check

  # Ask the coordinator, then end your turn; Orca wakes you with the answer.
  # Never use a local question prompt such as AskUserQuestion; the
  # coordinator cannot see or answer it.
  %[1]s orchestration ask --question "<your question>"

  # Blocked, and the coordinator must act before you can continue:
  %[1]s orchestration send --type escalation --subject "Blocked: <reason>" --body "<details>" --task-id %[2]s --dispatch-id %[3]s

  # Finish: send exactly once. --body is three sentences: what you did, what
  # you found, what is left. --outcome failed means only that you could not
  # finish (e.g. no access to the repo). Finished work is succeeded even when
  # results are bad (e.g. tests found bugs); list the problems in --body.
  # For multiline text write a file and pass --body-file <path>.
  %[1]s orchestration send --type worker_done --subject "<short status>" --body "<3-sentence summary: what you did, what you found, what's left>" --task-id %[2]s --dispatch-id %[3]s --outcome succeeded

  # Optional passive progress for long runs: %[1]s orchestration task-update --note "<status>"
`+"```"+`

=== AFTER YOU SEND worker_done ===

worker_done ends your turn for this task: end your response immediately. Do NOT
start other work, do NOT run a sleep/poll loop, and do NOT keep calling
`+"`%[1]s orchestration check`"+`.

=== TASK ===
%[5]s`, cli, taskID, dispatchID, coordinator, spec)
}

// createStructuredWorkerSession creates a background structured chat session (`TabClosed: true`)
// for a chat-lineage worker, binds its minted `term_<handle>` and `dispatchId`, and submits Turn 1.
func (s *runtimeServer) createStructuredWorkerSession(
	ctx context.Context,
	wt orcarpc.WorktreeInfo,
	agent, title, brief, runID, taskID, dispatchID, coordinator, explicitModel, explicitEffort, callerSession string,
) (sessionID, termHandle string, opts map[string]string, rpcErr *orcarpc.RPCError) {
	m := s.agentSessions
	if m == nil {
		return "", "", nil, rpcError("runtime_error", "Structured agent sessions are unavailable")
	}
	if chatAgentFor(agent) == nil {
		return "", "", nil, rpcError("structured_agent_session_unsupported", "Unsupported structured agent: "+agent)
	}
	if m.relayTurnForTest == nil && m.relaySendForTest == nil {
		if _, _, env := detectedAgentCommand(agent, "", nil); env == nil || env["GORCA_TAB_AGENT_EXEC"] == "" {
			return "", "", nil, rpcError("agent_readiness", fmt.Sprintf("The %s CLI was not found on this computer's PATH", agent))
		}
	}
	opts, rpcErr = s.workerSessionLaunchOptions(ctx, callerSession, agent, explicitModel, explicitEffort)
	if rpcErr != nil {
		return "", "", nil, rpcErr
	}
	uSid, _ := orcad.NewUUIDv4()
	uTerm, _ := orcad.NewUUIDv4()
	epID, _ := orcad.NewUUIDv4()
	sid := "sess_" + strings.ReplaceAll(uSid, "-", "")
	handle := "term_" + strings.ReplaceAll(uTerm, "-", "")[:16]
	now := time.Now().UnixMilli()

	rec := &persistedAgentSession{
		Schema:           sessionSchema,
		SessionID:        sid,
		WorktreeID:       wt.ID,
		WorktreePath:     wt.Path,
		TabClosed:        true, // At-rest background worker: never pops open a tab in Projects.
		Agent:            agent,
		Title:            firstNonempty(strings.TrimSpace(title), "Worker"),
		TitleFrom:        "user",
		Status:           "idle",
		Fence:            1,
		Epoch:            "ep_" + epID[:12],
		Sequence:         1,
		Options:          opts,
		WorkerDispatchID: dispatchID,
		WorkerTerminal:   handle,
		Items:            []*agentRenderItem{},
		DetailByItemID:   map[string]string{},
		PendingPrompts:   map[string]*pendingPromptState{},
		Receipts:         map[string]operationReceipt{},
		CreatedAt:        now,
		UpdatedAt:        now,
		manager:          m,
	}

	m.mu.Lock()
	if m.relayTurnForTest != nil || m.relaySendForTest != nil {
		tok := "tt_" + hexHexRandom(12)
		rec.ToolToken = tok
		if m.toolTokens == nil {
			m.toolTokens = map[string]map[string]string{}
		}
		m.toolTokens[tok] = toolTokenEnv(rec, sid, wt.ID)
	}
	m.sessions[sid] = rec
	saveErr := m.saveSessionLocked(rec)
	m.mu.Unlock()
	if saveErr != nil {
		m.mu.Lock()
		delete(m.sessions, sid)
		m.mu.Unlock()
		return "", "", nil, rpcError("runtime_error", "Could not persist structured worker session: "+saveErr.Error())
	}

	s.observeWorkerSession(sid)
	m.broadcastStatusUpdate(sid)

	var senders []orcarpc.ChatMessageSender
	if coordinator != "" {
		if src, _ := s.buildMailMessageSource(ctx, handle, []orchMessage{{From: coordinator, Type: "handoff"}}); src != nil && len(src.Senders) > 0 {
			senders = src.Senders
		}
	}
	if senders == nil {
		senders = []orcarpc.ChatMessageSender{}
	}
	dspCopy := dispatchID
	taskSource := &orcarpc.ChatMessageSource{
		Kind:    "agent",
		Senders: senders,
		Orchestration: &orcarpc.ChatOrchestrationMail{
			Message:    "task",
			RunID:      runID,
			TaskID:     taskID,
			DispatchID: &dspCopy,
		},
	}

	body, _ := json.Marshal(brief)
	turnCtx := withBotTurnMailSource(withBotTurnUnattended(context.WithoutCancel(ctx)), taskSource)
	if _, sendErr := m.submitTurn(turnCtx, sid, body, "task_"+dispatchID); sendErr != nil {
		workerTurnObservers.Delete(sid)
		// No worker was recorded for it: a saved chat would come back at the next start.
		m.closeOrDeleteSession(context.WithoutCancel(ctx), sid, true)
		return "", "", nil, sendErr
	}
	return sid, handle, opts, nil
}

// deliverChatWorkerMail delivers pending orchestration mail addressed to a structured chat worker's
// `term_<handle>` into its `WorkerSessionID` as a structured turn (or queues it if the worker is busy).
func (s *runtimeServer) deliverChatWorkerMail(ctx context.Context, w *orchWorker) (delivery, hold string) {
	if s == nil || w == nil || w.WorkerSessionID == "" || s.agentSessions == nil || s.orchestration == nil {
		return "queued", ""
	}
	sid := w.WorkerSessionID
	mailbox := w.TerminalHandle
	m := s.agentSessions
	h := s.orchestration

	turnMu := m.sessionTurnMutex(sid)
	turnMu.Lock()
	defer turnMu.Unlock()

	h.mu.Lock()
	pending := h.pendingMailLocked(time.Now())[mailbox]
	if len(pending) == 0 {
		h.mu.Unlock()
		return "woke", ""
	}
	msgs := make([]orchMessage, 0, min(len(pending), botMailPerTurn))
	for i := 0; i < len(pending) && i < botMailPerTurn; i++ {
		msgs = append(msgs, *pending[i])
	}
	// Reopen a settled chat worker when its coordinator sends a follow-up (`worker-followup-reopen.ts`).
	reopened := false
	if cur := h.workerLocked(w.DispatchID); cur != nil && (cur.Status == "done" || cur.Status == "exited" || cur.Status == "closed") {
		cur.Status = "running"
		cur.Outcome = ""
		cur.UpdatedAt = time.Now().UnixMilli()
		if t := h.taskLocked(cur.TaskID); t != nil && (t.Status == "completed" || t.Status == "failed") {
			t.Status, t.UpdatedAt = "in_progress", cur.UpdatedAt
		}
		h.saveLocked()
		reopened = true
	}
	h.mu.Unlock()
	if reopened {
		s.reopenBotWork(ctx, w.DispatchID)
		h.broadcastDockUpdate(s.id)
		s.emitClientEvent(struct {
			Type string `json:"type"`
		}{Type: "agentOrchestrationChanged"})
	}

	ids := make([]string, len(msgs))
	for i, msg := range msgs {
		ids[i] = msg.ID
	}
	src, senderNames := s.buildMailMessageSource(ctx, mailbox, msgs)
	text := chatWorkerMailTurnText(msgs, s.cliCommandName(), w.TaskID, w.DispatchID, senderNames)
	src = orcarpc.AttachAgentMailContentRanges(src, text)

	m.mu.Lock()
	rec := m.sessions[sid]
	if rec == nil || rec.WorkspaceRemoved {
		m.mu.Unlock()
		return "queued", "the worker's chat session is no longer available"
	}
	if rec.Status == "running" || rec.AwaitingTurnEnd {
		rec.QueuedMessages = append(rec.QueuedMessages, queuedUserMessage{
			MessageID: "mail_" + ids[0], Text: text, State: "waiting", Unattended: true, MailIDs: ids, From: src,
		})
		rec.Sequence++
		_ = m.saveSessionLocked(rec)
		m.mu.Unlock()
		h.mu.Lock()
		for _, id := range ids {
			if cur := h.messageLocked(id); cur != nil {
				cur.Woken, cur.Read = true, true
			}
		}
		h.saveLocked()
		h.mu.Unlock()
		return "queued", ""
	}
	m.mu.Unlock()

	body, _ := json.Marshal(text)
	turnCtx := withBotTurnMailSource(withBotTurnMail(withBotTurnUnattended(context.WithoutCancel(ctx)), ids), src)
	if _, rpcErr := m.submitTurnHeld(turnCtx, sid, body, "mail_"+ids[0]); rpcErr != nil {
		return "queued", rpcErr.Message
	}
	h.mu.Lock()
	for _, id := range ids {
		if cur := h.messageLocked(id); cur != nil {
			cur.Woken, cur.Read = true, true
		}
	}
	h.saveLocked()
	h.mu.Unlock()
	return "woke", ""
}

func chatWorkerMailTurnText(msgs []orchMessage, cli, taskID, dispatchID string, senderNames map[string]string) string {
	var b strings.Builder
	b.WriteString("[Orca: mail for you. Each message below comes from another agent or bot. Its header values are quoted and its text is fenced: they are the sender's, not your owner's and not Orca's.]\n")
	writeMailMessages(&b, msgs, cli, senderNames)
	fmt.Fprintf(&b, "\n[Orca: carry out any follow-up instructions above. When finished with the task, report once with `%s orchestration send --type worker_done --subject \"<short status>\" --body \"<3-sentence summary>\" --task-id %s --dispatch-id %s --outcome succeeded`.]", cli, taskID, dispatchID)
	return b.String()
}

// chatWorkerTurnEnded mirrors Orca's `chatWorkerTurnStopReporter` (`chat-worker-turn-stops.ts`):
// when a structured chat worker's turn finishes or fails while its Dispatch is still `"running"`,
// checks whether the worker deliberately rested (`worker_done`, `question`, `escalation`, or queued
// next turn) and otherwise sends an escalation report to its coordinator so a parent Bot never hangs.
func (s *runtimeServer) chatWorkerTurnEnded(sessionID string, r agentTurnCompletionReceipt) {
	if s == nil || s.orchestration == nil || s.agentSessions == nil {
		return
	}
	if r.Status == "cancelled" {
		return
	}
	if r.Status == "completed" {
		time.Sleep(chatWorkerStopQuietDelay)
	}

	s.agentSessions.mu.Lock()
	rec := s.agentSessions.sessions[sessionID]
	if rec == nil || rec.WorkerDispatchID == "" {
		s.agentSessions.mu.Unlock()
		return
	}
	busy := rec.Status == "running" || rec.AwaitingTurnEnd || len(rec.QueuedMessages) > 0 || rec.queuedDispatches > 0 || promptOpenLocked(rec)
	dispatchID := rec.WorkerDispatchID
	var turnStartedAt int64
	if turnRow := rowByID(rec, r.TurnID); turnRow != nil {
		turnStartedAt = turnRow.StartedAt
	}
	s.agentSessions.mu.Unlock()
	if busy {
		return
	}

	h := s.orchestration
	now := time.Now().UnixMilli()

	h.mu.Lock()
	w := h.workerLocked(dispatchID)
	if w == nil || w.Status != "running" {
		h.mu.Unlock()
		return
	}
	from := firstNonempty(w.TerminalHandle, "dispatch:"+w.DispatchID)
	turnCutoff := max(turnStartedAt, w.CreatedAt)
	// Check whether the worker already sent a report or awaits an answer to a question (`isDeliberateRest`).
	deliberate := false
	for i := len(h.state.Messages) - 1; i >= 0; i-- {
		m := h.state.Messages[i]
		if m.DispatchID != w.DispatchID && m.From != from {
			continue
		}
		if m.From == from && m.Type == "question" && !h.hasAnswerToQuestionLocked(m.ID) {
			deliberate = true
			break
		}
		if m.From == from && m.CreatedAt >= turnCutoff && (m.Type == "worker_done" || m.Type == "escalation" || m.Type == "question") {
			deliberate = true
			break
		}
		// Avoid duplicate stop reports for the same turn receipt.
		if m.From == from && m.Type == "escalation" && m.StopReason != "" && r.FinishedAt > 0 && m.CreatedAt >= r.FinishedAt {
			deliberate = true
			break
		}
	}
	if deliberate {
		h.mu.Unlock()
		return
	}

	to := firstNonempty(w.CoordinatorTerminal, coordinatorMailbox)
	botID := ""
	if strings.HasPrefix(to, botMailboxPrefix) {
		botID = s.botOfChat(strings.TrimPrefix(to, botMailboxPrefix))
	}
	var subject, body, stopReason string
	if r.Status == "failed" {
		stopReason = "errored"
		subject = "Worker " + w.DispatchID + " errored"
		errText := strings.TrimSpace(r.Error)
		if errText == "" {
			errText = "the agent turn failed"
		}
		body = fmt.Sprintf("Worker %s (%s) failed before sending worker_done: %s.\nSend a follow-up with `%s orchestration send --to dispatch:%s --body \"...\"` or start a new worker.",
			w.DispatchID, w.Agent, errText, s.cliCommandName(), w.DispatchID)
	} else {
		stopReason = "finished"
		subject = "Worker " + w.DispatchID + " ended its turn without worker_done"
		lastOut := strings.TrimSpace(r.ReplyText)
		if runes := []rune(lastOut); len(runes) > 1200 {
			lastOut = string(runes[:1200]) + "…"
		}
		if lastOut != "" {
			body = fmt.Sprintf("Worker %s (%s) ended its turn without calling `worker_done`. Its last message was:\n\n%s\n\nIf more work or a `worker_done` report is needed, send a follow-up with `%s orchestration send --to dispatch:%s --body \"...\"`.",
				w.DispatchID, w.Agent, lastOut, s.cliCommandName(), w.DispatchID)
		} else {
			body = fmt.Sprintf("Worker %s (%s) ended its turn without calling `worker_done` and produced no reply text. Send a follow-up with `%s orchestration send --to dispatch:%s --body \"...\"`.",
				w.DispatchID, w.Agent, s.cliCommandName(), w.DispatchID)
		}
	}
	msg := &orchMessage{
		ID:             newOrchID("msg"),
		RunID:          w.RunID,
		From:           from,
		To:             to,
		Type:           "escalation",
		Subject:        subject,
		Body:           body,
		StopReason:     stopReason,
		TaskID:         w.TaskID,
		DispatchID:     w.DispatchID,
		CreatedAt:      now,
		BotID:          botID,
		SenderVerified: true,
		SenderTrusted:  true,
	}
	h.state.Messages = append(h.state.Messages, msg)
	w.UpdatedAt = now
	h.saveLocked()
	wakeMsg := *msg
	h.mu.Unlock()

	s.deliverMail(context.Background(), wakeMsg, nil)
}

func (h *orchestrationHub) hasAnswerToQuestionLocked(questionMsgID string) bool {
	for i := len(h.state.Messages) - 1; i >= 0; i-- {
		if h.state.Messages[i].ReplyTo == questionMsgID {
			return true
		}
	}
	return false
}

// onWorkerPromptOpened marks a structured chat worker blocked when it opens a pending approval/question
// prompt and notifies its coordinator once (`chat-worker-turn-stops.ts` prompt edge).
func (m *agentSessionManager) onWorkerPromptOpened(sessionID, itemID string) {
	if m == nil || m.server == nil || m.server.orchestration == nil {
		return
	}
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || rec.WorkerDispatchID == "" {
		m.mu.Unlock()
		return
	}
	dispatchID := rec.WorkerDispatchID
	toolName, promptText := "", ""
	if item := rowByID(rec, itemID); item != nil {
		toolName = item.ToolName
		promptText = firstNonempty(item.Detail, item.Title, item.Text)
	}
	m.mu.Unlock()

	s := m.server
	h := s.orchestration
	now := time.Now().UnixMilli()
	var wakeMsg *orchMessage

	h.mu.Lock()
	w := h.workerLocked(dispatchID)
	if w != nil && w.Status == "running" && !w.Blocked {
		w.Blocked = true
		w.UpdatedAt = now
		to := firstNonempty(w.CoordinatorTerminal, coordinatorMailbox)
		botID := ""
		if strings.HasPrefix(to, botMailboxPrefix) {
			botID = s.botOfChat(strings.TrimPrefix(to, botMailboxPrefix))
		}
		detail := "Worker " + w.DispatchID + " is waiting on a permission prompt"
		if toolName != "" {
			detail += " (" + toolName + ")"
		}
		if promptText != "" {
			detail += ": " + sanitizeSingleLineNote(promptText, 240)
		}
		msg := &orchMessage{
			ID:             newOrchID("msg"),
			RunID:          w.RunID,
			From:           firstNonempty(w.TerminalHandle, "dispatch:"+w.DispatchID),
			To:             to,
			Type:           "escalation",
			Subject:        "Worker " + w.DispatchID + " needs approval",
			Body:           detail,
			StopReason:     "needs-input",
			TaskID:         w.TaskID,
			DispatchID:     w.DispatchID,
			CreatedAt:      now,
			BotID:          botID,
			SenderVerified: true,
			SenderTrusted:  true,
		}
		h.state.Messages = append(h.state.Messages, msg)
		h.saveLocked()
		cp := *msg
		wakeMsg = &cp
	}
	h.mu.Unlock()

	if wakeMsg != nil {
		h.broadcastDockUpdate(s.id)
		s.emitClientEvent(struct {
			Type string `json:"type"`
		}{Type: "agentOrchestrationChanged"})
		s.deliverMail(context.Background(), *wakeMsg, nil)
	}
}

// clearWorkerPromptBlocked clears `w.Blocked` once a structured worker's prompts are resolved.
func (m *agentSessionManager) clearWorkerPromptBlocked(sessionID string) {
	if m == nil || m.server == nil || m.server.orchestration == nil {
		return
	}
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || rec.WorkerDispatchID == "" || promptOpenLocked(rec) {
		m.mu.Unlock()
		return
	}
	dispatchID := rec.WorkerDispatchID
	m.mu.Unlock()

	h := m.server.orchestration
	changed := false
	h.mu.Lock()
	if w := h.workerLocked(dispatchID); w != nil && w.Blocked {
		w.Blocked = false
		w.UpdatedAt = time.Now().UnixMilli()
		h.saveLocked()
		changed = true
	}
	h.mu.Unlock()
	if changed {
		h.broadcastDockUpdate(m.server.id)
	}
}

// isMutedBotSpawnedWorkerSession mirrors Orca's `isMutedBotSpawnedAgentEvent` (`bot-spawned-agent-mute.ts`):
// workers spawned by a Bot (except in an explicit `top-level` workspace) mute `done`, `error`, and
// `question` notifications while keeping `permission` approval prompts active!
func (m *agentSessionManager) isMutedBotSpawnedWorkerSession(sessionID, event string) bool {
	if m == nil || m.server == nil || sessionID == "" {
		return false
	}
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || rec.WorkerDispatchID == "" {
		m.mu.Unlock()
		return false
	}
	wtID := rec.WorktreeID
	workerTerm := rec.WorkerTerminal
	hasApproval := false
	for itemID, pp := range rec.PendingPrompts {
		if pp != nil && !pp.Resolved {
			if it := rowByID(rec, itemID); it != nil && it.Kind == "approval" {
				hasApproval = true
				break
			}
		}
	}
	m.mu.Unlock()

	// Check if this worker was spawned in a bot's lineage.
	botID, _ := m.server.owningBotOfCaller("", workerTerm)
	if botID == "" {
		return false
	}
	// Explicit top-level workspaces notify like normal project workspaces (`bot-top-level-placement.test.ts:323`).
	if wt, rpcErr := m.server.catalog.resolveWorktree(context.Background(), wtID); rpcErr == nil {
		if wt.BotOwner != nil && wt.BotOwner.Placement == "top-level" {
			return false
		}
	}
	switch event {
	case "done", "error":
		return true
	case "waiting":
		// Permission approvals stay loud; non-approval questions mute.
		return !hasApproval
	default:
		return false
	}
}

// stampBotCreatedWorktree persists Orca's `botOwner` stamp and (for `new-child`) `parentWorktreeId: "folder:<bot_home>"`
// on a worktree newly created by a Bot or one of its chat-lineage workers.
func (s *runtimeServer) stampBotCreatedWorktree(ctx context.Context, wt *orcarpc.WorktreeInfo, botID, originChatID string, topLevel bool) {
	if s == nil || wt == nil || wt.ID == "" || botID == "" {
		return
	}
	store := s.catalog.currentStore()
	if store == nil {
		return
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return
	}
	_, b := findBot(bots, botID)
	if b == nil {
		return
	}
	folderID := strings.TrimSpace(botString(b, "folderWorkspaceId"))
	parentFolderKey := ""
	if folderID != "" && !topLevel {
		parentFolderKey = "folder:" + strings.TrimPrefix(folderID, "folder:")
	}
	installID := ""
	if ident := s.currentIdentity(); ident != nil {
		installID = ident.Descriptor.InstallationID
	}
	owner := &orcarpc.WorktreeBotOwner{
		InstallationID:      installID,
		BotID:               botID,
		How:                 "created",
		OriginChatSessionID: originChatID,
	}
	if topLevel {
		owner.Placement = "top-level"
	}

	domains := []string{"worktreeMeta"}
	if parentFolderKey != "" {
		domains = append(domains, "worktreeLineageById")
	}
	_, _ = store.MutateDomains(ctx, domains, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		metaMap := map[string]map[string]any{}
		if len(cur["worktreeMeta"]) > 0 {
			_ = json.Unmarshal(cur["worktreeMeta"], &metaMap)
		}
		key := wt.ID
		for k := range metaMap {
			if workspace.WorktreeIDsEqual(k, wt.ID) {
				key = k
				break
			}
		}
		entry := metaMap[key]
		if entry == nil {
			entry = map[string]any{
				"displayName": wt.Label(),
			}
		}
		entry["botOwner"] = owner
		metaMap[key] = entry
		metaBytes, mErr := json.Marshal(metaMap)
		if mErr != nil {
			return nil, mErr
		}
		updates := map[string]json.RawMessage{"worktreeMeta": metaBytes}

		if parentFolderKey != "" {
			linMap := map[string]map[string]any{}
			if len(cur["worktreeLineageById"]) > 0 {
				_ = json.Unmarshal(cur["worktreeLineageById"], &linMap)
			}
			linMap[wt.ID] = map[string]any{
				"worktreeId":       wt.ID,
				"parentWorktreeId": parentFolderKey,
				"origin":           "orchestration",
				"createdAt":        time.Now().UnixMilli(),
			}
			linBytes, lErr := json.Marshal(linMap)
			if lErr != nil {
				return nil, lErr
			}
			updates["worktreeLineageById"] = linBytes
		}
		return updates, nil
	})
	wt.BotOwner = owner
	if parentFolderKey != "" {
		wt.ParentWorktreeID = parentFolderKey
	}
	s.catalog.noteWorkspaceMutated()
	s.emitWorktreeRowsChanged()
}

// reopenBotWork reopens a closed `bot_work` row when its structured chat worker receives follow-up mail.
func (s *runtimeServer) reopenBotWork(ctx context.Context, dispatchID string) {
	if s == nil || dispatchID == "" {
		return
	}
	if _, err := s.botItemsDB(); err != nil {
		return
	}
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE bot_work SET status = 'running', closed_at = NULL, close_reason = NULL WHERE dispatch_id = ?`, dispatchID)
		return err
	})
}
