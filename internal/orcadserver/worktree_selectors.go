package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Orca's CLI documents these workspace selectors besides an exact id.
var namedWorktreeSelectorPrefixes = []string{"path:", "name:", "branch:", "issue:", "identity:"}

func isNamedWorktreeSelector(sel string) bool {
	for _, p := range namedWorktreeSelectorPrefixes {
		if strings.HasPrefix(sel, p) {
			return true
		}
	}
	return false
}

// resolveNamedWorktree resolves a `path:`, `name:` or `branch:` selector across
// this machine's workspaces. found=false with no error means no workspace matched.
func (c catalog) resolveNamedWorktree(ctx context.Context, sel string) (orcarpc.WorktreeInfo, bool, *orcarpc.RPCError) {
	kind, value, _ := strings.Cut(sel, ":")
	value = strings.TrimSpace(value)
	if value == "" {
		return orcarpc.WorktreeInfo{}, false, rpcError("invalid_argument", "Selector "+kind+": needs a value")
	}
	if kind == "issue" || kind == "identity" {
		return orcarpc.WorktreeInfo{}, false, rpcError("invalid_argument", "GOrca does not support "+kind+": selectors yet; pass id:, path:, name: or branch:")
	}
	out, rpcErr := c.worktreeList(ctx, nil)
	if rpcErr != nil {
		return orcarpc.WorktreeInfo{}, false, rpcErr
	}
	var matches []orcarpc.WorktreeInfo
	for _, row := range out.(worktreeList).Worktrees {
		var ok bool
		switch kind {
		case "path":
			ok = workspace.PathsEqual(row.Path, value)
		case "name":
			ok = row.DisplayName == value || (row.DisplayName == "" && row.Name == value)
		case "branch":
			ok = strings.TrimPrefix(row.Branch, "refs/heads/") == strings.TrimPrefix(value, "refs/heads/")
		}
		if ok {
			matches = append(matches, row)
		}
	}
	if len(matches) > 1 && kind == "path" {
		// A folder project's shared spaces reuse its path; the path names the project itself.
		var primary []orcarpc.WorktreeInfo
		for _, m := range matches {
			if _, _, instance, ok := workspace.SplitWorktreeID(m.ID); !ok || instance == "" {
				primary = append(primary, m)
			}
		}
		if len(primary) > 0 {
			matches = primary
		}
	}
	switch len(matches) {
	case 0:
		return orcarpc.WorktreeInfo{}, false, nil
	case 1:
		return matches[0], true, nil
	}
	choices := make([]string, 0, len(matches))
	for _, m := range matches {
		choices = append(choices, fmt.Sprintf("id:%s (%s)", m.ID, m.Path))
	}
	return orcarpc.WorktreeInfo{}, false, rpcError("selector_ambiguous", "Several workspaces match "+sel+"; pass one of: "+strings.Join(choices, ", "))
}

// worktreeParamMethods take a `worktree` selector that names an existing workspace.
func worktreeParamTakesSelector(method string) bool {
	switch method {
	case "worktree.create", "worktree.list", "worktree.detectedList":
		return false
	}
	return strings.HasPrefix(method, "worktree.") ||
		strings.HasPrefix(method, "terminal.") ||
		strings.HasPrefix(method, "session.tabs.")
}

// canonicalizeWorktreeParam rewrites a named `worktree` selector to its exact
// `id:` so handlers that key state by id (metadata, tabs, sidebar events) act
// on the right workspace. An unmatched `path:` is left for terminal handlers,
// which treat it as a plain working directory.
func (c catalog) canonicalizeWorktreeParam(ctx context.Context, req localrpc.Request) (localrpc.Request, *orcarpc.RPCError) {
	if !worktreeParamTakesSelector(req.Method) || len(req.Params) == 0 {
		return req, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(req.Params, &fields) != nil {
		return req, nil
	}
	var sel string
	if json.Unmarshal(fields["worktree"], &sel) != nil {
		return req, nil
	}
	sel = strings.TrimSpace(sel)
	if !isNamedWorktreeSelector(sel) {
		return req, nil
	}
	row, found, rpcErr := c.resolveNamedWorktree(ctx, sel)
	if rpcErr != nil {
		return req, rpcErr
	}
	if !found {
		if strings.HasPrefix(sel, "path:") && strings.HasPrefix(req.Method, "terminal.") {
			return req, nil
		}
		return req, rpcError("worktree_not_found", "No workspace matches "+sel)
	}
	fields["worktree"], _ = json.Marshal("id:" + row.ID)
	req.Params, _ = json.Marshal(fields)
	return req, nil
}
