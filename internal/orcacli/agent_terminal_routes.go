package orcacli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func agentTerminalRoute(key string, parsed ParsedArgs, p map[string]any) (string, bool) {
	switch key {
	case "agent installed":
		if wt, ok := p["worktree"].(string); ok && wt != "" {
			p["worktreeId"] = strings.TrimPrefix(wt, "id:")
		}
		return "preflight.installedAgents", true
	case "agent models":
		if wt, ok := p["worktree"].(string); ok && wt != "" {
			p["worktreeId"] = strings.TrimPrefix(wt, "id:")
		}
		return "preflight.agentModels", true
	case "agent list":
		if wt, ok := p["worktree"].(string); ok {
			p["worktreeId"] = strings.TrimPrefix(wt, "id:")
			delete(p, "worktree")
		}
		return "agent.list", true
	case "agent show", "agent read", "agent send":
		if id, ok := p["id"].(string); ok {
			p["id"] = strings.TrimSpace(strings.TrimPrefix(id, "orca_session_id:"))
		}
		return "agent." + strings.TrimPrefix(key, "agent "), true
	case "agent wait":
		if seconds, err := intParam(p["timeout"]); err == nil && seconds > 0 {
			p["timeoutMs"] = seconds * 1000
		}
		return "agent.wait", true
	case "agent launch":
		return "agent.launch", true
	case "chat rename":
		if session, ok := p["session"].(string); ok {
			p["sessionId"] = copiedChatSessionID(session)
		} else if session := strings.TrimSpace(os.Getenv("ORCA_AGENT_SESSION_ID")); session != "" {
			p["sessionId"] = session
		}
		if name, ok := p["name"]; ok {
			p["title"] = name
			delete(p, "name")
		}
		return "agentSession.rename", true
	case "orchestration brief":
		return "orchestration.brief", true
	case "orchestration dispatch":
		return "orchestration.dispatch", true
	case "orchestration approve", "orchestration deny":
		p["decision"] = map[bool]string{true: "allow", false: "deny"}[key == "orchestration approve"]
		return "orchestration.approvalAnswer", true
	case "orchestration worker-keep-open", "orchestration worker-retain":
		return "orchestration.workerRetain", true
	case "orchestration coordinator-start":
		return "orchestration.run", true
	case "orchestration coordinator-stop":
		return "orchestration.runStop", true
	case "tab move":
		if tab, ok := p["tab"].(string); ok {
			p["tabId"] = copiedTabID(tab)
		}
		return "session.tabs.listAll", true
	case "terminal switch", "terminal focus":
		setTerminalHandle(p, parsed)
		p["navigation"] = "host"
		return "terminal.focus", true
	case "terminal list", "terminal create", "terminal split", "terminal send", "terminal read", "terminal wait", "terminal rename", "terminal set-pane-title", "terminal show":
		if key != "terminal list" && key != "terminal create" {
			setTerminalHandle(p, parsed)
		}
		if key == "terminal create" && parsed.BoolFlag("focus") {
			p["presentation"] = "focused"
			p["activate"] = true
		}
		if key == "terminal create" {
			if paneKey := strings.TrimSpace(os.Getenv("ORCA_PANE_KEY")); paneKey != "" {
				p["callerPaneKey"] = paneKey
			}
		}
		if key == "terminal send" {
			p["client"] = map[string]string{"id": "orca-cli", "type": "desktop"}
		}
		return map[string]string{
			"terminal list": "terminal.list", "terminal create": "terminal.create", "terminal split": "terminal.split",
			"terminal send": "terminal.send", "terminal read": "terminal.read", "terminal wait": "terminal.wait",
			"terminal rename": "terminal.rename", "terminal set-pane-title": "terminal.setPaneTitle", "terminal show": "terminal.show",
		}[key], true
	case "terminal close":
		if parsed.BoolFlag("all") {
			return "terminal.closeAll", true
		}
		delete(p, "worktree")
		setTerminalHandle(p, parsed)
		if parsed.BoolFlag("tab") {
			return "terminal.closeTab", true
		}
		return "terminal.close", true
	}
	return "", false
}

func setTerminalHandle(p map[string]any, parsed ParsedArgs) {
	if _, ok := p["terminal"]; ok {
		return
	}
	if id, ok := p["id"]; ok {
		p["terminal"] = id
		return
	}
	if h, ok := parsed.StringFlag("terminal"); ok && strings.TrimSpace(h) != "" {
		p["terminal"] = h
		return
	}
	if h := strings.TrimSpace(os.Getenv("ORCA_TERMINAL_HANDLE")); h != "" {
		p["terminal"] = h
	}
}

func copiedTabID(value string) string {
	if id, ok := copiedReferenceField(value, "orcaTabId"); ok {
		return id
	}
	return strings.TrimSpace(value)
}

func copiedReferenceField(value, field string) (string, bool) {
	for line := range strings.SplitSeq(value, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && strings.EqualFold(strings.TrimSpace(k), field) {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

func copiedChatSessionID(value string) string {
	if id, ok := copiedReferenceField(value, "orcaSessionId"); ok && id != "" {
		return strings.TrimPrefix(id, "orca_session_id:")
	}
	id := copiedTabID(value)
	for _, prefix := range [...]string{"structured-agent-session-", "agent-session:", "orca_session_id:"} {
		if session, ok := strings.CutPrefix(id, prefix); ok {
			return strings.TrimSpace(session)
		}
	}
	return id
}

func intParam(v any) (int, error) {
	switch x := v.(type) {
	case int:
		return x, nil
	case string:
		return strconv.Atoi(x)
	default:
		return 0, fmt.Errorf("not an integer")
	}
}

// runTabMove executes the same inventory, destination lookup and move sequence as the Orca CLI.
func runTabMove(ctx context.Context, tr *cliTransport, p map[string]any) (json.RawMessage, string, *CLIError) {
	tabID, _ := p["tabId"].(string)
	if strings.TrimSpace(tabID) == "" {
		return nil, "", newCLIError("invalid_argument", "Missing required --tab", nil)
	}
	raw, rtID, cErr := tr.callFn(ctx, "session.tabs.listAll", nil)
	if cErr != nil {
		return nil, rtID, cErr
	}
	var inventory struct {
		Snapshots []struct {
			Worktree  string `json:"worktree"`
			TabGroups []struct {
				TabOrder []string `json:"tabOrder"`
			} `json:"tabGroups"`
		} `json:"snapshots"`
	}
	_ = json.Unmarshal(raw, &inventory)
	var hostID, workspaceKey string
	for _, snap := range inventory.Snapshots {
		found := false
		for _, group := range snap.TabGroups {
			for _, id := range group.TabOrder {
				if id == tabID {
					found = true
				}
			}
		}
		if !found {
			continue
		}
		workspaceKey = snap.Worktree
		if i := strings.IndexByte(workspaceKey, '|'); i >= 0 {
			hostID, workspaceKey = workspaceKey[:i], workspaceKey[i+1:]
		} else {
			hostID = "local"
		}
		break
	}
	if workspaceKey == "" {
		return nil, rtID, newCLIError("tab_not_found", "Tab not found: "+tabID, nil)
	}
	target := "main"
	newWindow, _ := p["newWindow"].(bool)
	back, _ := p["back"].(bool)
	focus, _ := p["focus"].(bool)
	window, _ := p["window"].(string)
	if newWindow {
		params := map[string]any{"item": map[string]any{"kind": "tab", "hostId": hostID, "workspaceKey": workspaceKey, "tabId": tabID}, "target": "new-window", "cause": "agent"}
		if focus {
			params["cause"], params["select"] = "user", true
		}
		raw, rtID, cErr = tr.callFn(ctx, "window.claim", params)
	} else {
		listed, listID, err := tr.callFn(ctx, "window.list", map[string]any{})
		if err != nil {
			return nil, listID, err
		}
		var windows struct {
			Windows []struct {
				WindowKey string `json:"windowKey"`
				Title     string `json:"title"`
			} `json:"windows"`
			Owner map[string]string `json:"ownerByWorkspace"`
		}
		_ = json.Unmarshal(listed, &windows)
		if back {
			if owner := windows.Owner[hostID+"|"+workspaceKey]; owner != "" {
				target = owner
			}
		} else {
			target = resolveTabMoveWindow(windows.Windows, window)
		}
		if target == "" {
			return nil, listID, newCLIError("window_not_found", "Window not found: "+window, nil)
		}
		raw, rtID, cErr = tr.callFn(ctx, "window.moveTabs", map[string]any{"hostId": hostID, "workspaceKey": workspaceKey, "tabIds": []string{tabID}, "target": map[string]string{"windowKey": target}})
	}
	if cErr != nil {
		return nil, rtID, cErr
	}
	var result struct {
		OK        bool   `json:"ok"`
		WindowKey string `json:"windowKey"`
		Code      string `json:"code"`
		Message   string `json:"message"`
	}
	_ = json.Unmarshal(raw, &result)
	if !result.OK {
		return nil, rtID, newCLIError(firstNonEmptyStr(result.Code, "item_not_found"), firstNonEmptyStr(result.Message, "Could not move tab."), nil)
	}
	if result.WindowKey == "" {
		_ = json.Unmarshal(raw, &result.WindowKey)
	}
	if focus && !newWindow {
		_, _, cErr = tr.callFn(ctx, "window.focus", map[string]string{"windowKey": result.WindowKey})
		if cErr != nil {
			return nil, rtID, cErr
		}
	}
	out, _ := json.Marshal(map[string]string{"tabId": tabID, "windowKey": result.WindowKey})
	return out, rtID, nil
}

func resolveTabMoveWindow(windows []struct {
	WindowKey string `json:"windowKey"`
	Title     string `json:"title"`
}, selector string,
) string {
	selector = strings.TrimSpace(selector)
	for _, w := range windows {
		if w.WindowKey == selector {
			return w.WindowKey
		}
	}
	var matches []string
	for _, w := range windows {
		if strings.HasPrefix(w.WindowKey, selector) {
			matches = append(matches, w.WindowKey)
		}
	}
	if len(matches) == 1 {
		return matches[0]
	}
	if len(matches) > 1 {
		return ""
	}
	for _, w := range windows {
		if strings.EqualFold(w.Title, selector) {
			return w.WindowKey
		}
	}
	return ""
}
