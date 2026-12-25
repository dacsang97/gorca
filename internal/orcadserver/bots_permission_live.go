package orcadserver

// A change of a bot's permission mode reaches its open chats at once, as Orca's
// syncBotHomePermission does: each chat's live process is moved to the mode, in the middle of a
// turn too. What the agents can do differs:
//   - Oh My Pi asks about every tool call and orcad answers, so a change holds from the next one;
//   - Claude takes the mode by control request (set_permission_mode). It allows Full access only in
//     a process launched for it, hence claudeBypassLaterFlag;
//   - Codex fixes a turn's approval and sandbox policy when the turn starts. Its running turn ends
//     in the mode it began with; the chat tells which one (turnPermissionMode).
// Once a turn runs in Full access, the approvals it already has on screen are allowed too, those
// Full access would not have asked about; Orca leaves them to the owner. Questions and plans stay.

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// botWirePermission is what a bot's mode asks of its agent.
func botWirePermission(agent, mode string) agentwire.Permission {
	if orcarpc.ChatAsksNoApprovals(agent) {
		return agentwire.PermissionFullAccess
	}
	switch canonicalBotMode(mode) {
	case orcarpc.PermFullAccess:
		return agentwire.PermissionFullAccess
	case orcarpc.PermAuto:
		if agent == "claude" || agent == "codex" || agent == "antigravity" {
			return agentwire.PermissionAuto
		}
	case orcarpc.PermAcceptEdits:
		if agent == "claude" || agent == "antigravity" {
			return agentwire.PermissionAcceptEdits
		}
	case orcarpc.PermOwn:
		return agentwire.PermissionOwn
	}
	return agentwire.PermissionAsk
}

// syncDefaultBotPermissions moves all open chats of bots that inherit Settings -> Agents
// (b["permissionMode"] == "") when host permission defaults change.
func (s *runtimeServer) syncDefaultBotPermissions(ctx context.Context) {
	if s == nil {
		return
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return
	}
	for _, b := range bots {
		if botPinnedPermissionMode(b) == "" {
			if id := botString(b, "id"); id != "" {
				s.syncBotPermission(ctx, id, "")
			}
		}
	}
}

// syncBotPermission moves the live processes of the bot's chats (or of the one chat named) to the
// mode on its record. The record is read with the lock held, so of two changes the later one holds.
func (s *runtimeServer) syncBotPermission(ctx context.Context, botID, only string) {
	m := s.agentSessions
	if m == nil {
		return
	}
	m.permissionSync.Lock()
	defer m.permissionSync.Unlock()
	bots, err := s.readBots(ctx)
	if err != nil {
		s.logDiag("bot_permission_sync_failed", map[string]any{"botId": botID, "error": err.Error()})
		return
	}
	_, b := findBot(bots, botID)
	if b == nil {
		return
	}
	hostPerms := s.hostAgentPermissions(ctx)
	agents := map[string]string{} // session id -> its agent
	m.mu.Lock()
	for sid, rec := range m.sessions {
		// A look around only reads, whatever the bot may do in its own chats.
		if rec != nil && rec.Bot != nil && rec.Bot.BotID == botID && !rec.Bot.LookAround && (only == "" || only == sid) {
			runMode := resolveBotRuntimePermissionModeWithPerms(b, rec.Agent, hostPerms)
			prev := rec.Options["permissionMode"]
			setSessionOption(rec, "permissionMode", runMode)
			if prev != runMode {
				rec.Sequence++
				m.markStateDirtyLocked(sid)
				m.markOptionsDirtyLocked(sid)
				m.publishLocked(sid)
				_ = m.saveSessionLocked(rec)
			}
			if m.drivers[sid] != nil {
				agents[sid] = rec.Agent
			}
		}
	}
	m.mu.Unlock()
	for sid, agent := range agents {
		runMode := resolveBotRuntimePermissionModeWithPerms(b, agent, hostPerms)
		opts := agentwire.Options{BotMode: runMode, Permission: botWirePermission(agent, runMode)}
		wctx, cancel := context.WithTimeout(ctx, relayWriteTimeout)
		err := m.drive(wctx, sid, func(d agentwire.Driver) []string {
			if sw, ok := d.(agentwire.ModeSwitcher); ok {
				return sw.SwitchMode(opts)
			}
			return nil
		})
		cancel()
		if err != nil {
			// The process is gone or going; the next turn starts one in the new mode.
			s.logDiag("bot_permission_sync_failed", map[string]any{"botId": botID, "sessionId": sid, "error": err.Error()})
		}
	}
}

// noteTurnModeLocked records the mode a bot's process runs in now, and says whether it changed.
// Callers hold the driver's lock and the manager's.
func (m *agentSessionManager) noteTurnModeLocked(rec *persistedAgentSession, drv agentwire.Driver) bool {
	sw, ok := drv.(agentwire.ModeSwitcher)
	if !ok || rec.Bot == nil || rec.Bot.TurnPermissionMode == "" {
		return false
	}
	mode := sw.RunningMode()
	if mode == "" || mode == rec.Bot.TurnPermissionMode {
		return false
	}
	rec.Bot.TurnPermissionMode = mode
	if mode == botFullAccess {
		go m.allowOpenApprovals(rec.SessionID)
	}
	return true
}

// allowOpenApprovals answers the approvals a bot's turn was waiting on when it came to run in Full
// access. Holding permissionSync, it is done before a later change of mode goes out.
func (m *agentSessionManager) allowOpenApprovals(sessionID string) {
	m.permissionSync.Lock()
	defer m.permissionSync.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), relayWriteTimeout)
	defer cancel()
	var answers []agentwire.Answer
	_ = m.drive(ctx, sessionID, func(d agentwire.Driver) []string {
		if sw, ok := d.(agentwire.ModeSwitcher); ok {
			answers = sw.Covered()
		}
		return nil
	})
	for _, a := range answers {
		env := orcarpc.AgentSessionMutationEnvelope{SessionID: sessionID, ClientOperationID: "full_access_" + a.RequestID}
		// One the owner answered meanwhile is refused.
		_, _, _ = m.resolvePromptResponse(ctx, env, "", a.RequestID, 0, a.OptionID, nil, false)
	}
}

// claudeBypassLaterFlag lets a Claude process that starts asking be switched to Full access while
// it runs. On its own it allows nothing.
const claudeBypassLaterFlag = "--allow-dangerously-skip-permissions"

type claudeBinary struct {
	path    string
	size    int64
	modTime time.Time
}

var claudeBypassLater sync.Map // claudeBinary -> bool

// claudeTakesBypassLater says whether the Claude at path starts with claudeBypassLaterFlag: an old
// one stops at a flag it doesn't know, and every one refuses this flag as root.
func claudeTakesBypassLater(ctx context.Context, path string) bool {
	if os.Geteuid() == 0 {
		return false
	}
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	key := claudeBinary{path, st.Size(), st.ModTime()}
	if known, ok := claudeBypassLater.Load(key); ok {
		return known.(bool)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--help")
	cmd.WaitDelay = time.Second
	help, err := cmd.Output()
	if err != nil {
		return false // asked again at the next launch
	}
	takes := strings.Contains(string(help), claudeBypassLaterFlag)
	claudeBypassLater.Store(key, takes)
	return takes
}
