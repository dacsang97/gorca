package orcadserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type detectedTerminalAgent struct {
	AgentType string
	// "working" | "blocked" | "waiting" | "done", or "idle" for a hookless agent at rest
	// that has not been seen finishing a turn.
	State            string
	Prompt           string
	Model            string
	ToolName         string
	StateStartedAtMS int64
	// TurnEndedAtMS is when hooks last reported a finished turn; 0 when none was reported.
	TurnEndedAtMS   int64
	TurnInterrupted bool
	// WorkingMode is "monitoring" when a working agent only waits on background tasks.
	WorkingMode string
	// LastAssistantMessage is the reply that ended the agent's last turn, when hooks reported it.
	LastAssistantMessage string
	Children             []paneHookChild
}

type procSnapshotEntry struct {
	pid  uint32
	ppid uint32
	comm string
	args string
}

// procSnapshot is one capture of the process table.
type procSnapshot struct {
	// byPP lists processes under their live parent.
	byPP map[uint32][]procSnapshotEntry
	// consoleOrphans lists, by console host PID and oldest first, Windows processes whose
	// parent exited while they stay attached to that console. A Git Bash (MSYS) shell runs
	// a script command such as npm's `codex` shim in a fresh process and lets the forked
	// one exit, so the agent it starts is reachable from the shell only through its console.
	consoleOrphans map[uint32][]procSnapshotEntry
}

var (
	procCacheMu   sync.Mutex
	procCacheAt   time.Time
	procCacheSnap procSnapshot
)

func readCachedProcessSnapshot() procSnapshot {
	procCacheMu.Lock()
	defer procCacheMu.Unlock()
	if time.Since(procCacheAt) < procCacheTTL && procCacheSnap.byPP != nil {
		return procCacheSnap
	}
	snap, err := readProcessSnapshot()
	if err != nil {
		return procCacheSnap
	}
	procCacheSnap = snap
	procCacheAt = time.Now()
	return snap
}

// readFreshProcessSnapshot captures the process table now, for a caller
// looking for a process the cached capture may predate.
func readFreshProcessSnapshot() procSnapshot {
	procCacheMu.Lock()
	defer procCacheMu.Unlock()
	if snap, err := readProcessSnapshot(); err == nil {
		procCacheSnap = snap
		procCacheAt = time.Now()
	}
	return procCacheSnap
}

// processesByPID indexes a capture by process, each entry naming its parent.
func processesByPID(snap procSnapshot) map[uint32]procSnapshotEntry {
	out := make(map[uint32]procSnapshotEntry, len(snap.byPP)*2)
	for parent, children := range snap.byPP {
		for _, child := range children {
			child.ppid = parent
			out[child.pid] = child
		}
	}
	return out
}

func classifyProcessEntry(entry procSnapshotEntry) string {
	if ag := classifyAgentBinaryToken(entry.comm); ag != "" {
		return ag
	}
	args := entry.args
	if args == "" {
		args = readProcessArgs(int(entry.pid))
	}
	return classifyAgentFromArgs(entry.comm, args)
}

// processAgent names the agent the process pid is, or "".
func processAgent(pid int) string {
	if pid <= 1 {
		return ""
	}
	entry, ok := processesByPID(readCachedProcessSnapshot())[uint32(pid)]
	if !ok {
		return ""
	}
	return classifyProcessEntry(entry)
}

// paneAgentsAbove lists the known agents that reportedPID runs below inside
// a pane, nearest first: its ancestors up to and including the pane's root
// process. A pane may root at a launcher shell or at the agent itself, so
// the whole chain is read. It returns nil when reportedPID is not below
// that root.
func paneAgentsAbove(paneRootPID uint32, reportedPID int) []string {
	if paneRootPID == 0 || reportedPID <= 1 || uint32(reportedPID) == paneRootPID {
		return nil
	}
	processes := processesByPID(readCachedProcessSnapshot())
	if _, known := processes[uint32(reportedPID)]; !known {
		// The reporter may have started after the cached capture.
		processes = processesByPID(readFreshProcessSnapshot())
	}
	reporter, ok := processes[uint32(reportedPID)]
	if !ok {
		return nil
	}
	var agents []string
	cur := reporter.ppid
	for range 16 {
		entry, known := processes[cur]
		if known {
			if ag := classifyProcessEntry(entry); ag != "" {
				agents = append(agents, ag)
			}
		}
		if cur == paneRootPID {
			return agents
		}
		if !known {
			return nil
		}
		cur = entry.ppid
	}
	return nil
}

func classifyAgentBinaryToken(tok string) string {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(tok)))
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, ".js")
	base = strings.TrimSuffix(base, ".mjs")
	base = strings.TrimSuffix(base, ".cjs")
	switch base {
	case "claude", "claude-code":
		return "claude"
	case "openclaude":
		return "openclaude"
	case "codex", "codex-cli":
		return "codex"
	case "omp", "oh-my-pi":
		return "omp"
	case "pi":
		return "pi"
	case "opencode":
		return "opencode"
	case "opencode2":
		return "opencode2"
	case "agy", "antigravity", "antigravity-cli":
		return "antigravity"
	case "aider":
		return "aider"
	case "amp":
		return "amp"
	case "cursor-agent":
		return "cursor"
	case "droid":
		return "droid"
	case "hermes":
		return "hermes"
	case "copilot", "github-copilot-cli":
		return "copilot"
	case "qoder":
		return "qoder"
	case "grok":
		return "grok"
	case "devin":
		return "devin"
	case "jcode":
		return "jcode"
	case "dsh":
		return "dsh"
	case "kimi":
		return "kimi"
	case "qwen", "qwen-code":
		return "qwen-code"
	case "goose":
		return "goose"
	case "kiro", "kiro-cli":
		return "kiro"
	case "crush":
		return "crush"
	case "cline":
		return "cline"
	case "zcode":
		return "zcode"
	case "autohand":
		return "autohand"
	case "codebuff":
		return "codebuff"
	case "continue", "cn":
		return "continue"
	}
	return ""
}

func classifyAgentFromArgs(comm, args string) string {
	if ag := classifyAgentBinaryToken(comm); ag != "" {
		return ag
	}
	for _, f := range strings.Fields(args) {
		if strings.HasPrefix(f, "-") {
			continue
		}
		if ag := classifyAgentBinaryToken(f); ag != "" {
			return ag
		}
		low := strings.ToLower(f)
		switch {
		case strings.Contains(low, "@anthropic-ai/claude-code") || strings.HasSuffix(low, "/claude"):
			return "claude"
		case strings.Contains(low, "@openai/codex") || strings.HasSuffix(low, "/codex"):
			return "codex"
		case strings.Contains(low, "oh-my-pi") || strings.HasSuffix(low, "/omp"):
			return "omp"
		case strings.Contains(low, "@mariozechner/pi") || strings.HasSuffix(low, "/pi"):
			return "pi"
		case strings.Contains(low, "opencode-ai") || strings.HasSuffix(low, "/opencode"):
			return "opencode"
		case strings.Contains(low, "antigravity-cli") || strings.Contains(low, "/antigravity"):
			return "antigravity"
		case strings.Contains(low, "aider-chat"):
			return "aider"
		case strings.Contains(low, "@sourcegraph/amp"):
			return "amp"
		case strings.Contains(low, "cursor-agent"):
			return "cursor"
		}
	}
	return ""
}

func detectChildProcessAgent(shellPID uint32) string {
	if shellPID == 0 {
		return ""
	}
	snap := readCachedProcessSnapshot()
	if len(snap.byPP) == 0 {
		return ""
	}
	queue := []uint32{shellPID}
	visited := map[uint32]bool{shellPID: true}
	var found string
	// Prefer outer wrapper identity (e.g. `omp` wrapping `pi`) by breadth-first order.
	for len(queue) > 0 && len(visited) < 64 {
		cur := queue[0]
		queue = queue[1:]
		children := snap.byPP[cur]
		if cur == shellPID && len(snap.consoleOrphans) > 0 {
			// Orphans in the shell's console rank after its live children.
			if orphans := snap.consoleOrphans[processConsoleHost(shellPID)]; len(orphans) > 0 {
				children = append(children[:len(children):len(children)], orphans...)
			}
		}
		for _, child := range children {
			if visited[child.pid] {
				continue
			}
			visited[child.pid] = true
			ag := classifyAgentBinaryToken(child.comm)
			if ag == "" {
				args := child.args
				if args == "" {
					args = readProcessArgs(int(child.pid))
				}
				ag = classifyAgentFromArgs(child.comm, args)
			}
			if ag != "" {
				if found == "" {
					found = ag
				} else if found == "pi" && ag == "omp" {
					found = "omp"
				}
			}
			queue = append(queue, child.pid)
		}
	}
	return found
}

// A job-control shell hands the terminal to the foreground job's process group.
// Unlike the descendant fallback, this doesn't mistake a background agent for that job.
func detectForegroundProcessAgent(shellPID uint32, fgPgid int32) string {
	if fgPgid <= 0 || uint32(fgPgid) == shellPID {
		return ""
	}
	if fg, ok := readSingleProcess(int(fgPgid)); ok {
		return classifyAgentFromArgs(fg.comm, fg.args)
	}
	// Platforms without a single-process probe can still identify a foreground
	// group leader that is a direct child of the shell.
	for _, child := range readCachedProcessSnapshot().byPP[shellPID] {
		if child.pid == uint32(fgPgid) {
			return classifyAgentFromArgs(child.comm, child.args)
		}
	}
	return ""
}

func agentMatchesProcess(agent, process string) bool {
	return agent == process || (agent == "omp" && process == "pi")
}

func terminalAtShellPrompt(sess ptyhost.Session, rec orcarpc.TerminalInfo) bool {
	return sess.FgPgid > 0 && uint32(sess.FgPgid) == derefUint32(sess.PID) && rec.Command == ""
}

// Busy-spinner frames in a terminal title: braille (most agents) or the quarter
// circles ◐◓◑◒ that Claude Code 2.1.228+ cycles while a turn runs. Missing the
// quarter circles reads every running Claude turn as at rest whenever hooks are not
// reporting for the pane.
func detectSessionProcessAgent(shellPID uint32, fgPgid int32) string {
	if ag := detectForegroundProcessAgent(shellPID, fgPgid); ag != "" {
		return ag
	}
	if childAg := detectChildProcessAgent(shellPID); childAg != "" {
		return childAg
	}
	// Direct-command PTYs (e.g. `session.tabs.createTerminal` launching `omp` as the PTY root
	// process rather than inside an interactive parent shell) run the agent at `shellPID` itself.
	if shellPID > 0 {
		if self, ok := readSingleProcess(int(shellPID)); ok {
			if ag := classifyAgentFromArgs(self.comm, self.args); ag != "" {
				return ag
			}
		}
	}
	return ""
}

func isBrailleSpinnerRune(r rune) bool { return r >= 0x2800 && r <= 0x28ff }

func isQuarterCircleSpinnerRune(r rune) bool { return r >= 0x25d0 && r <= 0x25d3 }

func detectAgentFromTitle(title string) (agentType string, working bool) {
	agentType, status := detectAgentTitle(title)
	return agentType, status == titleStatusWorking
}

// detectAgentTitle classifies a terminal title into the agent it names and its
// activity (titleStatus* or ""), following Orca's title rules.
func detectAgentTitle(title string) (agentType, status string) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return "", ""
	}
	status = titleAgentStatus(trimmed)
	// Quarter circles prove activity, not ownership: the agent is whoever the
	// rest of the title names, or unknown (Orca #13925).
	if strings.IndexFunc(trimmed, isQuarterCircleSpinnerRune) >= 0 {
		rest := strings.TrimSpace(strings.Map(func(r rune) rune {
			if isQuarterCircleSpinnerRune(r) {
				return -1
			}
			return r
		}, trimmed))
		return titleAgentIdentity(rest), status
	}
	return titleAgentIdentity(trimmed), status
}

func isValidAgentStatusState(s string) bool {
	switch s {
	case "working", "blocked", "waiting", "done":
		return true
	}
	return false
}

func resolveLiveTerminalAgentForServer(s *runtimeServer, sess ptyhost.Session, rec orcarpc.TerminalInfo) *detectedTerminalAgent {
	return resolveLiveTerminalAgent(s, sess, rec, true)
}

func resolveLiveTerminalAgent(s *runtimeServer, sess ptyhost.Session, rec orcarpc.TerminalInfo, probeScreen bool) *detectedTerminalAgent {
	// An interactive shell that regained the foreground overrides retained agent
	// output, including hooks that did not report a PID or a session end.
	if terminalAtShellPrompt(sess, rec) {
		return nil
	}

	// 1. Authenticated managed hook binding for this exact live PTY incarnation (highest authority).
	// Shared projections carry normalized status only (never managed prompt or derived title).
	if s != nil && s.agentHooks != nil {
		if hooked := s.agentHooks.LookupStatus(sess); hooked != nil {
			return hooked
		}
	}

	// Only the PTY title can identify an agent after a user rename.
	title := sess.LastTitle
	if title == "" && rec.CustomTitle == "" {
		title = rec.Title
	}
	// Both OpenCode generations use the same native title envelope.
	openCode2Title := normalizeAgentSlug(rec.LaunchAgent) == "opencode2" && isOpenCodeNativeTitle(title)

	// 2. Best-effort OSC status (7501 or 9999). Untrusted terminal output can supply display
	// state, but never hook identity, lifecycle events, or prompt-derived titles.
	if strings.TrimSpace(sess.AgentStatus) != "" {
		var osc struct {
			State     string `json:"state"`
			AgentType string `json:"agentType"`
			Model     string `json:"model"`
			ToolName  string `json:"toolName"`
		}
		if json.Unmarshal([]byte(sess.AgentStatus), &osc) == nil && (osc.State == "idle" || isValidAgentStatusState(osc.State)) {
			ag := strings.TrimSpace(osc.AgentType)
			if ag == "" || ag == "unknown" {
				if procAg := detectSessionProcessAgent(derefUint32(sess.PID), sess.FgPgid); procAg != "" {
					ag = procAg
				} else if titleAg, _ := detectAgentFromTitle(title); titleAg != "" {
					launchAg := normalizeAgentSlug(firstNonempty(rec.LaunchAgent, rec.AgentIdentity))
					if openCode2Title {
						ag = "opencode2"
					} else if titleAg == "pi" && launchAg == "omp" {
						ag = "omp"
					} else {
						ag = titleAg
					}
				} else {
					ag = normalizeAgentSlug(firstNonempty(rec.LaunchAgent, rec.AgentIdentity))
				}
			} else if fg := detectForegroundProcessAgent(derefUint32(sess.PID), sess.FgPgid); fg != "" && !agentMatchesProcess(ag, fg) {
				ag = "" // An explicit OSC status from the previous job does not own this one.
			}
			if ag != "" {
				return &detectedTerminalAgent{
					AgentType: ag,
					State:     osc.State,
					Prompt:    "",
					Model:     osc.Model,
					ToolName:  osc.ToolName,
				}
			}
		}
	}

	// 3. Live OS child process running inside the PTY shell.
	procAg := detectSessionProcessAgent(derefUint32(sess.PID), sess.FgPgid)
	foregroundAntigravity := procAg == "antigravity"
	titleAg, titleStatus := detectAgentTitle(title)
	// Hookless agents at rest are idle unless their title was seen finishing a turn.
	rowState := func() string {
		if st := titleStatusRowState(titleStatus); st != "idle" {
			s.titleTurnTracker().observe(sess.SessionID, title)
			return st
		}
		return s.titleTurnTracker().restState(sess.SessionID, title)
	}

	if procAg != "" {
		state := rowState()
		// A retained PTY worker can predate OSC 7501, and a shell opened before hooks
		// were enabled cannot send them. In that case agy's visible composer is the
		// only activity signal. Don't read it for a background process or over OSC/hooks.
		if probeScreen && state == "idle" && foregroundAntigravity && sess.IsAlive &&
			s != nil && s.terminal != nil && s.terminal.host != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
			screen, err := s.terminal.visibleSnapshot(ctx, sess.SessionID)
			cancel()
			if err == nil && antigravityComposerBusy(screen.VisibleProjection.Lines) {
				state = "working"
			}
		}
		return &detectedTerminalAgent{
			AgentType: procAg,
			State:     state,
		}
	}

	// 4. Explicit terminal window title (e.g. remote/detached PTY or hookless TUI title).
	if openCode2Title {
		titleAg = "opencode2"
	}
	if titleAg != "" && titleStatus != "" {
		return &detectedTerminalAgent{
			AgentType: titleAg,
			State:     rowState(),
		}
	}

	// 5. Launch intent (`launchAgent` / `command`): a title showing agent activity
	// belongs to the launched agent, and a shell that just started (< 5s old) is
	// still forking it.
	launchAg := normalizeAgentSlug(firstNonempty(rec.LaunchAgent, classifyAgentFromArgs(rec.Command, rec.Command)))
	if launchAg != "" && titleStatus != "" {
		return &detectedTerminalAgent{
			AgentType: launchAg,
			State:     rowState(),
		}
	}
	if launchAg != "" && rec.StartedAtMS > 0 && time.Now().UnixMilli()-rec.StartedAtMS < 5000 {
		return &detectedTerminalAgent{
			AgentType: launchAg,
			State:     "working",
		}
	}

	return nil
}

// Check only the live composer footer. agy's dialog hints and tool output can
// also contain "esc to cancel", without the prompt between horizontal rules.
func antigravityComposerBusy(lines []string) bool {
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if end < 4 {
		return false
	}
	footer := strings.TrimRight(lines[end-1], " ")
	const cancelHint = "esc to cancel"
	if footer != cancelHint && !strings.HasPrefix(footer, cancelHint+" ") {
		return false
	}

	isRule := func(line string) bool {
		line = strings.TrimRight(line, " ")
		return strings.HasPrefix(line, "────────") && strings.Trim(line, "─") == ""
	}
	bottom := end - 2
	if !isRule(lines[bottom]) {
		return false
	}
	// agy can render a multiline draft; only the first row has the caret.
	for top := bottom - 2; top >= max(0, bottom-13); top-- {
		if isRule(lines[top]) {
			prompt := strings.TrimRight(lines[top+1], " ")
			return prompt == ">" || strings.HasPrefix(prompt, "> ")
		}
	}
	return false
}

func normalizeAgentSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if ag := classifyAgentBinaryToken(s); ag != "" {
		return ag
	}
	return s
}

func derefUint32(p *uint32) uint32 {
	if p == nil {
		return 0
	}
	return *p
}

func buildTabAgentStatusEntry(det *detectedTerminalAgent, tabID, leafID, handle, worktreeID string, startedAtMS int64) *orcarpc.SessionTabAgentStatus {
	if det == nil || det.AgentType == "" {
		return nil
	}
	nowMS := time.Now().UnixMilli()
	if det.StateStartedAtMS > 0 {
		startedAtMS = det.StateStartedAtMS
	}
	if startedAtMS <= 0 {
		startedAtMS = nowMS
	}
	paneKey := handle
	if tabID != "" {
		if leafID == "" {
			leafID = tabID
		}
		paneKey = tabID + ":" + leafID
	}
	state := det.State
	if state == "idle" {
		// The tab status wire has no idle state; like Orca, an agent known only by identity
		// is published as a settled "done".
		state = "done"
	}
	entry := &orcarpc.SessionTabAgentStatus{
		State:          state,
		Prompt:         det.Prompt,
		UpdatedAt:      nowMS,
		StateStartedAt: startedAtMS,
		PaneKey:        paneKey,
		TerminalHandle: handle,
		WorktreeID:     worktreeID,
		AgentType:      det.AgentType,
		Model:          det.Model,
		ToolName:       det.ToolName,
		WorkingMode:    det.WorkingMode,
	}
	if state == "done" {
		// Like Orca, only a completed turn's reply is final; mid-turn rows carry none.
		entry.LastAssistantMessage = det.LastAssistantMessage
	}
	return entry
}

func (s *runtimeServer) startAgentPresenceWatcher(ctx context.Context) {
	if s == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		lastSigByWT := make(map[string]string)
		codexRosters := make(map[string]*codexPaneRoster)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if !s.terminal.hasLiveHost() {
				continue
			}
			s.tabSubsMu.Lock()
			hasSubs := len(s.tabSubs) > 0
			s.tabSubsMu.Unlock()
			if !hasSubs && !s.hasClientEventSubscribers() {
				continue
			}
			listCtx, cancel := context.WithTimeout(ctx, time.Second)
			sessions, err := s.terminal.listSessions(listCtx)
			cancel()
			if err != nil {
				continue
			}
			s.agentHooks.pollCodexRosters(sessions.Sessions, codexRosters)
			sigByWT := s.agentPresenceSignatures(sessions.Sessions)
			rowsChanged := false
			for wt, b := range sigByWT {
				sig := b.String()
				if lastSigByWT[wt] != sig {
					lastSigByWT[wt] = sig
					s.broadcastSessionTabsUpdated(wt)
					rowsChanged = true
				}
			}
			for wt := range lastSigByWT {
				if sigByWT[wt] == nil {
					delete(lastSigByWT, wt)
					s.broadcastSessionTabsUpdated(wt)
					rowsChanged = true
				}
			}
			if rowsChanged {
				s.emitWorktreeRowsChanged()
				s.emitAgentListChanged()
			}
		}
	}()
}

func (s *runtimeServer) agentPresenceSignatures(sessions []ptyhost.Session) map[string]*strings.Builder {
	// A non-empty Builder contains a self-pointer and must never be copied.
	signatures := make(map[string]*strings.Builder)
	for _, sess := range sessions {
		rec, ok := s.terminal.record(sess)
		if !ok || rec.WorktreeID == "" {
			continue
		}
		b := signatures[rec.WorktreeID]
		if b == nil {
			b = new(strings.Builder)
			signatures[rec.WorktreeID] = b
		}
		det := resolveLiveTerminalAgentForServer(s, sess, rec)
		agType, agState, agTool := "", "", ""
		if det != nil {
			agType, agState, agTool = det.AgentType, agentProcessStatus(det), det.ToolName
		}
		b.WriteString(rec.Handle)
		b.WriteByte('|')
		b.WriteString(rec.Title)
		b.WriteByte('|')
		b.WriteString(agType)
		b.WriteByte('|')
		b.WriteString(agState)
		b.WriteByte('|')
		b.WriteString(agTool)
		b.WriteByte(';')
	}
	return signatures
}

// resolvePaneForegroundAgentPID resolves a hook-reported process ID to the long-lived
// agent process inside `paneRootPID` (climbing past any intermediate wrapper shells)
// and verifies it is still alive before recording PID liveness tracking.
func resolvePaneForegroundAgentPID(paneRootPID uint32, reportedPID int) (int, int64) {
	if reportedPID <= 1 {
		return 0, 0
	}
	targetPID := reportedPID
	// Windows panes can root at a launcher (Git Bash's bin/bash.exe runs usr/bin/bash.exe), whose
	// direct child is a shell that outlives the agent, so the reported PID is kept there.
	if paneRootPID > 0 && uint32(reportedPID) != paneRootPID && runtime.GOOS != "windows" {
		if byPP := readCachedProcessSnapshot().byPP; len(byPP) > 0 {
			parentOf := make(map[uint32]uint32, len(byPP)*2)
			for pp, kids := range byPP {
				for _, k := range kids {
					parentOf[k.pid] = pp
				}
			}
			cur := uint32(reportedPID)
			for depth := 0; depth < 16 && cur > 1; depth++ {
				pp, ok := parentOf[cur]
				if !ok {
					break
				}
				if pp == paneRootPID {
					targetPID = int(cur)
					break
				}
				cur = pp
			}
		}
	}
	if startMS, ok := orcad.ProcessStartTimeMS(targetPID); ok && startMS > 0 {
		return targetPID, startMS
	}
	if alive, _ := orcad.ProbeProcessAlive(targetPID); alive {
		return targetPID, 0
	}
	return 0, 0
}

// agentProcessStatus is the sidebar status for a live agent. A working agent that only waits
// on background tasks reports "monitoring", which GOrca's sidebar groups with working agents
// as Orca's agent list does.
func agentProcessStatus(det *detectedTerminalAgent) string {
	if det.State == "working" && det.WorkingMode == "monitoring" {
		return "monitoring"
	}
	return det.State
}
