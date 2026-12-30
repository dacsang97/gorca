package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Only the host sets this notice. The agent gets the context; the chat shows
// a workspace divider and, when there is one, the owner's goal.
type botTakeOverNotice struct {
	Workspace string `json:"workspace"`
	Goal      string `json:"goal,omitempty"`
	Home      bool   `json:"home,omitempty"`
}

type botTakeOverKey struct{}

func withBotTurnTakeOver(ctx context.Context, data *botTakeOverNotice) context.Context {
	return context.WithValue(ctx, botTakeOverKey{}, data)
}

func botTurnTakeOver(ctx context.Context) *botTakeOverNotice {
	n, _ := ctx.Value(botTakeOverKey{}).(*botTakeOverNotice)
	return n
}

type botTakeOverParams struct {
	BotID    string `json:"botId"`
	Chat     string `json:"chat"`
	TakeOver struct {
		Workspace struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			Project     *string `json:"project"`
			Computer    *string `json:"computer"`
			Environment string  `json:"environment"`
		} `json:"workspace"`
		Agents []string `json:"agents"`
		Goal   *string  `json:"goal"`
	} `json:"takeOver"`
}

// These fields come from Git, the host catalog and sidebar labels, not from
// the owner writing a goal. They must never end Orca's note or start a line.
func handoffSingleLine(text string) bool {
	for _, r := range text {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Bidi_Control, r) {
			return false
		}
	}
	return true
}

// Escape note, code and quote delimiters without changing the selector used
// for lookup or the workspace name displayed in the chat.
var handoffEscapes = strings.NewReplacer("[", `\u005b`, "]", `\u005d`, "`", `\u0060`, `"`, `\u0022`)

func (p *botTakeOverParams) valid() bool {
	t := &p.TakeOver
	w := &t.Workspace
	label := func(text *string) bool {
		if text == nil {
			return true
		}
		if !handoffSingleLine(*text) {
			return false
		}
		*text = strings.TrimSpace(*text)
		return *text != "" && utf16CodeUnitLen(*text) <= 200
	}
	if strings.TrimSpace(p.BotID) == "" || p.Chat != "home" && p.Chat != "new" ||
		len(w.ID) > 128<<10 || !handoffSingleLine(w.ID) || len(w.Environment) > 256 || !handoffSingleLine(w.Environment) {
		return false
	}
	_, _, suffix, ok := workspace.SplitWorktreeID(w.ID)
	if !ok || suffix != "" || !label(&w.Name) || !label(w.Project) || !label(w.Computer) || t.Agents == nil || len(t.Agents) > 50 {
		return false
	}
	if t.Goal != nil {
		*t.Goal = strings.TrimSpace(*t.Goal)
		if *t.Goal == "" || utf16CodeUnitLen(*t.Goal) > 4000 {
			return false
		}
	}
	for i := range t.Agents {
		if !label(&t.Agents[i]) {
			return false
		}
	}
	return true
}

func (p *botTakeOverParams) kickoff() string {
	t := &p.TakeOver
	w := &t.Workspace
	escape := handoffEscapes.Replace
	name := escape(w.Name)
	id := escape(w.ID)
	_, path, _, _ := workspace.SplitWorktreeID(id)
	var text strings.Builder
	fmt.Fprintf(&text, "[Orca: your owner just handed you the workspace %s (id:%s", name, id)
	if w.Project != nil {
		text.WriteString(", project " + escape(*w.Project))
	}
	if w.Environment != "" {
		text.WriteString(", on the paired computer")
		if w.Computer != nil {
			text.WriteString(" " + escape(*w.Computer))
		}
		fmt.Fprintf(&text, " (environment %s)", escape(w.Environment))
	}
	fmt.Fprintf(&text, "). Orca already moved it under your home, so don't move it. Its path is %s; use full paths under it when pointing at its files (relative paths resolve against your home folder). ", path)
	count := len(t.Agents)
	if count == 0 {
		text.WriteString("It has no agents open.")
	} else {
		text.WriteString("Its agents keep running and now work for you: ")
		for i, agent := range t.Agents {
			if i > 0 {
				text.WriteString(", ")
			}
			text.WriteString(escape(agent))
		}
		text.WriteString(". `orca worktree ps --json` gives each one's handle.")
	}
	text.WriteString("]\n\n")
	if t.Goal == nil {
		agents := ""
		if count == 1 {
			agents = " (1 agent)"
		} else if count > 1 {
			agents = fmt.Sprintf(" (%d agents)", count)
		}
		fmt.Fprintf(&text, `Your owner gave no goal for it yet. Run no commands and don't contact its agents. Reply with exactly this one line and nothing else, then wait: "I've taken over %s%s. What should I do with it?"`, name, agents)
	} else {
		if count == 0 {
			text.WriteString("With no agent to ask, read its pull request and commits to see where things stand.")
		} else {
			text.WriteString("Ask each of its agents where things stand, as step 2 of \"Take over a workspace\" in `orca skills get orca-cli --reference takeover` says.")
		}
		text.WriteString("\n\nThen tell your owner in a few lines where things stand, and start on what they asked.\n\nYour owner's words:\n\n" + *t.Goal)
	}
	return text.String()
}

func (s *runtimeServer) botsTakeOver(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botTakeOverParams
	if json.Unmarshal(raw, &p) != nil || !p.valid() {
		return nil, botErr("invalid_argument", "Invalid workspace hand-over")
	}
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	if principal, _ := ctx.Value(rpcPrincipalKey{}).(*paired.Principal); principal != nil && !s.isBotPermissionPersonCaller(ctx) {
		return nil, botErr("forbidden", "Only your owner hands you a workspace, in Orca.")
	}
	// The phone may resend after losing the answer. Serialize the ownership
	// read, chat admission and stamp, not the bot's work on the turn.
	s.botTakeOverMu.Lock()
	defer s.botTakeOverMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.botsMu.Lock()
	bot, err := s.botForChatLocked(ctx, p.BotID)
	s.botsMu.Unlock()
	if err != nil {
		if botsRPCError(err).Code == "not_found" {
			return nil, botErr("invalid_argument", "bot_not_found")
		}
		return nil, err
	}
	if s.agentSessions == nil {
		return nil, botErr("runtime_unavailable", "Agent sessions are not running")
	}
	home := "folder:" + strings.TrimPrefix(botString(bot, "folderWorkspaceId"), "folder:")
	owner := orcarpc.WorktreeBotOwner{BotID: p.BotID, How: "handed-over"}
	if ident := s.currentIdentity(); ident != nil {
		owner.InstallationID = ident.Descriptor.InstallationID
	}
	w := &p.TakeOver.Workspace
	wt, remote, err := s.takeOverTarget(ctx, w.ID, w.Environment, home, owner.InstallationID)
	if err != nil {
		return nil, err
	}
	if !handoffSingleLine(wt.ID) {
		return nil, botErr("invalid_argument", "Invalid workspace path")
	}
	w.ID = wt.ID
	text := p.kickoff()
	notice := &botTakeOverNotice{Workspace: w.Name, Home: p.Chat == "home"}
	if p.TakeOver.Goal != nil {
		notice.Goal = *p.TakeOver.Goal
	}
	if prev := wt.BotOwner; prev != nil && prev.BotID == p.BotID && prev.InstallationID == owner.InstallationID && prev.How == owner.How {
		sid := prev.OriginChatSessionID
		if sid == "" && notice.Home {
			sid = botString(bot, "chatSessionId")
		}
		if s.agentSessions.tookOver(sid, p.BotID, text, notice.Home) {
			return map[string]any{"sessionId": sid}, nil
		}
	}
	var sid string
	if notice.Home {
		sid, _, err = s.ensureBotHomeChat(ctx, p.BotID)
	} else {
		s.botsMu.Lock()
		sid, err = s.createBotSessionLocked(ctx, bot, false, "", "Took over "+w.Name, true)
		s.botsMu.Unlock()
		owner.OriginChatSessionID = sid
	}
	if err != nil {
		return nil, err
	}
	if _, refused := s.agentSessions.submitTurn(withBotTurnTakeOver(ctx, notice), sid, mustJSON(text), ""); refused != nil {
		if !notice.Home {
			s.agentSessions.closeOrDeleteSession(context.WithoutCancel(ctx), sid, true)
			botTurnObservers.Delete(sid)
		}
		return nil, botErr("invalid_argument", fmt.Sprintf("%s couldn't take %s: %s", botString(bot, "name"), w.Name, refused.Message))
	}
	// Admission is final. A late metadata failure must not induce the client
	// to undo a move the bot already accepted, or overwrite a newer move.
	done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if remote != nil {
		err = remote.Call(done, "worktree.set", map[string]any{"worktree": "id:" + wt.ID, "botOwner": owner, "ifParentWorkspace": home}, nil)
		if saveErr := s.rememberHandedWorkspace(context.WithoutCancel(ctx), p.BotID, w.Environment, wt.ID); saveErr != nil {
			s.logDiag("bot_takeover_link_failed", map[string]any{"botId": p.BotID, "error": saveErr.Error()})
		}
	} else {
		change := &workspaceParentChange{child: wt.ID, expected: &home, stamp: &owner, localStamp: true}
		if _, failure := s.catalog.patchWorkspaceAndParent(done, wt.ID, nil, false, change); failure != nil {
			err = failure
		} else {
			s.catalog.noteWorkspaceMutated()
			s.emitWorktreesChanged(wt.RepoID)
		}
	}
	if err != nil {
		s.logDiag("bot_takeover_stamp_failed", map[string]any{"botId": p.BotID, "error": err.Error()})
	}
	return map[string]any{"sessionId": sid}, nil
}

// A stamped chat, not a client-supplied session id, is the durable receipt.
func (m *agentSessionManager) tookOver(sid, botID, text string, home bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sid]
	if rec == nil || rec.Bot == nil || rec.Bot.BotID != botID || rec.Bot.Retired || rec.Bot.Home != home {
		return false
	}
	for _, q := range rec.QueuedMessages {
		if q.TookOver != nil && q.Text == text {
			return true
		}
	}
	for i := len(rec.Items) - 1; i >= 0; i-- {
		it := rec.Items[i]
		if it != nil && it.TookOver != nil && it.Text == text {
			return true
		}
	}
	return false
}

func (s *runtimeServer) takeOverTarget(ctx context.Context, id, environment, home, installation string) (orcarpc.WorktreeInfo, *orcarpc.Client, error) {
	var wt orcarpc.WorktreeInfo
	if environment == "" {
		wt, err := s.catalog.handoffWorktree(ctx, id)
		if err != nil {
			return wt, nil, botErr(err.Code, err.Message)
		}
		if workspace.WorktreeIDsEqual(wt.ID, id) && wt.ParentWorktreeID == home && wt.CrossStoreParent == nil {
			return wt, nil, nil
		}
	} else {
		r := s.remoteOrchestration()
		peer, refused := r.server(environment)
		if refused != nil {
			return wt, nil, botErr(refused.Code, refused.Message)
		}
		if installation == "" || peer.id != environment {
			return wt, nil, botErr("invalid_argument", "A paired environment ID is required")
		}
		read, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		client, err := r.connect(read, peer)
		if err != nil {
			return wt, nil, err
		}
		row, err := client.WorktreeShow(read, id)
		if err != nil {
			return wt, nil, err
		}
		if ref := row.CrossStoreParent; workspace.WorktreeIDsEqual(row.ID, id) && !row.ArchivedFlag() && ref != nil && ref.InstallationID == installation && ref.WorkspaceKey == home && ref.InstanceID == strings.TrimPrefix(home, "folder:") {
			return *row, client, nil
		}
	}
	return wt, nil, botErr("invalid_argument", "The workspace is not under this bot's home")
}

func (s *runtimeServer) rememberHandedWorkspace(ctx context.Context, botID, environment, id string) error {
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	return s.mutateBotDomains(ctx, func(d *botDomains) error {
		_, b := findBot(d.Bots, botID)
		if b == nil {
			return botErr("not_found", "Bot not found")
		}
		prior, _ := b["handedPairedWorkspaces"].([]any)
		kept := prior[:0]
		for _, entry := range prior {
			row, _ := entry.(map[string]any)
			if row["environmentId"] != environment || row["worktreeId"] != id {
				kept = append(kept, entry)
			}
		}
		b["handedPairedWorkspaces"] = append(kept[max(0, len(kept)-49):], map[string]any{"environmentId": environment, "worktreeId": id, "at": nowMillis()})
		return nil
	})
}
