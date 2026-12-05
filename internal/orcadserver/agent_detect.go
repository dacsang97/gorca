package orcadserver

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type detectedTerminalAgent struct {
	AgentType string
	State     string // "working" | "blocked" | "waiting" | "done"
	Prompt    string
	Model     string
	ToolName  string
}

type procSnapshotEntry struct {
	pid  uint32
	ppid uint32
	comm string
	args string
}

var (
	procCacheMu   sync.Mutex
	procCacheAt   time.Time
	procCacheByPP map[uint32][]procSnapshotEntry
)

func readCachedProcessChildren() map[uint32][]procSnapshotEntry {
	if runtime.GOOS == "windows" {
		return nil
	}
	procCacheMu.Lock()
	defer procCacheMu.Unlock()
	if time.Since(procCacheAt) < 1200*time.Millisecond && procCacheByPP != nil {
		return procCacheByPP
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-eo", "pid=,ppid=,comm=,args=")
	orcad.HideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return procCacheByPP
	}
	byPP := make(map[uint32][]procSnapshotEntry, 128)
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid64, err1 := strconv.ParseUint(fields[0], 10, 32)
		ppid64, err2 := strconv.ParseUint(fields[1], 10, 32)
		if err1 != nil || err2 != nil || pid64 == 0 {
			continue
		}
		comm := fields[2]
		args := ""
		if len(fields) > 3 {
			args = strings.Join(fields[3:], " ")
		}
		byPP[uint32(ppid64)] = append(byPP[uint32(ppid64)], procSnapshotEntry{
			pid:  uint32(pid64),
			ppid: uint32(ppid64),
			comm: comm,
			args: args,
		})
	}
	procCacheByPP = byPP
	procCacheAt = time.Now()
	return byPP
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
	byPP := readCachedProcessChildren()
	if len(byPP) == 0 {
		return ""
	}
	queue := []uint32{shellPID}
	visited := map[uint32]bool{shellPID: true}
	var found string
	// Prefer outer wrapper identity (e.g. `omp` wrapping `pi`) by breadth-first order.
	for len(queue) > 0 && len(visited) < 64 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range byPP[cur] {
			if visited[child.pid] {
				continue
			}
			visited[child.pid] = true
			if ag := classifyAgentFromArgs(child.comm, child.args); ag != "" {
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

func hasBrailleSpinnerRune(s string) bool {
	for _, r := range s {
		if r >= 0x2800 && r <= 0x28ff {
			return true
		}
	}
	return false
}

func detectAgentFromTitle(title string) (agentType string, working bool) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return "", false
	}
	low := strings.ToLower(trimmed)
	spinner := hasBrailleSpinnerRune(trimmed) || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, ". ")

	switch {
	case strings.HasPrefix(trimmed, "OC |") || strings.Contains(low, "opencode 2") || strings.Contains(low, "opencode2"):
		if strings.Contains(low, "opencode 2") || strings.Contains(low, "opencode2") {
			return "opencode2", spinner
		}
		return "opencode", spinner
	case strings.Contains(low, "opencode"):
		return "opencode", spinner
	case strings.HasPrefix(trimmed, "\u2733 ") || trimmed == "\u2733" || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, ". "):
		return "claude", strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, ". ") || spinner
	case strings.HasPrefix(strings.ToUpper(trimmed), "OMP") || strings.Contains(low, "omp >"):
		return "omp", spinner
	case strings.HasPrefix(trimmed, "π") || strings.HasPrefix(low, "pi ") || low == "pi":
		return "pi", spinner
	case strings.Contains(low, "codex"):
		return "codex", spinner
	case strings.Contains(low, "antigravity") || strings.HasPrefix(low, "agy ") || low == "agy":
		return "antigravity", spinner
	case strings.Contains(low, "aider"):
		return "aider", spinner
	case strings.Contains(low, "cursor agent") || strings.HasPrefix(low, "cursor "):
		return "cursor", spinner
	case strings.Contains(low, "droid"):
		return "droid", spinner
	case strings.Contains(low, "hermes"):
		return "hermes", spinner
	case strings.Contains(low, "copilot"):
		return "copilot", spinner
	case strings.Contains(low, "qoder"):
		return "qoder", spinner
	case strings.Contains(low, "jcode"):
		return "jcode", spinner
	case strings.Contains(low, "devin"):
		return "devin", spinner
	case strings.Contains(low, "grok"):
		return "grok", spinner
	case strings.Contains(low, "zcode"):
		return "zcode", spinner
	case strings.HasPrefix(low, "claude") || (spinner && !strings.Contains(low, "openclaude")):
		return "claude", spinner
	}
	return "", false
}

func isValidAgentStatusState(s string) bool {
	switch s {
	case "working", "blocked", "waiting", "done":
		return true
	}
	return false
}

func resolveLiveTerminalAgentForServer(s *runtimeServer, sess ptyhost.Session, rec orcarpc.TerminalInfo) *detectedTerminalAgent {
	// 1. Authenticated managed hook binding for this exact live PTY incarnation (highest authority).
	// Shared projections carry normalized status only (never managed prompt or derived title).
	if s != nil && s.agentHooks != nil {
		if hooked := s.agentHooks.LookupStatus(sess); hooked != nil {
			return hooked
		}
	}

	// 2. Best-effort OSC 9999 status fallback. Untrusted OSC may supply display state/tool
	// fallback only — never hook identity, lifecycle events, or prompt-derived titles.
	if strings.TrimSpace(sess.AgentStatus) != "" {
		var osc struct {
			State     string `json:"state"`
			AgentType string `json:"agentType"`
			Model     string `json:"model"`
			ToolName  string `json:"toolName"`
		}
		if json.Unmarshal([]byte(sess.AgentStatus), &osc) == nil && isValidAgentStatusState(osc.State) {
			ag := strings.TrimSpace(osc.AgentType)
			if ag == "" || ag == "unknown" {
				if procAg := detectChildProcessAgent(derefUint32(sess.PID)); procAg != "" {
					ag = procAg
				} else if titleAg, _ := detectAgentFromTitle(firstNonempty(sess.LastTitle, rec.Title)); titleAg != "" {
					ag = titleAg
				} else {
					ag = normalizeAgentSlug(firstNonempty(rec.LaunchAgent, rec.AgentIdentity))
				}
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

	// 2. Live OS child process running inside the PTY shell
	procAg := detectChildProcessAgent(derefUint32(sess.PID))
	titleAg, titleWorking := detectAgentFromTitle(firstNonempty(sess.LastTitle, rec.Title))

	if procAg != "" {
		st := "done"
		if titleWorking {
			st = "working"
		}
		return &detectedTerminalAgent{
			AgentType: procAg,
			State:     st,
		}
	}

	// 3. Explicit terminal window title (e.g. remote/detached PTY or hookless TUI title)
	if titleAg != "" {
		st := "done"
		if titleWorking {
			st = "working"
		}
		return &detectedTerminalAgent{
			AgentType: titleAg,
			State:     st,
		}
	}

	// 4. Launch intent (`launchAgent` / `command`) if shell just started (< 5s old) before child forks
	launchAg := normalizeAgentSlug(firstNonempty(rec.LaunchAgent, classifyAgentFromArgs(rec.Command, rec.Command)))
	if launchAg != "" && rec.StartedAtMS > 0 && time.Now().UnixMilli()-rec.StartedAtMS < 5000 {
		return &detectedTerminalAgent{
			AgentType: launchAg,
			State:     "working",
		}
	}

	return nil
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
	return &orcarpc.SessionTabAgentStatus{
		State:          det.State,
		Prompt:         det.Prompt,
		UpdatedAt:      nowMS,
		StateStartedAt: startedAtMS,
		PaneKey:        paneKey,
		TerminalHandle: handle,
		WorktreeID:     worktreeID,
		AgentType:      det.AgentType,
		Model:          det.Model,
		ToolName:       det.ToolName,
	}
}

func (s *runtimeServer) startAgentPresenceWatcher(ctx context.Context) {
	if s == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		lastSigByWT := make(map[string]string)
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
			if !hasSubs {
				continue
			}
			listCtx, cancel := context.WithTimeout(ctx, time.Second)
			sessions, err := s.terminal.listSessions(listCtx)
			cancel()
			if err != nil {
				continue
			}
			sigByWT := make(map[string]strings.Builder)
			seenWT := make(map[string]bool)
			for _, sess := range sessions.Sessions {
				if !sess.IsAlive {
					continue
				}
				rec, ok := s.terminal.record(sess)
				if !ok || rec.WorktreeID == "" {
					continue
				}
				det := resolveLiveTerminalAgentForServer(s, sess, rec)
				agType, agState, agTool := "", "", ""
				if det != nil {
					agType, agState, agTool = det.AgentType, det.State, det.ToolName
				}
				b := sigByWT[rec.WorktreeID]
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
				sigByWT[rec.WorktreeID] = b
				seenWT[rec.WorktreeID] = true
			}
			for wt, b := range sigByWT {
				sig := b.String()
				if lastSigByWT[wt] != sig {
					lastSigByWT[wt] = sig
					s.broadcastSessionTabsUpdated(wt)
				}
			}
			for wt := range lastSigByWT {
				if !seenWT[wt] {
					delete(lastSigByWT, wt)
					s.broadcastSessionTabsUpdated(wt)
				}
			}
		}
	}()
}

// resolvePaneForegroundAgentPID resolves a hook-reported process ID to the long-lived
// agent process inside `paneRootPID` (climbing past any intermediate wrapper shells)
// and verifies it is still alive before recording PID liveness tracking.
func resolvePaneForegroundAgentPID(paneRootPID uint32, reportedPID int) (int, int64) {
	if reportedPID <= 1 {
		return 0, 0
	}
	targetPID := reportedPID
	if paneRootPID > 0 && uint32(reportedPID) != paneRootPID {
		if byPP := readCachedProcessChildren(); len(byPP) > 0 {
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
