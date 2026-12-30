package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// coordinatorMailbox holds mail for a coordinator that is not running in a
// GOrca terminal. It is read by a `check` with no terminal of its own.
const coordinatorMailbox = "coordinator"

// workerPromptEnv carries the dispatch brief into the agent's argv. Passing it
// as data keeps a multi-kilobyte prompt out of shell quoting.
const workerPromptEnv = "GORCA_WORKER_PROMPT"

// workerWakeDelay separates typed text from Enter so agent TUIs submit it
// instead of treating the pair as one paste.
const workerWakeDelay = 200 * time.Millisecond

// workerCloseDelay lets a worker's final output reach the screen before its tab closes.
const workerCloseDelay = 3 * time.Second

// agentPromptArgs mirrors how Orca hands an initial prompt to each terminal
// agent GOrca launches (Orca's TUI agent catalog). Agents that only accept a
// prompt after start-up are not listed; worker-start refuses them.
var agentPromptArgs = map[string]struct{ before, after string }{
	"claude":   {after: "--"},
	"codex":    {after: "--"},
	"pi":       {},
	"omp":      {},
	"cursor":   {},
	"opencode": {before: "--prompt"},
	"gemini":   {before: "--prompt-interactive"},
	"copilot":  {before: "-i"},
}

// agentModelFlag names the model flag of the agents that accept one.
var agentModelFlag = map[string]string{
	"claude": "--model", "codex": "--model", "pi": "--model", "omp": "--model",
	"cursor": "--model", "opencode": "--model", "gemini": "--model", "copilot": "--model",
}

var safeAgentArg = regexp.MustCompile(`^[A-Za-z0-9._:/@+=-]+$`)

// workerLaunchCommand builds the shell command that starts agent with the
// dispatch brief from workerPromptEnv. The executable path also travels as data.
func workerLaunchCommand(agent, model string, env map[string]string) (command, shell string, outEnv map[string]string, rpcErr *orcarpc.RPCError) {
	args, ok := agentPromptArgs[agent]
	if !ok {
		return "", "", nil, rpcError("invalid_argument", fmt.Sprintf("worker-start cannot pass a task to %q yet; use one of: claude, codex, gemini, opencode, copilot, cursor, pi, omp", agent))
	}
	if model != "" && !safeAgentArg.MatchString(model) {
		return "", "", nil, rpcError("invalid_argument", "--model contains unsupported characters")
	}
	base, shell, env := detectedAgentCommand(agent, "", env)
	if env == nil || env["GORCA_TAB_AGENT_EXEC"] == "" {
		return "", "", nil, rpcError("agent_readiness", fmt.Sprintf("The %s CLI was not found on this computer's PATH", agent))
	}
	powershell := runtime.GOOS == "windows" && shell != ""
	if runtime.GOOS == "windows" && !powershell {
		return "", "", nil, rpcError("unsupported", "worker-start needs PowerShell on Windows")
	}
	parts := []string{base}
	if model != "" {
		parts = append(parts, agentModelFlag[agent], model)
	}
	if args.before != "" {
		parts = append(parts, args.before)
	}
	if args.after != "" {
		sep := args.after
		if powershell {
			sep = "'" + sep + "'" // Windows PowerShell drops a bare -- before native commands.
		}
		parts = append(parts, sep)
	}
	if powershell {
		parts = append(parts, "$env:"+workerPromptEnv)
	} else {
		parts = append(parts, `"$`+workerPromptEnv+`"`)
	}
	return strings.Join(parts, " "), shell, env, nil
}

func (s *runtimeServer) cliCommandName() string {
	if s == nil {
		return botCLIName("")
	}
	return botCLIName(s.cliLauncher)
}

// botCLIText names this profile's CLI in a note or error a bot reads.
func (s *runtimeServer) botCLIText(text string) string {
	return botCLIText(text, s.cliCommandName())
}

// buildWorkerBrief is the preamble Orca gives a dispatched terminal worker,
// trimmed to the commands GOrca's runtime implements. The worker's own
// terminal identifies it, so commands need no --from.
func buildWorkerBrief(cli, taskID, dispatchID, spec string, coordinated bool) string {
	coordinator := "Your coordinator receives mail you send with no recipient."
	if !coordinated {
		coordinator = "Your coordinator is not in a GOrca terminal; it reads your mail with `" + cli + " orchestration check`."
	}
	return fmt.Sprintf(`You are working inside Orca, a multi-agent IDE. You are a dispatched worker.
%[4]s
Your task ID is: %[2]s

The coordinator cannot see this terminal. Reach it with the `+"`%[1]s orchestration`"+` commands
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

worker_done ends your turn for this task: return to an idle prompt. Do NOT
start other work, do NOT run a sleep/poll loop, and do NOT keep calling
`+"`%[1]s orchestration check`"+`. Orca closes this terminal unless the coordinator keeps it open.

=== TASK ===
%[5]s`, cli, taskID, dispatchID, coordinator, spec)
}

func taskTitleFromSpec(spec string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(spec), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > 80 {
		line = string(r[:77]) + "…"
	}
	return line
}

var workerNameUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)

func workerWorktreeName(name, title string) string {
	if n := strings.TrimSpace(name); n != "" {
		return n
	}
	slug := strings.Trim(workerNameUnsafe.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(slug) > 32 {
		slug = strings.Trim(slug[:32], "-")
	}
	if slug == "" {
		slug = "worker"
	}
	return slug
}

type workerStartParams struct {
	Spec            string `json:"spec"`
	Prompt          string `json:"prompt"`
	TaskTitle       string `json:"taskTitle"`
	DisplayName     string `json:"displayName"`
	Task            string `json:"task"`
	TaskID          string `json:"taskId"`
	Run             string `json:"run"`
	Worktree        string `json:"worktree"`
	Repo            string `json:"repo"`
	Name            string `json:"name"`
	BaseBranch      string `json:"baseBranch"`
	Agent           string `json:"agent"`
	Model           string `json:"model"`
	Effort          string `json:"effort"`
	RetryOf         string `json:"retryOf"`
	KeepOpen        bool   `json:"keepOpen"`
	CallerTerminal  string `json:"callerTerminal"`
	CallerWorktree  string `json:"callerWorktree"`
	On              string `json:"on"`
	CallerToolToken string `json:"callerToolToken"`
	Item            string `json:"item"`
	RetryRequest    string `json:"retryRequest"`
	// AdoptTaskID and ChatLineage come only from the paired Orca that coordinates the Run: its id
	// for the Task, and whether the worker belongs to a chat there. peer is set by the runtime.
	AdoptTaskID string `json:"adoptTaskId"`
	ChatLineage bool   `json:"chatLineage"`
	peer        *peerStart
}

// resolveWorkerWorktree picks the workspace a worker runs in, creating a Git
// worktree for new-child and new-top-level. New worktrees reach the sidebar
// through the same event as `gorca worktree create`.
func (s *runtimeServer) resolveWorkerWorktree(ctx context.Context, p workerStartParams, title string) (orcarpc.WorktreeInfo, bool, *orcarpc.RPCError) {
	sel := strings.TrimSpace(p.Worktree)
	switch sel {
	case "", "current", "active":
		caller := strings.TrimPrefix(strings.TrimSpace(p.CallerWorktree), "id:")
		if caller == "" && strings.TrimSpace(p.CallerToolToken) != "" && s.agentSessions != nil {
			if sid := s.sessionOfToolToken(p.CallerToolToken); sid != "" {
				s.agentSessions.mu.Lock()
				if rec := s.agentSessions.sessions[sid]; rec != nil {
					caller = strings.TrimPrefix(strings.TrimSpace(rec.WorktreeID), "id:")
				}
				s.agentSessions.mu.Unlock()
			}
		}
		if caller == "" {
			return orcarpc.WorktreeInfo{}, false, rpcError("invalid_argument", "--worktree current needs a GOrca terminal; pass --worktree <selector>")
		}
		wt, rpcErr := s.catalog.resolveWorktree(ctx, caller)
		return wt, false, rpcErr
	case "new-child", "new-top-level":
		repo := strings.TrimSpace(p.Repo)
		if repo == "" && sel == "new-child" {
			if caller := strings.TrimPrefix(strings.TrimSpace(p.CallerWorktree), "id:"); caller != "" {
				if wt, rpcErr := s.catalog.resolveWorktree(ctx, caller); rpcErr == nil {
					repo = "id:" + wt.RepoID
				}
			}
		}
		if repo == "" {
			return orcarpc.WorktreeInfo{}, false, rpcError("invalid_argument", sel+" needs --repo id:<repoId> (see `gorca repo list --json`)")
		}
		params := map[string]any{"repo": repo, "name": workerWorktreeName(p.Name, title)}
		if p.BaseBranch != "" {
			params["baseBranch"] = p.BaseBranch
		}
		out, rpcErr := s.dispatch(ctx, nil, localRequest("worktree.create", params)) // Same path as `gorca worktree create`, so the sidebar hears about it.
		if rpcErr != nil {
			return orcarpc.WorktreeInfo{}, false, rpcErr
		}
		wt := out.(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
		callerSession := s.sessionOfToolToken(p.CallerToolToken)
		if ownerBot, originChat := s.owningBotOfCaller(callerSession, p.CallerTerminal); ownerBot != "" {
			s.stampBotCreatedWorktree(ctx, &wt, ownerBot, originChat, sel == "new-top-level")
		}
		return wt, true, nil
	default:
		wt, rpcErr := s.catalog.resolveWorktree(ctx, sel)
		return wt, false, rpcErr
	}
}

func localRequest(method string, params any) localrpc.Request {
	return localrpc.Request{ID: "orch-" + method, Method: method, Params: mustJSON(params)}
}

// orchestrationWorkerStart launches an agent in its own tab with the dispatch
// brief, records the Dispatch, and returns its receipt.
func (s *runtimeServer) orchestrationWorkerStart(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var p workerStartParams
	if json.Unmarshal(raw, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid worker-start parameters")
	}
	if p.AdoptTaskID != "" {
		return nil, rpcError("invalid_argument", "Only the paired Orca coordinating a Run names its Task ids")
	}
	return s.startWorker(ctx, p)
}

func (s *runtimeServer) startWorker(ctx context.Context, p workerStartParams) (any, *orcarpc.RPCError) {
	h := s.orchestration
	var prior *orchWorker
	if retryOf := strings.TrimSpace(p.RetryOf); retryOf != "" {
		h.mu.Lock()
		prior = h.workerLocked(retryOf)
		if prior != nil {
			cp := *prior
			prior = &cp
		}
		h.mu.Unlock()
		if prior == nil {
			return nil, rpcError("not_found", "Dispatch not found: "+retryOf)
		}
		withRetryWorkerLaunchDefaults(&p, prior)
	}
	if p.peer == nil && (strings.TrimSpace(p.On) != "" || prior != nil && prior.Remote != nil) {
		return s.startRemoteWorker(ctx, p, prior)
	}
	spec := strings.TrimSpace(firstNonempty(p.Spec, p.Prompt))
	taskTitle := ""
	if id := firstNonempty(p.Task, p.TaskID); spec == "" && id != "" {
		// --task alone starts the Task as it was written.
		h.mu.Lock()
		t := h.taskLocked(id)
		if t != nil {
			taskTitle = t.Title
			spec = strings.TrimSpace(firstNonempty(t.Description, t.Title))
		}
		h.mu.Unlock()
		if t == nil {
			return nil, rpcError("not_found", "Task not found: "+id)
		}
	}
	if spec == "" {
		return nil, rpcError("invalid_argument", "--task, --spec or --spec-file is required")
	}
	agent := normalizeAgentSlug(p.Agent)
	if agent == "" {
		return nil, rpcError("invalid_argument", "--agent is required (for example --agent claude)")
	}
	explicitTitle := firstNonempty(strings.TrimSpace(p.TaskTitle), strings.TrimSpace(p.DisplayName))
	title := firstNonempty(explicitTitle, taskTitle, taskTitleFromSpec(spec))

	callerSession := s.sessionOfToolToken(p.CallerToolToken)
	chatLineage := s.startsInChatLineage(callerSession, p.CallerTerminal, prior) || p.peer != nil && p.ChatLineage
	useStructuredChat := chatLineage && s.agentSessions != nil && chatAgentFor(agent) != nil

	// Validate the launch before creating anything.
	if useStructuredChat {
		if _, rpcErr := s.workerSessionLaunchOptions(ctx, callerSession, agent, p.Model, p.Effort); rpcErr != nil {
			return nil, rpcErr
		}
		if s.agentSessions.relayTurnForTest == nil && s.agentSessions.relaySendForTest == nil {
			if _, _, env := detectedAgentCommand(agent, "", nil); env == nil || env["GORCA_TAB_AGENT_EXEC"] == "" {
				return nil, rpcError("agent_readiness", fmt.Sprintf("The %s CLI was not found on this computer's PATH", agent))
			}
		}
	} else {
		if _, _, _, rpcErr := workerLaunchCommand(agent, p.Model, nil); rpcErr != nil {
			return nil, rpcErr
		}
	}
	wt, created, rpcErr := s.resolveWorkerWorktree(ctx, p, title)
	if rpcErr != nil {
		return nil, rpcErr
	}

	now := time.Now().UnixMilli()
	workerID, dispatchID := newOrchID("wrk"), newOrchID("dsp")
	coordinator := s.workerCoordinator(callerSession, p.CallerTerminal)
	if p.peer != nil {
		coordinator = p.peer.address
	}
	itemBot := ""
	if item := strings.TrimSpace(p.Item); item != "" {
		// --item: the calling bot's own item, checked before anything starts.
		if itemBot = s.botOfChat(callerSession); itemBot == "" {
			return nil, rpcError("forbidden", "--item is for a bot's own items, from its chat")
		}
		if _, err := s.botItemRoute(ctx, itemBot, item); err != nil {
			return nil, botsRPCError(err)
		}
	}
	// From a bot's chat, the work row is written first (starting), before the dispatch exists,
	// and closed if the start fails; a crash in between is reconciled (bots_work.go).
	workStarted := false
	if workBot := s.botOfChat(callerSession); workBot != "" {
		if err := s.recordBotWorkStarting(ctx, workBot, callerSession, dispatchID); err != nil {
			return nil, botsRPCError(err)
		}
		defer func() {
			if !workStarted {
				s.closeBotWork(context.Background(), dispatchID, "start_failed")
			}
		}()
	}

	h.mu.Lock()
	runID := firstNonempty(p.Run, h.state.CurrentRunID)
	taskID := firstNonempty(p.Task, p.TaskID)
	newTaskID := ""
	if p.peer != nil {
		runID = p.peer.runID
		taskID = firstNonempty(p.AdoptTaskID, taskID)
		if t := h.taskLocked(taskID); t == nil {
			taskID, newTaskID = "", taskID
		} else if t.RunID != runID {
			h.mu.Unlock()
			return nil, rpcError("request_mismatch", "That Task id belongs to another Run on this server")
		}
	}
	if taskID == "" {
		taskID = firstNonempty(newTaskID, newOrchID("task"))
		h.state.Tasks = append(h.state.Tasks, &orchTask{
			ID: taskID, RunID: runID, Title: title, Description: spec,
			Status: "in_progress", AssigneeID: dispatchID, CreatedAt: now, UpdatedAt: now,
		})
	} else if t := h.taskLocked(taskID); t == nil {
		h.mu.Unlock()
		return nil, rpcError("not_found", "Task not found: "+taskID)
	} else {
		t.Status, t.AssigneeID, t.UpdatedAt = "in_progress", dispatchID, now
		if p.peer != nil {
			t.Result = "" // its home hears this attempt's result, not the last one's
		}
	}
	h.saveLocked()
	h.mu.Unlock()

	label := orcarpc.AgentCLIName(agent) + " · " + title
	var termHandle, tabID, workerSessionID, effectiveModel, effectiveEffort string
	if useStructuredChat {
		brief := buildChatWorkerBrief(s.cliCommandName(), taskID, dispatchID, spec, coordinator != "")
		var opts map[string]string
		workerSessionID, termHandle, opts, rpcErr = s.createStructuredWorkerSession(
			ctx, wt, agent, title, brief, runID, taskID, dispatchID, coordinator, p.Model, p.Effort, callerSession,
		)
		if rpcErr != nil {
			h.mu.Lock()
			if t := h.taskLocked(taskID); t != nil {
				t.Status, t.UpdatedAt = "failed", time.Now().UnixMilli()
			}
			h.saveLocked()
			h.mu.Unlock()
			return nil, rpcErr
		}
		effectiveModel = opts["model"]
		effectiveEffort = opts["effort"]
	} else {
		brief := buildWorkerBrief(s.cliCommandName(), taskID, dispatchID, spec, coordinator != "")
		command, shell, env, launchErr := workerLaunchCommand(agent, p.Model, map[string]string{workerPromptEnv: brief})
		if launchErr != nil {
			return nil, launchErr
		}
		falseVal := false
		params := map[string]any{
			"worktree": "id:" + wt.ID, "agent": agent, "command": command, "shell": shell, "env": env, "activate": &falseVal,
		}
		fallbackTitle := label
		if explicitTitle != "" {
			params["title"] = label
			fallbackTitle = ""
		}
		out, tabErr := s.catalog.createTerminalTabWithFallbackTitle(ctx, mustJSON(params), fallbackTitle)
		if tabErr != nil {
			h.mu.Lock()
			if t := h.taskLocked(taskID); t != nil {
				t.Status, t.UpdatedAt = "failed", time.Now().UnixMilli()
			}
			h.saveLocked()
			h.mu.Unlock()
			return nil, tabErr
		}
		tab, _ := out.(map[string]any)["tab"].(orcarpc.SessionTabItem)
		termHandle, tabID = tab.Terminal, tab.ID
		effectiveModel = strings.TrimSpace(p.Model)
	}

	h.mu.Lock()
	w := &orchWorker{
		ID: workerID, DispatchID: dispatchID, RunID: runID, Party: "default", TaskID: taskID,
		WorktreeID: wt.ID, Agent: agent, Model: effectiveModel, Effort: effectiveEffort,
		Prompt: spec, Status: "running",
		TerminalHandle: termHandle, TabID: tabID, CoordinatorTerminal: coordinator,
		KeepOpen: p.KeepOpen, CreatedWorktree: created,
		ChatLineage: chatLineage, WorkerSessionID: workerSessionID, SessionID: workerSessionID,
		CreatedAt: now, UpdatedAt: now,
	}
	h.state.Workers = append(h.state.Workers, w)
	h.saveLocked()
	mode := "terminal"
	if workerSessionID != "" {
		mode = "structured"
	}
	receipt := map[string]any{
		"dispatchId": dispatchID, "taskId": taskID, "workerId": workerID,
		"terminal": termHandle, "mode": mode,
		"worktree": map[string]any{"id": wt.ID, "path": wt.Path, "created": created},
		"agent":    agent, "status": "running", "worker": *w,
	}
	if workerSessionID != "" {
		receipt["sessionId"] = workerSessionID
	}
	h.mu.Unlock()
	h.broadcastDockUpdate(s.id)
	s.emitClientEvent(struct {
		Type string `json:"type"`
	}{Type: "agentOrchestrationChanged"})
	if coordinator == "" {
		receipt["note"] = "This shell is not a GOrca terminal, so nothing can wake you: read results with `" + s.cliCommandName() + " orchestration check`."
	}
	workStarted = true
	s.markBotWorkRunning(ctx, dispatchID, taskID)
	s.addBotWorkTip(ctx, callerSession, "codeWork", receipt)
	if itemBot != "" {
		if err := s.linkWorkerToItem(ctx, itemBot, callerSession, strings.TrimSpace(p.Item), dispatchID); err != nil {
			receipt["itemWarning"] = "The worker started, but linking it to the item failed: " + err.Error()
		} else {
			receipt["item"] = strings.TrimSpace(p.Item)
		}
	}
	return receipt, nil
}

// workerCoordinator is where a worker's reports go: the chat that starts it, the chat worker that
// does, or the terminal it is started from.
func (s *runtimeServer) workerCoordinator(callerSession, callerTerminal string) string {
	if callerSession == "" {
		return strings.TrimSpace(callerTerminal)
	}
	if term := s.workerTerminalOfSession(callerSession); term != "" {
		return term
	}
	// Started from a bot's chat: the worker's reports wake that chat.
	return sessionMailbox(callerSession)
}

func (s *runtimeServer) orchestrationSend(ctx context.Context, method string, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var p orchSendParams
	if json.Unmarshal(raw, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid message parameters")
	}
	return s.sendOrchestrationMail(ctx, method, p)
}

// sendOrchestrationMail stores mail and wakes its recipient. A worker_done settles
// its Task and closes the worker unless it is kept open.
func (s *runtimeServer) sendOrchestrationMail(ctx context.Context, method string, p orchSendParams) (any, *orcarpc.RPCError) {
	// A structured session is known by its tool token: a bot's chat sends as its session mailbox,
	// while a structured chat worker sends as its minted `term_<handle>` (with VerifiedTerminal set).
	callerMailbox := ""
	callerWorkerTerm := ""
	callerSid := s.sessionOfToolToken(p.CallerToolToken)
	if callerSid != "" {
		if wTerm := s.workerTerminalOfSession(callerSid); wTerm != "" {
			callerWorkerTerm = wTerm
			p.From = wTerm
			p.CallerTerminal = wTerm
			p.SenderVerified, p.SenderTrusted = true, true
		} else {
			callerMailbox = sessionMailbox(callerSid)
			p.From = callerMailbox
			p.SenderVerified, p.SenderTrusted = true, true
		}
	}
	if p.peer != "" {
		// The paired Orca that coordinates this Run, established by its pairing.
		p.From, p.SenderVerified, p.SenderTrusted = p.peer, true, true
	}
	if out, rpcErr, handled := s.sendToRemote(ctx, method, p, callerSid, callerMailbox); handled {
		return out, rpcErr
	}
	if files := p.attachedFiles(); len(files) > 0 {
		base := strings.TrimSpace(firstNonempty(p.Body, p.Message, p.Question))
		var fb strings.Builder
		if base != "" {
			fb.WriteString(base)
			fb.WriteByte('\n')
		}
		for _, fp := range files {
			fb.WriteString("\n[Attached file: ")
			fb.WriteString(fp)
			fb.WriteByte(']')
		}
		p.Body = strings.TrimSpace(fb.String())
	}
	if callerWorkerTerm != "" {
		p.VerifiedTerminal = callerWorkerTerm
	} else {
		p.VerifiedTerminal = s.verifiedTerminal(ctx, p.CallerTerminal, p.CallerTerminalToken)
	}
	if to := strings.TrimSpace(p.To); callerMailbox != "" && (strings.HasPrefix(to, "dispatch:") || strings.HasPrefix(to, "term_")) {
		if rpcErr := s.botMayMessageWorker(strings.TrimPrefix(callerMailbox, botMailboxPrefix), strings.TrimSpace(p.To)); rpcErr != nil {
			return nil, rpcErr
		}
	}
	if method == "orchestration.ask" {
		to := strings.TrimSpace(p.To)
		toBot := strings.HasPrefix(to, "bot:") || (strings.HasPrefix(to, botMailboxPrefix) && s.botOfChat(strings.TrimPrefix(to, botMailboxPrefix)) != "")
		if !toBot && s.orchestration != nil {
			from := firstNonempty(strings.TrimSpace(p.From), strings.TrimSpace(p.VerifiedTerminal), strings.TrimSpace(p.CallerTerminal))
			s.orchestration.mu.Lock()
			w := s.orchestration.senderWorkerLocked(p.DispatchID, from)
			s.orchestration.mu.Unlock()
			if w == nil && to == "" {
				return nil, rpcError("dispatch_inactive", "orchestration ask outside a dispatched worker requires --to bot:<name>")
			}
		}
	}
	if rpcErr := s.prepareBotMail(ctx, method, &p, callerMailbox); rpcErr != nil {
		if callerSid != "" && (method == "orchestration.send" || method == "orchestration.ask") && (rpcErr.Code == "bot_paused" || rpcErr.Code == "bots_disabled") {
			reqKind := firstNonempty(strings.TrimSpace(p.Type), "question")
			if reqKind == "question" || reqKind == "handoff" {
				want := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p.To), "bot:"))
				botID := s.botIDByName(ctx, want)
				s.agentSessions.appendBotRequestCard(callerSid, &orcarpc.ChatBotRequest{
					ToBotID:   firstNonempty(botID, want),
					ToBotName: firstNonempty(s.botNameByID(ctx, botID), want),
					Purpose:   reqKind,
					Subject:   strings.TrimSpace(p.Subject),
					Body:      strings.TrimSpace(firstNonempty(p.Body, p.Message, p.Question)),
					Refusal:   rpcErr.Code,
				})
			}
		}
		return nil, rpcErr
	}
	if p.statusReceipt != nil {
		return p.statusReceipt, nil
	}
	var live map[string]terminalView
	if method == "orchestration.reply" {
		live, _ = s.liveTerminals(ctx)
	}
	h := s.orchestration
	h.mu.Lock()
	msg, settle, rpcErr := h.recordMessageLocked(method, p, time.Now().UnixMilli(), live)
	if rpcErr == nil {
		h.saveLocked()
	}
	h.mu.Unlock()
	if rpcErr != nil {
		return nil, rpcErr
	}

	if strings.HasPrefix(msg.To, botMailboxPrefix) && msg.BotID == "" {
		// Mail into a bot's chat (a reply, a worker's report) is delivered as a turn.
		if botID := s.botOfChat(strings.TrimPrefix(msg.To, botMailboxPrefix)); botID != "" {
			h.mu.Lock()
			if cur := h.messageLocked(msg.ID); cur != nil {
				cur.BotID = botID
			}
			h.saveLocked()
			h.mu.Unlock()
			msg.BotID = botID
		}
	}
	receipt := map[string]any{"messageId": msg.ID, "message": msg, "to": msg.To}
	if callerSid != "" && (method == "orchestration.send" || method == "orchestration.ask") && msg.BotID != "" && (msg.Type == "question" || msg.Type == "handoff") {
		s.recordGroupPeerMail(ctx, callerSid, msg.BotID, msg.Type, msg.Subject)
	}
	if callerSid != "" && method == "orchestration.reply" {
		s.recordGroupPeerAnswer(ctx, callerSid, msg.Body)
	}
	delivery, hold := s.deliverMail(ctx, msg, live)
	receipt["delivery"] = delivery
	if callerSid != "" && (method == "orchestration.send" || method == "orchestration.ask") && msg.BotID != "" && (msg.Type == "question" || msg.Type == "handoff") && s.agentSessions != nil {
		refusal := ""
		if delivery == "held" && s.botPaused(ctx, msg.BotID) {
			refusal = "bot_paused"
		}
		card := &orcarpc.ChatBotRequest{
			ToBotID:   msg.BotID,
			ToBotName: s.botNameByID(ctx, msg.BotID),
			Purpose:   msg.Type,
			Subject:   strings.TrimSpace(msg.Subject),
			Body:      msg.Body,
			ChatID:    strings.TrimPrefix(msg.To, botMailboxPrefix),
			MessageID: msg.ID,
			Refusal:   refusal,
		}
		s.agentSessions.appendBotRequestCard(callerSid, card)
	}
	if hold != "" {
		receipt["warnings"] = []map[string]string{{
			"code": "recipient_delivery_held", "recipient": msg.To,
			"message": "Queued: " + hold + ". The recipient can read the message with orchestration check.",
		}}
	}
	if msg.BotID != "" && msg.Type == "handoff" {
		receipt["next"] = "The recipient takes over the job. Tell the asker who has it; delivery does not mean it has been read."
	} else if msg.BotID != "" && msg.Type == "question" {
		receipt["next"] = "The job stays with you. The answer comes by mail and wakes you to finish it; delivery does not mean it has been read."
	} else if msg.Type == "question" {
		receipt["next"] = "End your turn now; Orca will try to wake you when the answer arrives. You can also read it with orchestration check."
	}
	if settle != nil {
		h.broadcastDockUpdate(s.id)
		s.emitClientEvent(struct {
			Type string `json:"type"`
		}{Type: "agentOrchestrationChanged"})
		if settle.WorkerSessionID != "" {
			receipt["next"] = "Done. End your response now; Orca keeps this conversation saved."
		} else if settle.KeepOpen {
			receipt["next"] = "Done. Return to an idle prompt; this terminal stays open for the user."
		} else {
			s.closeWorkerLater(*settle)
			receipt["next"] = "Done. Return to an idle prompt; Orca closes this terminal."
		}
	}
	return receipt, nil
}

type orchSendParams struct {
	To             string   `json:"to"`
	From           string   `json:"from"`
	Type           string   `json:"type"`
	Subject        string   `json:"subject"`
	Body           string   `json:"body"`
	Message        string   `json:"message"`
	Question       string   `json:"question"`
	ID             string   `json:"id"`
	ReplyTo        string   `json:"replyTo"`
	TaskID         string   `json:"taskId"`
	DispatchID     string   `json:"dispatchId"`
	Outcome        string   `json:"outcome"`
	FilesModified  any      `json:"filesModified"`
	File           any      `json:"file,omitempty"`
	Files          []string `json:"files,omitempty"`
	ReportPath     string   `json:"reportPath"`
	Interrupt      bool     `json:"interrupt"`
	CallerTerminal string   `json:"callerTerminal"`
	// Bot mail: --chat new|<id>|home and --item (with Items); the caller's tool token proves which
	// chat sends it. BotID is set by the runtime once bot:<name> resolves.
	Chat            string `json:"chat"`
	Item            string `json:"item"`
	CallerToolToken string `json:"callerToolToken"`
	// CallerTerminalToken proves CallerTerminal (terminal_token.go); VerifiedTerminal is set
	// by the runtime only when it does.
	CallerTerminalToken string `json:"callerTerminalToken"`
	VerifiedTerminal    string `json:"-"`
	ItemNumber          int64  `json:"-"`
	statusReceipt       map[string]any
	BotID               string `json:"-"`
	// SenderVerified: Orca, not the caller, established who sent it (a tool token, or the
	// terminal of a worker this bot started).
	SenderVerified bool `json:"-"`
	// SenderTrusted: a sender the bot's final answer may go back to (a chat proven by its tool
	// token, or a worker this bot started, proven by its terminal token).
	SenderTrusted bool `json:"-"`
	// On names the paired server whose agent or bot takes this mail; peer is set by the runtime
	// for mail from a paired Orca (its peer: address).
	On   string `json:"on"`
	peer string
}

func (p orchSendParams) attachedFiles() []string {
	var out []string
	add := func(v string) {
		if s := strings.TrimSpace(v); s != "" {
			out = append(out, s)
		}
	}
	switch v := p.File.(type) {
	case string:
		add(v)
	case []string:
		for _, s := range v {
			add(s)
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				add(s)
			}
		}
	}
	for _, s := range p.Files {
		add(s)
	}
	return out
}

// recordMessageLocked routes and stores one message. For worker_done it also
// settles the Dispatch and its Task and returns the settled worker.
func (h *orchestrationHub) recordMessageLocked(method string, p orchSendParams, now int64, live map[string]terminalView) (orchMessage, *orchWorker, *orcarpc.RPCError) {
	from := firstNonempty(strings.TrimSpace(p.From), strings.TrimSpace(p.CallerTerminal), coordinatorMailbox)
	body := strings.TrimSpace(firstNonempty(p.Body, p.Message, p.Question))
	typ := strings.TrimSpace(p.Type)
	switch method {
	case "orchestration.ask":
		typ = "question"
	case "orchestration.reply":
		typ = "answer"
	}
	if typ == "" {
		typ = "status"
	}
	if body == "" && typ != "worker_done" {
		return orchMessage{}, nil, rpcError("invalid_argument", "A message body is required")
	}

	var to, replyTo string
	switch {
	case method == "orchestration.reply":
		orig := h.messageLocked(firstNonempty(p.ID, p.ReplyTo))
		if orig == nil {
			return orchMessage{}, nil, rpcError("not_found", "Message not found: "+firstNonempty(p.ID, p.ReplyTo))
		}
		if orig.Type == "status" {
			return orchMessage{}, nil, rpcError("invalid_argument", "Status messages take no reply; send a new message instead")
		}
		if (orig.BotID != "" || isPeerAddress(orig.From)) && strings.HasPrefix(from, botMailboxPrefix) && orig.To != from {
			return orchMessage{}, nil, rpcError("forbidden", "That message was sent to another chat. Nothing was sent.")
		}
		to, replyTo = orig.From, orig.ID
		if w := h.workerLocked(orig.DispatchID); w != nil &&
			(to == w.TerminalHandle || to == "dispatch:"+w.DispatchID) {
			if w.WorkerSessionID != "" {
				if w.Status == "stopped" || w.Status == "abandoned" {
					return orchMessage{}, nil, rpcError("dispatch_inactive", "Dispatch "+w.DispatchID+" is "+w.Status+"; start new work with worker-start")
				}
			} else {
				_, reachable := live[w.TerminalHandle]
				if w.Status != "running" && !reachable && (live != nil || w.Status == "closed") {
					return orchMessage{}, nil, rpcError("dispatch_inactive", "Dispatch "+w.DispatchID+" is "+w.Status+"; start new work with worker-start")
				}
			}
			to = firstNonempty(w.TerminalHandle, to)
		}
	case strings.HasPrefix(p.To, "dispatch:"):
		w := h.workerLocked(p.To)
		if w == nil {
			return orchMessage{}, nil, rpcError("not_found", "Dispatch not found: "+p.To)
		}
		if w.WorkerSessionID != "" {
			if w.Status == "stopped" || w.Status == "abandoned" {
				return orchMessage{}, nil, rpcError("dispatch_inactive", "Dispatch "+w.DispatchID+" is "+w.Status+"; start new work with worker-start")
			}
		} else if w.Status != "running" && w.Status != "done" {
			return orchMessage{}, nil, rpcError("dispatch_inactive", "Dispatch "+w.DispatchID+" is "+w.Status+"; start new work with worker-start")
		}
		to = firstNonempty(w.TerminalHandle, p.To)
	case strings.TrimSpace(p.To) != "":
		to = strings.TrimSpace(p.To)
		if isPeerAddress(to) && !h.mayMailPeerLocked(to, from, p.DispatchID) {
			return orchMessage{}, nil, rpcError("forbidden", "That address belongs to another agent's conversation. Nothing was sent.")
		}
	default:
		w := h.senderWorkerLocked(p.DispatchID, from)
		if w == nil {
			return orchMessage{}, nil, rpcError("invalid_argument", "--to is required outside a dispatched worker")
		}
		to = firstNonempty(w.CoordinatorTerminal, coordinatorMailbox)
	}

	var settled *orchWorker
	if typ == "worker_done" {
		w := h.senderWorkerLocked(p.DispatchID, from)
		switch {
		case w == nil:
			return orchMessage{}, nil, rpcError("invalid_argument", "worker_done needs --dispatch-id from your preamble")
		case p.DispatchID != "" && w.DispatchID != p.DispatchID:
			return orchMessage{}, nil, rpcError("dispatch_mismatch", "This terminal's Dispatch is "+w.DispatchID+", not "+p.DispatchID)
		case w.Status != "running" && w.Status != "exited": // A late report still settles its Task.
			return orchMessage{}, nil, rpcError("already_reported", "Dispatch "+w.DispatchID+" already finished ("+w.Status+")")
		}
		if strings.HasPrefix(to, botMailboxPrefix) || isPeerAddress(to) {
			// A report into a bot's chat, or to a coordinator on another computer, must come from that worker's own terminal, proven by its
			// terminal token; a handle or --from naming it proves nothing. Checked before anything changes.
			if p.VerifiedTerminal == "" || p.VerifiedTerminal != w.TerminalHandle {
				return orchMessage{}, nil, rpcError("forbidden", "worker_done to a bot must come from the worker's own terminal")
			}
			from, p.SenderVerified, p.SenderTrusted = p.VerifiedTerminal, true, true
		}
		outcome := firstNonempty(strings.TrimSpace(p.Outcome), "succeeded")
		if outcome != "succeeded" && outcome != "failed" {
			return orchMessage{}, nil, rpcError("invalid_argument", "--outcome must be succeeded or failed")
		}
		w.Status, w.Outcome, w.UpdatedAt = "done", outcome, now
		if t := h.taskLocked(w.TaskID); t != nil {
			t.Status, t.Result, t.UpdatedAt = map[string]string{"succeeded": "completed", "failed": "failed"}[outcome], body, now
		}
		cp := w.clone()
		settled = &cp
		p.TaskID, p.DispatchID, p.Outcome = w.TaskID, w.DispatchID, outcome
	}

	if p.DispatchID == "" {
		if w := h.senderWorkerLocked("", from); w != nil {
			p.DispatchID = w.DispatchID
		}
	}

	msg := &orchMessage{
		ID: newOrchID("msg"), RunID: h.state.CurrentRunID, From: from, To: to, Type: typ,
		Subject: p.Subject, Body: body, ReplyTo: replyTo, TaskID: p.TaskID, DispatchID: p.DispatchID,
		Outcome: p.Outcome, ReportPath: p.ReportPath, FilesModified: p.FilesModified, Interrupt: p.Interrupt, CreatedAt: now,
		BotID: p.BotID, SenderVerified: p.SenderVerified, SenderTrusted: p.SenderTrusted, ItemNumber: p.ItemNumber,
	}
	if msg.BotID == "" && strings.HasPrefix(to, botMailboxPrefix) {
		msg.BotID = h.botOfMailboxLocked(to)
	}
	if replyTo != "" {
		if orig := h.messageLocked(replyTo); orig != nil && orig.BotID != "" && orig.BotOutcome == "" {
			orig.BotOutcome = "answered"
			h.forgetWorkerRequestLocked(orig.ID)
		}
	}
	h.state.Messages = append(h.state.Messages, msg)
	return *msg, settled, nil
}

// closeWorkerLater retires a finished worker's tab after its last output lands.
func (s *runtimeServer) closeWorkerLater(w orchWorker) {
	if w.TabID == "" || w.WorktreeID == "" {
		return
	}
	go func() {
		time.Sleep(workerCloseDelay)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		h := s.orchestration
		h.mu.Lock()
		cur := h.workerLocked(w.DispatchID)
		keep := cur == nil || cur.KeepOpen || cur.Status != "done"
		h.mu.Unlock()
		if keep {
			return
		}
		if _, rpcErr := s.catalog.mutateCloseTab(ctx, mustJSON(map[string]any{
			"worktree": "id:" + w.WorktreeID, "tabId": w.TabID, "terminal": w.TerminalHandle,
		})); rpcErr != nil {
			s.logDiag("orchestration_worker_close_failed", map[string]any{"dispatchId": w.DispatchID, "error": rpcErr.Message})
			return
		}
		h.mu.Lock()
		if cur := h.workerLocked(w.DispatchID); cur != nil {
			cur.Status, cur.UpdatedAt = "closed", time.Now().UnixMilli()
			h.saveLocked()
		}
		h.mu.Unlock()
		h.broadcastDockUpdate(s.id)
	}()
}

// orchestrationCheck returns mail for the caller's terminal, or the shared
// coordinator mailbox outside a GOrca terminal.
func (s *runtimeServer) orchestrationCheck(method string, raw json.RawMessage) (any, *orcarpc.RPCError) {
	h := s.orchestration
	var p struct {
		Terminal        string `json:"terminal"`
		For             string `json:"for"`
		To              string `json:"to"`
		Run             string `json:"run"`
		Peek            bool   `json:"peek"`
		All             bool   `json:"all"`
		Limit           int    `json:"limit"`
		CallerTerminal  string `json:"callerTerminal"`
		CallerToolToken string `json:"callerToolToken"`
	}
	_ = json.Unmarshal(raw, &p)
	var botInspectRunID string
	var botOwnMailbox string
	if sid := s.sessionOfToolToken(p.CallerToolToken); sid != "" {
		if wTerm := s.workerTerminalOfSession(sid); wTerm != "" {
			p.Terminal, p.For, p.To, p.CallerTerminal = "", "", "", wTerm
		} else {
			own := sessionMailbox(sid)
			botOwnMailbox = own
			// A bot chat consumes only its own mail, but `orchestration.inbox` (read-only) may inspect
			// a worker terminal or Run that this bot chat started/participates in (matching Orca).
			allowedTarget := ""
			for _, asked := range []string{p.Terminal, p.For, p.To} {
				a := strings.TrimSpace(asked)
				if a == "" || a == own {
					continue
				}
				if method == "orchestration.inbox" {
					if strings.HasPrefix(a, "run:") {
						rid := strings.TrimSpace(strings.TrimPrefix(a, "run:"))
						if rid != "" && s.botParticipatesInRun(own, rid) {
							botInspectRunID = rid
							allowedTarget = a
							continue
						}
					} else if strings.HasPrefix(a, "term_") && s.isWorkerStartedByMailbox(a, own) {
						allowedTarget = a
						continue
					}
				}
				return nil, rpcError("forbidden", "A bot chat reads only its own mail")
			}
			if allowedTarget != "" {
				p.Terminal, p.For, p.To, p.CallerTerminal = allowedTarget, "", "", own
			} else {
				p.Terminal, p.For, p.To, p.CallerTerminal = "", "", "", own
			}
			if r := strings.TrimSpace(p.Run); r != "" && method == "orchestration.inbox" {
				if strings.HasPrefix(r, "run:") {
					r = strings.TrimPrefix(r, "run:")
				}
				if !s.botParticipatesInRun(own, r) {
					return nil, rpcError("forbidden", "A bot chat reads only its own mail")
				}
				botInspectRunID = r
			}
		}
	}
	mailbox := firstNonempty(strings.TrimSpace(p.Terminal), strings.TrimSpace(p.For), strings.TrimSpace(p.To), strings.TrimSpace(p.CallerTerminal), coordinatorMailbox)
	runFilter := firstNonempty(botInspectRunID, strings.TrimPrefix(strings.TrimSpace(p.Run), "run:"))
	h.mu.Lock()
	defer h.mu.Unlock()
	// A coordinator in a terminal also owns mail sent before it had one.
	owns := func(m *orchMessage) bool {
		if runFilter != "" && m.RunID != runFilter {
			return false
		}
		if botInspectRunID != "" && strings.HasPrefix(mailbox, "run:") {
			if m.To == mailbox || m.From == botOwnMailbox || m.To == botOwnMailbox {
				return true
			}
			for _, w := range h.state.Workers {
				if w != nil && w.CoordinatorTerminal == botOwnMailbox && (m.From == w.TerminalHandle || m.To == w.TerminalHandle) {
					return true
				}
			}
			return false
		}
		if m.To == mailbox {
			return true
		}
		return m.To == coordinatorMailbox && h.workerLocked(mailbox) == nil
	}
	msgs := []orchMessage{}
	for _, m := range h.state.Messages {
		if !owns(m) || (method == "orchestration.check" && m.Read && !p.All) {
			continue
		}
		msgs = append(msgs, *m)
		if method == "orchestration.check" && !p.Peek {
			m.Read = true
		}
	}
	if p.Limit > 0 && len(msgs) > p.Limit {
		msgs = msgs[len(msgs)-p.Limit:]
	}
	h.saveLocked()
	return map[string]any{"mailbox": mailbox, "messages": msgs, "count": len(msgs)}, nil
}

func (s *runtimeServer) isWorkerStartedByMailbox(terminalHandle, coordinatorMailbox string) bool {
	if s.orchestration == nil || terminalHandle == "" || coordinatorMailbox == "" {
		return false
	}
	s.orchestration.mu.Lock()
	defer s.orchestration.mu.Unlock()
	for _, w := range s.orchestration.state.Workers {
		if w != nil && w.TerminalHandle == terminalHandle && w.CoordinatorTerminal == coordinatorMailbox {
			return true
		}
	}
	return false
}

func (s *runtimeServer) botParticipatesInRun(botMailbox, runID string) bool {
	if s.orchestration == nil || botMailbox == "" || runID == "" {
		return false
	}
	s.orchestration.mu.Lock()
	defer s.orchestration.mu.Unlock()
	if s.orchestration.state.CurrentRunID == runID {
		return true
	}
	for _, w := range s.orchestration.state.Workers {
		if w != nil && w.RunID == runID && w.CoordinatorTerminal == botMailbox {
			return true
		}
	}
	for _, m := range s.orchestration.state.Messages {
		if m != nil && m.RunID == runID && (m.From == botMailbox || m.To == botMailbox) {
			return true
		}
	}
	return false
}

func (h *orchestrationHub) hasRunningWorkerTerminal(handle string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, worker := range h.state.Workers {
		if worker.TerminalHandle == handle && worker.Status == "running" {
			return true
		}
	}
	return false
}

func (h *orchestrationHub) workerLocked(idOrHandle string) *orchWorker {
	if idOrHandle == "" {
		return nil
	}
	idOrHandle = strings.TrimPrefix(idOrHandle, "dispatch:")
	// Newest first: a terminal can host several Dispatches over time.
	for i := len(h.state.Workers) - 1; i >= 0; i-- {
		w := h.state.Workers[i]
		if w.ID == idOrHandle || w.DispatchID == idOrHandle || (w.TerminalHandle != "" && w.TerminalHandle == idOrHandle) {
			return w
		}
	}
	// A server's own id for a worker, after everything named here: it cannot stand in for one.
	for i := len(h.state.Workers) - 1; i >= 0; i-- {
		if w := h.state.Workers[i]; w.Remote != nil && w.Remote.DispatchID == idOrHandle {
			return w
		}
	}
	return nil
}

// senderWorkerLocked finds the Dispatch a worker speaks for: the one it names,
// else the newest one running in its terminal.
func (h *orchestrationHub) senderWorkerLocked(dispatchID, from string) *orchWorker {
	if w := h.workerLocked(dispatchID); w != nil {
		return w
	}
	if strings.HasPrefix(from, "term_") {
		return h.workerLocked(from)
	}
	return nil
}

// newOrchID returns a short id without separators, so agents can copy it whole.
func newOrchID(prefix string) string {
	u, _ := orcad.NewUUIDv4()
	return prefix + "_" + strings.ReplaceAll(u, "-", "")[:16]
}

func (h *orchestrationHub) taskLocked(id string) *orchTask {
	for _, t := range h.state.Tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (h *orchestrationHub) messageLocked(id string) *orchMessage {
	for _, m := range h.state.Messages {
		if m.ID == id {
			return m
		}
	}
	return nil
}

// launchCreatedWorktreeAgent opens `worktree create --agent` in the new
// worktree, handing it --prompt when given: Orca's hand-off with nothing back.
func (s *runtimeServer) launchCreatedWorktreeAgent(ctx context.Context, raw json.RawMessage, wt orcarpc.WorktreeInfo) (map[string]any, *orcarpc.RPCError) {
	var p struct {
		Agent  string `json:"agent"`
		Prompt string `json:"prompt"`
		Model  string `json:"model"`
	}
	if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.Agent) == "" {
		return nil, nil
	}
	agent := normalizeAgentSlug(p.Agent)
	tab := map[string]any{"worktree": "id:" + wt.ID, "agent": agent}
	if prompt := strings.TrimSpace(p.Prompt); prompt != "" {
		command, shell, env, rpcErr := workerLaunchCommand(agent, p.Model, map[string]string{workerPromptEnv: prompt})
		if rpcErr != nil {
			return nil, rpcErr
		}
		tab["command"], tab["shell"], tab["env"] = command, shell, env
	}
	out, rpcErr := s.catalog.mutateCreateTerminalTab(ctx, mustJSON(tab))
	if rpcErr != nil {
		return nil, rpcErr
	}
	item, _ := out.(map[string]any)["tab"].(orcarpc.SessionTabItem)
	return map[string]any{"agent": agent, "terminal": item.Terminal, "tabId": item.ID}, nil
}

// botMayMessageWorker: a bot's chat messages a worker, by dispatch or by its terminal, only if one
// of that bot's chats started it (the worker reports to it), so one bot can't steer another's
// workers, or a worker the owner started. A terminal that is no worker's is refused too.
func (s *runtimeServer) botMayMessageWorker(callerSession, to string) *orcarpc.RPCError {
	callerBot := s.botOfChat(callerSession)
	if callerBot == "" {
		return nil // not a bot's chat
	}
	h := s.orchestration
	h.mu.Lock()
	w := h.workerLocked(to)
	coordinator := ""
	if w != nil {
		coordinator = w.CoordinatorTerminal
	}
	h.mu.Unlock()
	if w == nil {
		if strings.HasPrefix(to, "dispatch:") {
			return nil // no such dispatch: the send reports it
		}
		return rpcError("forbidden", "A bot messages workers, not other terminals")
	}
	owner := ""
	if sid, ok := strings.CutPrefix(coordinator, botMailboxPrefix); ok {
		owner = s.botOfChat(sid)
	}
	if owner != callerBot {
		return rpcError("forbidden", "A bot messages only workers its own chats started")
	}
	return nil
}
