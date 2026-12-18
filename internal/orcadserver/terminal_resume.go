package orcadserver

import (
	"context"
	"os"
	"path/filepath"

	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (c catalog) materializeSavedTerminal(ctx context.Context, worktree, tab, leaf, title string, lost []orcarpc.TerminalInfo) (orcarpc.TerminalInfo, *orcarpc.RPCError) {
	if c.server == nil || c.server.terminal == nil || c.server.terminal.host == nil {
		return orcarpc.TerminalInfo{}, nil
	}
	t := c.server.terminal
	t.mu.Lock()
	defer t.mu.Unlock()
	// Another snapshot may have already rebound the pane while we waited.
	inventory, err := t.listSessions(ctx)
	if err != nil {
		return orcarpc.TerminalInfo{}, ptyFailure(err)
	}
	for _, session := range inventory.Sessions {
		if !session.IsAlive {
			continue
		}
		if rec, ok := t.record(session); ok && workspace.WorktreeIDsEqual(rec.WorktreeID, worktree) {
			if parent, pane := terminalTabIdentity(rec); parent == tab && pane == leaf {
				return rec, nil
			}
		}
	}
	// Never reach behind the latest incarnation, even if it lacked a report.
	var resumeFrom *ptyhost.ResumeSource
	if rec, ok := latestLostTerminal(lost); ok && rec.IncarnationID != "" {
		if prior, present := t.readTerminalTabRecord(rec.Handle); present && prior.IncarnationID == rec.IncarnationID {
			resumeFrom = &ptyhost.ResumeSource{Handle: rec.Handle, IncarnationID: rec.IncarnationID}
			title = firstNonempty(title, prior.CustomTitle)
		} else {
			return orcarpc.TerminalInfo{}, nil // Closed or rebound after the snapshot was taken.
		}
	}
	record, rpcErr := t.createLocked(ctx, orcarpc.TerminalCreateParams{
		Worktree: "id:" + worktree,
		TabID:    tab,
		LeafID:   leaf,
		Title:    title,
	}, c, "", "", resumeFrom)
	if rpcErr != nil {
		return record, rpcErr
	}
	for _, rec := range lost {
		_ = os.Remove(filepath.Join(t.dir, rec.Handle+".json"))
		t.evictDiskRecord(rec.Handle)
	}
	return record, nil
}

func latestLostTerminal(records []orcarpc.TerminalInfo) (orcarpc.TerminalInfo, bool) {
	var latest orcarpc.TerminalInfo
	unique := false
	for _, rec := range records {
		switch {
		case rec.StartedAtMS > latest.StartedAtMS:
			latest, unique = rec, true
		case rec.StartedAtMS == latest.StartedAtMS:
			unique = false
		}
	}
	return latest, unique
}
