package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// folderWorkspaceUpdateFields are the fields of Orca's FolderWorkspaceUpdate
// `updates` that GOrca stores as given. folderPath and the linked-item fields
// need validation and normalization GOrca does not have, so they are refused
// rather than stored unchecked.
var folderWorkspaceUpdateFields = map[string]bool{
	"name": true, "comment": true, "isArchived": true, "isUnread": true, "isPinned": true,
	"sortOrder": true, "manualOrder": true, "workspaceStatus": true, "createdWithAgent": true,
	"pendingFirstAgentMessageRename": true, "firstAgentMessageRenameError": true,
	"lastActivityAt": true, "diffComments": true,
}

var errFolderWorkspaceIDShared = errors.New("folder workspace id is shared")

// updateFolderWorkspace serves Orca's folderWorkspace.update:
// {folderWorkspaceId, requireUniqueId?, updates} answered with
// {folderWorkspace}, null when no folder workspace has that id.
func (c catalog) updateFolderWorkspace(ctx context.Context, store *profile.Store, fields map[string]json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		FolderWorkspaceID string                     `json:"folderWorkspaceId"`
		RequireUniqueID   bool                       `json:"requireUniqueId"`
		Updates           map[string]json.RawMessage `json:"updates"`
	}
	raw, _ := json.Marshal(fields)
	if json.Unmarshal(raw, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid folderWorkspace.update parameters")
	}
	id := strings.TrimPrefix(strings.TrimSpace(p.FolderWorkspaceID), "folder:")
	if id == "" {
		return nil, rpcError("invalid_argument", "Missing folder workspace id")
	}
	var unsupported []string
	for k := range p.Updates {
		if !folderWorkspaceUpdateFields[k] {
			unsupported = append(unsupported, k)
		}
	}
	if len(unsupported) > 0 {
		sort.Strings(unsupported)
		return nil, rpcError("invalid_argument", "This GOrca cannot change "+strings.Join(unsupported, ", ")+" of a folder workspace. Nothing was changed.")
	}
	// Orca's OptionalString: an empty name means no change.
	if v, ok := p.Updates["name"]; ok {
		var name string
		if json.Unmarshal(v, &name) != nil || name == "" {
			delete(p.Updates, "name")
		}
	}

	var updated map[string]json.RawMessage
	_, err := store.MutateDomains(ctx, []string{"folderWorkspaces"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		var list []map[string]json.RawMessage
		_ = json.Unmarshal(cur["folderWorkspaces"], &list)
		var matches []int
		for i := range list {
			var curID string
			_ = json.Unmarshal(list[i]["id"], &curID)
			if curID == id {
				matches = append(matches, i)
			}
		}
		if p.RequireUniqueID && len(matches) > 1 {
			return nil, fmt.Errorf("%w: %d folder workspaces", errFolderWorkspaceIDShared, len(matches))
		}
		for _, i := range matches {
			for k, v := range p.Updates {
				list[i][k] = v
			}
			updated = list[i]
		}
		enc, mErr := json.Marshal(list)
		return map[string]json.RawMessage{"folderWorkspaces": enc}, mErr
	})
	if errors.Is(err, errFolderWorkspaceIDShared) {
		return nil, rpcError("selector_ambiguous", fmt.Sprintf("Folder workspace id %q belongs to more than one folder workspace, so no selector can name one of them. Nothing was changed. Remove one of these folder workspaces and add its folder again so it gets its own id.", id))
	}
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	if updated == nil {
		return map[string]any{"folderWorkspace": nil}, nil
	}
	return map[string]any{"folderWorkspace": updated}, nil
}
