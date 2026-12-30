package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// The owner moves the checkout before asking the bot. A refused hand-over
// restores its old parent only if nobody has moved it again in the meantime.
type workspaceParentChange struct {
	child, parent              string
	cross                      *orcarpc.WorktreeParentRef
	clear, botHome, localStamp bool
	expected                   *string
	stamp                      *orcarpc.WorktreeBotOwner
}

func (c catalog) handoffWorktree(ctx context.Context, selector string) (orcarpc.WorktreeInfo, *orcarpc.RPCError) {
	wt, err := c.resolveWorktree(ctx, selector)
	if err != nil {
		return wt, err
	}
	_, _, suffix, git := workspace.SplitWorktreeID(wt.ID)
	repo, found := c.findLocalRepo("id:" + wt.RepoID)
	if !git || suffix != "" || !found || repo.Kind == "folder" || !isLocalRepo(repo) || wt.ArchivedFlag() {
		return wt, rpcError("invalid_argument", "Choose an active Git worktree")
	}
	if info, err := os.Stat(wt.Path); err != nil || !info.IsDir() {
		return wt, rpcError("worktree_not_found", "The workspace is unavailable")
	}
	return wt, nil
}

func (c catalog) workspaceParentChange(ctx context.Context, id string, fields map[string]json.RawMessage) (*workspaceParentChange, *orcarpc.RPCError) {
	if fields["parentWorktree"] == nil && fields["crossStoreParent"] == nil && fields["noParent"] == nil && fields["botOwner"] == nil && fields["ifParentWorkspace"] == nil {
		return nil, nil
	}
	var p struct {
		Parent   string                     `json:"parentWorktree"`
		Cross    *orcarpc.WorktreeParentRef `json:"crossStoreParent"`
		Clear    bool                       `json:"noParent"`
		BotHome  bool                       `json:"crossStoreParentIsBotHome"`
		Expected *string                    `json:"ifParentWorkspace"`
		Owner    *orcarpc.WorktreeBotOwner  `json:"botOwner"`
	}
	for field, dest := range map[string]any{"parentWorktree": &p.Parent, "crossStoreParent": &p.Cross, "noParent": &p.Clear, "crossStoreParentIsBotHome": &p.BotHome, "ifParentWorkspace": &p.Expected, "botOwner": &p.Owner} {
		if raw, ok := fields[field]; ok && (string(raw) == "null" || json.Unmarshal(raw, dest) != nil) {
			return nil, rpcError("invalid_argument", "Invalid "+field)
		}
	}
	if p.Clear && (p.Parent != "" || p.Cross != nil) || p.Cross != nil && p.Parent != "" {
		return nil, rpcError("invalid_argument", "Choose one parent or no parent")
	}
	if p.Parent == "" && p.Cross == nil && !p.Clear && p.Owner == nil {
		if p.Expected == nil && fields["parentWorktree"] == nil && fields["crossStoreParent"] == nil && fields["botOwner"] == nil {
			return nil, nil
		}
		return nil, rpcError("invalid_argument", "A parent change is required")
	}
	if p.Owner != nil {
		// A local caller must never be able to forge a bot's ownership or
		// cleanup provenance through worktree.set. Only another paired host
		// may stamp its already linked workspace, checked again at commit.
		principal, _ := ctx.Value(rpcPrincipalKey{}).(*paired.Principal)
		_, peerErr := peerKeyOf(principal)
		if peerErr != nil || principal.HasGrant(paired.GrantTerminalOffer) || principal.HasCapability(orcarpc.CLIAgentCallerClientCapability) ||
			p.Owner.InstallationID == "" || p.Owner.BotID == "" || p.Owner.How != "handed-over" || p.Owner.Released ||
			p.Owner.Placement != "" || p.Clear || p.Parent != "" || p.Cross != nil {
			return nil, rpcError("forbidden", "Only a paired bot host can stamp a handed-over workspace")
		}
	}
	wt, err := c.handoffWorktree(ctx, id)
	if err != nil {
		return nil, err
	}
	change := &workspaceParentChange{child: wt.ID, clear: p.Clear, expected: p.Expected, cross: p.Cross, botHome: p.BotHome, stamp: p.Owner}
	if p.Parent != "" {
		selector := strings.TrimPrefix(strings.TrimPrefix(p.Parent, "id:"), "worktree:")
		parent, err := c.resolveWorktree(ctx, selector)
		if err != nil {
			return nil, err
		}
		if parent.ArchivedFlag() || workspace.WorktreeIDsEqual(wt.ID, parent.ID) {
			return nil, rpcError("invalid_argument", "Choose another active workspace as parent")
		}
		change.parent = parent.ID
	}
	if ref := p.Cross; ref != nil {
		ident := c.server.currentIdentity()
		folder, isFolder := strings.CutPrefix(ref.WorkspaceKey, "folder:")
		_, _, _, worktree := workspace.SplitWorktreeID(strings.TrimPrefix(ref.WorkspaceKey, "worktree:"))
		if ident == nil || ref.InstallationID == "" || ref.InstallationID == ident.Descriptor.InstallationID || ref.InstanceID == "" || (isFolder && folder != ref.InstanceID) || (!isFolder && (!strings.HasPrefix(ref.WorkspaceKey, "worktree:") || !worktree)) {
			return nil, rpcError("invalid_argument", "Choose a verified parent on another computer")
		}
	}
	return change, nil
}

type handoffEdge struct {
	Parent string                     `json:"parentWorktreeId"`
	Cross  *orcarpc.WorktreeParentRef `json:"crossStoreParent"`
}

func (edge handoffEdge) key() string {
	if edge.Cross != nil {
		return edge.Cross.WorkspaceKey
	}
	if edge.Parent == "" || strings.HasPrefix(edge.Parent, "folder:") {
		return edge.Parent
	}
	return "worktree:" + edge.Parent
}

func (ch *workspaceParentChange) apply(cur, entry, updates map[string]json.RawMessage) *orcarpc.RPCError {
	const domain = "worktreeLineageById"
	rows := map[string]json.RawMessage{}
	if raw := cur[domain]; len(raw) != 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &rows); err != nil {
			return rpcError("runtime_error", err.Error())
		}
	}
	key := func(id string) string {
		if _, ok := rows[id]; !ok {
			for k := range rows {
				if workspace.WorktreeIDsEqual(k, id) {
					return k
				}
			}
		}
		return id
	}
	child := key(ch.child)
	var prev handoffEdge
	if row := rows[child]; len(row) > 0 && json.Unmarshal(row, &prev) != nil {
		return rpcError("runtime_error", "Cannot read the workspace's current parent")
	}
	if ch.expected != nil && prev.key() != *ch.expected {
		return rpcError("lineage_parent_changed", "lineage_parent_changed: the workspace was moved since.")
	}
	if stamp := ch.stamp; stamp != nil {
		if ch.localStamp {
			if prev.Cross != nil {
				return rpcError("lineage_parent_changed", "The workspace was moved to another computer")
			}
		} else if prev.Cross == nil || prev.Cross.InstallationID != stamp.InstallationID || !strings.HasPrefix(prev.Cross.WorkspaceKey, "folder:") {
			return rpcError("forbidden", "That workspace is not under the paired bot's home")
		}
		entry["botOwner"] = mustJSON(stamp)
		return nil
	}
	if ch.clear {
		delete(rows, child)
		if ch.expected == nil {
			delete(entry, "botOwner")
		}
	} else {
		// Check the whole chain in this transaction; two simultaneous drags
		// cannot make each other their parent. A foreign edge ends the walk.
		for id, n := ch.parent, 0; id != "" && !strings.HasPrefix(id, "folder:"); n++ {
			if n > len(rows) || workspace.WorktreeIDsEqual(ch.child, id) {
				return rpcError("invalid_argument", "Workspace parent cycle")
			}
			var edge handoffEdge
			if raw := rows[key(id)]; len(raw) != 0 && json.Unmarshal(raw, &edge) != nil {
				return rpcError("runtime_error", "Cannot read workspace lineage")
			}
			id = edge.Parent
		}
		source := "manual-action"
		if ch.botHome {
			source = "bot-hand-over"
		}
		row := map[string]any{"worktreeId": ch.child, "createdAt": nowMillis(), "origin": "manual", "capture": map[string]string{"source": source, "confidence": "explicit"}}
		if ch.cross != nil {
			row["crossStoreParent"] = ch.cross
		} else {
			row["parentWorktreeId"] = ch.parent
		}
		rows[child] = mustJSON(row)
	}
	updates[domain] = mustJSON(rows)
	return nil
}
