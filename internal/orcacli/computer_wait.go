package orcacli

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var computerDisabledTrait = regexp.MustCompile(`\((?:(?:selected|expanded|settable), )*disabled(?:, (?:selected|expanded|settable))*\)`)

func computerWaitMatch(result map[string]any, kind, value string) bool {
	needle := strings.ToLower(value)
	if kind == "window-title" {
		windows, _ := result["windows"].([]any)
		var matched []any
		for _, item := range windows {
			w, _ := item.(map[string]any)
			title, _ := w["title"].(string)
			if strings.Contains(strings.ToLower(title), needle) {
				matched = append(matched, item)
			}
		}
		result["windows"] = matched
		return len(matched) > 0
	}
	snapshot, _ := result["snapshot"].(map[string]any)
	tree, _ := snapshot["treeText"].(string)
	indexes, provided := snapshot["disabledElementIndexes"].([]any)
	disabled := map[int]bool{}
	for _, v := range indexes {
		if n, ok := v.(float64); ok {
			disabled[int(n)] = true
		}
	}
	lines := strings.Split(tree, "\n")
	var ancestors []int
	keep := map[int]bool{}
	matched := false
	for i, line := range lines {
		body := strings.TrimLeft(line, "\t")
		prefix, text, _ := strings.Cut(body, " ")
		index, err := strconv.Atoi(prefix)
		if err != nil {
			if len(ancestors) == 0 || keep[ancestors[len(ancestors)-1]] {
				keep[i] = true
			}
			continue
		}
		depth := len(line) - len(body)
		for len(ancestors) > 0 {
			prev := lines[ancestors[len(ancestors)-1]]
			if len(prev)-len(strings.TrimLeft(prev, "\t")) < depth {
				break
			}
			ancestors = ancestors[:len(ancestors)-1]
		}
		ancestors = append(ancestors, i)
		if !strings.Contains(strings.ToLower(text), needle) {
			continue
		}
		if kind == "enabled" && (disabled[index] || (!provided && computerDisabledTrait.MatchString(text))) {
			return false
		}
		matched = true
		for _, j := range ancestors {
			keep[j] = true
		}
	}
	if matched {
		var filtered []string
		for i, line := range lines {
			if keep[i] {
				filtered = append(filtered, line)
			}
		}
		snapshot["treeText"] = strings.Join(filtered, "\n")
	}
	return matched
}

func waitForComputer(ctx context.Context, tr *cliTransport, p map[string]any) (json.RawMessage, string, *CLIError) {
	invalid := func(message string) (json.RawMessage, string, *CLIError) {
		return nil, tr.runtimeID, newCLIError("invalid_argument", message, nil)
	}
	var kind, value string
	for _, field := range []string{"text", "enabled", "windowTitle"} {
		if v, ok := p[field].(string); ok && strings.TrimSpace(v) != "" {
			if kind != "" {
				return invalid("Pass only one wait condition.")
			}
			kind, value = field, v
		}
	}
	if kind == "" {
		return invalid("Pass --text, --enabled or --window-title.")
	}
	ms := 10000
	if v, ok := p["timeout"]; ok {
		n, err := strconv.Atoi(fmt.Sprint(v))
		if err != nil || n < 1 || n > 120000 {
			return invalid("--timeout must be between 1 and 120000 ms.")
		}
		ms = n
	}
	method := "computer.getAppState"
	query := map[string]any{"noScreenshot": true}
	for _, k := range []string{"app", "windowId", "windowIndex", "worktree", "server"} {
		if v, ok := p[k]; ok {
			query[k] = v
		}
	}
	if kind == "windowTitle" {
		kind = "window-title"
		if p["app"] == nil || p["app"] == "" || p["windowId"] != nil || p["windowIndex"] != nil {
			return invalid("--window-title requires --app and searches all windows.")
		}
		method = "computer.listWindows"
		query = map[string]any{"app": p["app"]}
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
	defer cancel()
	if kind == "enabled" {
		raw, id, err := tr.callFn(ctx, "computer.capabilities", map[string]any{})
		if err != nil {
			return nil, id, err
		}
		var caps struct {
			Supports struct{ Observation struct{ DisabledState bool } }
		}
		if json.Unmarshal(raw, &caps) != nil || !caps.Supports.Observation.DisabledState {
			return nil, id, newCLIError("unsupported_capability", "The provider cannot report disabled controls. Use --text instead.", nil)
		}
	}
	for ctx.Err() == nil {
		raw, id, err := tr.callFn(ctx, method, query)
		if err == nil {
			var result map[string]any
			if json.Unmarshal(raw, &result) != nil {
				return nil, id, newCLIError("runtime_error", "Invalid computer observation.", nil)
			}
			if computerWaitMatch(result, kind, value) {
				result["wait"] = map[string]any{"kind": kind, "value": value, "elapsedMs": time.Since(start).Milliseconds()}
				data, _ := json.Marshal(result)
				return data, id, nil
			}
		} else if ctx.Err() == nil && err.Code != "app_not_found" && err.Code != "window_not_found" && err.Code != "window_stale" {
			return nil, id, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
	if ctx.Err() == context.Canceled {
		return nil, tr.runtimeID, newCLIError("cancelled", "Wait cancelled.", nil)
	}
	return nil, tr.runtimeID, newCLIError("wait_timeout", fmt.Sprintf("Timed out after %d ms waiting for --%s %q.", ms, kind, value), nil)
}
