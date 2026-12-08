package orcadserver

import (
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Orca's notification text limits (src/main/ipc/notification-options.ts:8-10) and the
// mobile push clip (src/shared/mobile-push-alert.ts:84-85).
const (
	notificationAgentLabelMaxLength   = 40
	notificationTitleContextMaxLength = 80
	notificationBodyPreviewMaxLength  = 180
	notificationToolNameMaxLength     = 60
	mobilePushTitleMaxLength          = 80
	mobilePushBodyMaxLength           = 180
)

// agentNotificationRequest is the part of Orca's NotificationDispatchRequest
// (src/shared/notification-settings-types.ts:71-106) an agent alert is worded from.
type agentNotificationRequest struct {
	RepoLabel     string
	WorktreeLabel string
	// TerminalTitle is the pane title a title-only completion was seen with.
	TerminalTitle      string
	AgentType          string
	AgentState         string
	AgentPrompt        string
	AgentToolName      string
	AgentToolInput     string
	AgentLastAssistant string
	// AgentTurnOutcome is Orca's verdict on the turn ("success", "failure", ...).
	AgentTurnOutcome string
}

// buildAgentNotificationOptions words an agent alert as Orca's buildNotificationOptions
// (notification-options.ts:12-44) does for the agent-task-complete source: with any agent
// snapshot field the title names the workspace, agent and status and the body previews the
// reply or tool; without one it is the generic "Task complete" alert.
func buildAgentNotificationOptions(r agentNotificationRequest) (title, body string) {
	if r.hasAgentSnapshot() {
		agentLabel := formatNotificationAgentLabel(r.AgentType)
		status := agentNotificationStatusText(r)
		title = notificationWorktreeContext(r) + " - " + agentLabel + " " + status
		if rich := agentNotificationRichBody(r); rich != "" {
			return title, rich
		}
		return title, agentLabel + " " + status + "."
	}
	// buildAgentTaskCompleteFallbackNotificationOptions (notification-options.ts:174-198).
	title = "Task complete in " + firstNonempty(r.WorktreeLabel, "workspace")
	switch {
	case r.RepoLabel != "" && r.TerminalTitle != "":
		body = r.RepoLabel + " · " + r.TerminalTitle
	case r.RepoLabel != "":
		body = r.RepoLabel
	case r.TerminalTitle != "":
		body = r.TerminalTitle
	default:
		body = "A coding agent finished working."
	}
	return title, body
}

// hasAgentSnapshot is notification-options.ts:123-133.
func (r agentNotificationRequest) hasAgentSnapshot() bool {
	return r.AgentType != "" || r.AgentState != "" || r.AgentPrompt != "" || r.AgentToolName != "" ||
		r.AgentToolInput != "" || r.AgentLastAssistant != "" || r.AgentTurnOutcome != ""
}

// agentNotificationStatusText is formatAgentNotificationStatusText (notification-options.ts:76-103).
func agentNotificationStatusText(r agentNotificationRequest) string {
	switch r.AgentState {
	case "blocked", "waiting":
		return "needs input"
	case "working":
		return "working"
	case "done":
	default:
		return "finished"
	}
	switch r.AgentTurnOutcome {
	case "failure", "interruption":
		return "failed"
	case "cancellation", "superseded", "unconfirmed":
		return "stopped"
	}
	return "finished"
}

// notificationWorktreeContext is formatNotificationWorktreeContext (notification-options.ts:105-121).
func notificationWorktreeContext(r agentNotificationRequest) string {
	worktree := normalizeNotificationText(r.WorktreeLabel, notificationTitleContextMaxLength)
	repo := normalizeNotificationText(r.RepoLabel, notificationTitleContextMaxLength)
	if repo != "" && worktree != "" {
		return normalizeNotificationText(repo+" / "+worktree, notificationTitleContextMaxLength)
	}
	return firstNonempty(worktree, repo, "workspace")
}

// agentNotificationRichBody is buildAgentTaskCompleteRichBody (notification-options.ts:135-172):
// the reply, else the tool and its input, else nothing.
func agentNotificationRichBody(r agentNotificationRequest) string {
	if reply := normalizeNotificationText(r.AgentLastAssistant, notificationBodyPreviewMaxLength); reply != "" {
		return reply
	}
	tool := normalizeNotificationText(r.AgentToolName, notificationToolNameMaxLength)
	input := normalizeNotificationText(r.AgentToolInput, notificationBodyPreviewMaxLength)
	switch {
	case tool != "" && input != "":
		return "Using " + tool + ": " + input
	case tool != "":
		return "Using " + tool
	case input != "":
		return "Tool input: " + input
	}
	return ""
}

// notificationAgentLabels is Orca's WELL_KNOWN_LABELS
// (src/shared/agent-status/presentation/agent-type-label.ts:4-36).
var notificationAgentLabels = map[string]string{
	"claude": "Claude", "codebuddy": "CodeBuddy", "openclaude": "OpenClaude", "codex": "Codex",
	"qoder": "Qoder CLI", "qodercli": "Qoder CLI", "gemini": "Gemini", "antigravity": "Antigravity",
	"amp": "Amp", "copilot": "GitHub Copilot", "opencode": "OpenCode", "opencode2": "OpenCode 2",
	"mimo-code": "MiMo Code", "cursor": "Cursor", "aider": "Aider", "pi": "Pi", "omp": "OMP",
	"prime-agent": "Prime Agent", "droid": "Droid", "command-code": "Command Code", "grok": "Grok",
	"hermes": "Hermes", "devin": "Devin", "ante": "Ante", "trae": "Trae", "kimi": "Kimi",
	"muse": "Muse", "zcode": "ZCode", "dsh": "DeepSeek Harness", "dsb": "DeepSeek Build",
	"jcode": "Jcode",
}

// formatNotificationAgentLabel is formatNotificationAgentLabel plus formatAgentTypeLabel
// (notification-options.ts:200-204, agent-type-label.ts:38-44).
func formatNotificationAgentLabel(agentType string) string {
	agentType = normalizeNotificationText(agentType, notificationAgentLabelMaxLength)
	if agentType == "" || agentType == "unknown" {
		return "Agent"
	}
	if label, ok := notificationAgentLabels[agentType]; ok {
		return label
	}
	return agentType
}

// normalizeNotificationText is Orca's normalizeNotificationText (notification-options.ts:206-216):
// collapse each run of JavaScript white space to one space, trim, and cut to maxLength UTF-16
// code units ending in "…", never splitting a surrogate pair.
func normalizeNotificationText(value string, maxLength int) string {
	var b strings.Builder
	pendingSpace := false
	for _, r := range value {
		if isJSWhiteSpace(r) {
			pendingSpace = b.Len() > 0
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
	}
	normalized := b.String()
	units := 0
	cut := -1
	for i, r := range normalized {
		n := utf16.RuneLen(r)
		if n < 0 {
			n = 1
		}
		if cut < 0 && units+n > maxLength-1 {
			cut = i
		}
		units += n
	}
	if units <= maxLength {
		return normalized
	}
	return normalized[:cut] + "…"
}

// isJSWhiteSpace is the JavaScript `\s` class, which String.prototype.trim also strips.
func isJSWhiteSpace(r rune) bool {
	switch {
	case r == ' ', r >= '\t' && r <= '\r', r == 0xa0, r == 0x1680, r >= 0x2000 && r <= 0x200a,
		r == 0x2028, r == 0x2029, r == 0x202f, r == 0x205f, r == 0x3000, r == 0xfeff:
		return true
	}
	return false
}

// notificationWorkspaceLabels names a workspace for an alert the way Orca's host does
// (readTerminalAgentWorkspaceLabels, src/main/runtime/construction/orca-runtime-agent-transitions.ts:194-221):
// a folder workspace by its project group and folder, a worktree by its repository and its
// listed display name or branch, else its saved display name, else fallback (which callers
// default the way their Orca counterpart does). Like Orca it
// reads only what is in memory, so an alert never waits on git.
func (s *runtimeServer) notificationWorkspaceLabels(worktreeID, fallback string) (repoLabel, worktreeLabel string) {
	ws := s.catalog.currentWorkspace()
	if folderID, ok := strings.CutPrefix(worktreeID, "folder:"); ok {
		for _, fw := range ws.FolderWorkspaces {
			if fw.ID != folderID {
				continue
			}
			for _, g := range ws.ProjectGroups {
				if g.ID == fw.ProjectGroupID {
					repoLabel = g.Name
					break
				}
			}
			return repoLabel, firstNonempty(fw.Name, fallback)
		}
		return "", fallback
	}
	repoID, _, _, ok := workspace.SplitWorktreeID(worktreeID)
	if !ok {
		return "", fallback
	}
	var repo orcarpc.RepoInfo
	found := false
	for _, r := range s.catalog.currentRepos() {
		if r.ID == repoID {
			repo, found = r, true
			break
		}
	}
	if !found {
		return "", fallback
	}
	repoLabel = repo.DisplayName
	if row, ok := peekListedWorktree(repo, ws, worktreeID); ok {
		return repoLabel, firstNonempty(row.DisplayName, row.Branch, fallback)
	}
	for id, meta := range ws.WorktreeMeta {
		if workspace.WorktreeIDsEqual(id, worktreeID) && (meta.HostID == nil || *meta.HostID == "" || *meta.HostID == "local") {
			return repoLabel, firstNonempty(meta.DisplayName, fallback)
		}
	}
	return repoLabel, fallback
}

// peekListedWorktree finds a worktree in the last cached `git worktree list` of its
// repository without running git.
func peekListedWorktree(repo orcarpc.RepoInfo, ws profile.Workspace, worktreeID string) (orcarpc.WorktreeInfo, bool) {
	activeWT := ""
	if ws.WorkspaceSession.ActiveWorktreeID != nil {
		activeWT = *ws.WorkspaceSession.ActiveWorktreeID
	}
	var rows []orcarpc.WorktreeInfo
	if repo.Kind == "folder" {
		rows = append(rows, folderWorktreeRow(repo, ws, activeWT, repo.ID+"::"+repo.Path, true))
		rows = append(rows, sharedFolderRows(repo, ws, activeWT)...)
	} else {
		wtPorcelainMu.Lock()
		entry, cached := wtPorcelainCache[filepath.Clean(repo.Path)]
		wtPorcelainMu.Unlock()
		if !cached {
			return orcarpc.WorktreeInfo{}, false
		}
		rows, _ = parseGitWorktrees(repo, entry.data, ws, activeWT)
	}
	for _, row := range rows {
		if workspace.WorktreeIDsEqual(row.ID, worktreeID) {
			return row, true
		}
	}
	return orcarpc.WorktreeInfo{}, false
}
