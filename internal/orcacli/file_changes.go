package orcacli

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func fileNavigation(p map[string]any) string {
	if p["focus"] == true {
		return "all"
	}
	return "caller"
}

func fileCommandParams(p map[string]any) *CLIError {
	p["relativePath"] = p["path"]
	delete(p, "path")
	p["navigation"] = fileNavigation(p)
	delete(p, "focus")
	for _, name := range []string{"line", "column"} {
		if v, ok := p[name]; ok {
			str, _ := v.(string)
			n, err := strconv.Atoi(str)
			if err != nil || n < 1 {
				return newCLIError("invalid_argument", "--"+name+" requires a positive integer", nil)
			}
			p[name] = n
		}
	}
	if p["column"] != nil && p["line"] == nil {
		return newCLIError("invalid_argument", "--column requires --line", nil)
	}
	return nil
}

func openChangedFiles(ctx context.Context, tr *cliTransport, p map[string]any) (json.RawMessage, string, *CLIError) {
	mode := "diff"
	if v, exists := p["mode"]; exists {
		mode, _ = v.(string)
	}
	if mode != "both" && mode != "diff" && mode != "edit" {
		return nil, "", newCLIError("invalid_argument", "Use --mode edit, diff, or both.", nil)
	}
	selector, _ := p["worktree"].(string)
	raw, id, err := tr.callFn(ctx, "worktree.show", map[string]any{"worktree": selector})
	if err != nil {
		return nil, id, err
	}
	var shown struct {
		Worktree struct {
			ID             string
			TaskFolderRoot string
		}
	}
	if json.Unmarshal(raw, &shown) != nil || shown.Worktree.ID == "" {
		return nil, id, newCLIError("runtime_error", "Missing workspace details", nil)
	}
	if shown.Worktree.TaskFolderRoot != "" {
		return nil, id, newCLIError("unsupported", "Select an individual Git checkout in this task folder.", nil)
	}
	raw, id, err = tr.callFn(ctx, "git.status", map[string]any{"worktree": selector, "includeUpstreamStatus": false})
	if err != nil {
		return nil, id, err
	}
	var status orcarpc.GitStatusResult
	if json.Unmarshal(raw, &status) != nil || status.ReadError != "" {
		return nil, id, newCLIError("runtime_error", firstNonEmptyStr(status.ReadError, "Invalid Git status response"), nil)
	}
	opened, skipped := []map[string]any{}, []map[string]any{}
	edited := map[string]bool{}
	navigation := fileNavigation(p)
	for _, entry := range status.Entries {
		for _, kind := range []string{"edit", "diff"} {
			if mode != "both" && mode != kind {
				continue
			}
			row := map[string]any{"path": entry.Path, "mode": kind, "opened": false}
			params := map[string]any{"worktree": selector, "relativePath": entry.Path, "navigation": navigation}
			method := "files.open"
			if kind == "diff" {
				method = "files.openDiff"
				staged := entry.Area == "staged"
				params["staged"], row["staged"] = staged, staged
				if staged && entry.Status == "renamed" && entry.OldPath != "" {
					params["oldPath"] = entry.OldPath
				}
			}
			switch {
			case kind == "edit" && entry.Status == "deleted":
				row["reason"] = "deleted file has no edit target"
			case entry.ConflictStatus == "unresolved":
				row["reason"] = "unresolved conflict"
			case kind == "edit" && edited[entry.Path]:
				continue
			default:
				if kind == "edit" {
					edited[entry.Path] = true
				}
				response, _, callErr := tr.callFn(ctx, method, params)
				if callErr != nil {
					return nil, id, callErr
				}
				var result struct {
					Opened bool
					Kind   string
				}
				if json.Unmarshal(response, &result) != nil {
					return nil, id, newCLIError("runtime_error", "Invalid file open response", nil)
				}
				row["kind"] = result.Kind
				if result.Opened {
					row["opened"] = true
					opened = append(opened, row)
					navigation = "caller"
					continue
				}
				row["reason"] = result.Kind + " file"
			}
			row["skipped"] = true
			skipped = append(skipped, row)
		}
	}
	result, _ := json.Marshal(map[string]any{"worktree": selector, "mode": mode, "opened": opened, "skipped": skipped, "totalChanged": len(status.Entries)})
	return result, id, nil
}
