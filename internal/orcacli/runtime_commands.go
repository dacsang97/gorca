package orcacli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
)

func runtimeCommand(ctx context.Context, tr *cliTransport, key, method string, params any, cwd string, stdin io.Reader) (json.RawMessage, string, *CLIError) {
	p, _ := params.(map[string]any)
	if raw, id, err, handled := browserRuntimeCommand(ctx, tr, key, p, cwd, stdin); handled {
		return raw, id, err
	}
	invalid := func(msg string) (json.RawMessage, string, *CLIError) {
		return nil, tr.runtimeID, newCLIError("invalid_argument", msg, nil)
	}
	switch key {
	case "reference add", "reference remove":
		if !tr.isRemote && (p["worktree"] == nil || p["worktree"] == "") {
			sel, err := resolveCurrentOrActiveSelector(ctx, tr, cwd)
			if err != nil {
				return nil, tr.runtimeID, err
			}
			p["worktree"] = sel
		}
		return runReferenceMutation(ctx, tr, key, p)
	case "agent wait":
		requestID, _ := p["requestId"].(string)
		if strings.TrimSpace(requestID) == "" {
			return invalid("Missing request ID.")
		}
		seconds := 60
		if value, ok := p["timeout"]; ok {
			n, err := intParam(value)
			if err != nil || n < 1 || n > 600 {
				return invalid("--timeout must be between 1 and 600 seconds.")
			}
			seconds = n
		}
		return tr.callFn(ctx, method, map[string]any{"requestId": requestID, "timeoutMs": seconds * 1000})
	case "agent send":
		if p["retryRequest"] != nil {
			return nil, tr.runtimeID, newCLIError("unsupported_capability", "Replay is unavailable. No message was sent.", nil)
		}
		raw, id, err := tr.callFn(ctx, method, p)
		var reply struct{ Status, Code, Message string }
		if err == nil && json.Unmarshal(raw, &reply) == nil && reply.Status == "refused" {
			return nil, id, newCLIError(reply.Code, reply.Message, nil)
		}
		return raw, id, err
	case "computer wait":
		return waitForComputer(ctx, tr, p)
	case "tab move":
		return runTabMove(ctx, tr, p)
	case "open", "window focus":
		return focusWindow(ctx, tr, p)
	case "window list":
		return tr.callFn(ctx, method, nil)
	case "pair", "pair devices", "pair revoke":
		if tr.isRemote {
			return nil, tr.runtimeID, newCLIError("forbidden", "Run `"+InvokedCLICommandName()+" "+key+"` in a shell on the selected server to manage pairing there.", nil)
		}
		return tr.callFn(ctx, method, params)
	case "pair mobile":
		if tr.isRemote {
			return invalid("Pair a mobile device from the local desktop.")
		}
		raw, id, err := tr.callFn(ctx, method, p)
		var result struct{ Opened bool }
		if err == nil && (json.Unmarshal(raw, &result) != nil || !result.Opened) {
			return nil, id, newCLIError("window_not_found", "Open GOrca on this computer to display the mobile QR code.", nil)
		}
		return raw, id, err
	case "file open", "file diff", "file open-changed":
		if p["worktree"] == nil || p["worktree"] == "" {
			sel, err := resolveCurrentOrActiveSelector(ctx, tr, cwd)
			if err != nil {
				return nil, "", err
			}
			p["worktree"] = sel
			if key != "file open-changed" && !tr.isRemote {
				if err := prepareLocalFilePath(ctx, tr, p, effectiveCWD(cwd)); err != nil {
					return nil, "", err
				}
			}
		}
		if key == "file open-changed" {
			return openChangedFiles(ctx, tr, p)
		}
		if err := fileCommandParams(p); err != nil {
			return nil, "", err
		}
		raw, id, err := tr.callFn(ctx, method, p)
		if err == nil {
			var reply struct{ Opened bool }
			if json.Unmarshal(raw, &reply) != nil || !reply.Opened {
				return nil, id, newCLIError("file_not_opened", "The runtime declined to open this file.", nil)
			}
		}
		return raw, id, err
	case "speech openai-key set":
		if stdin == nil {
			return invalid("Pipe a speech API key to standard input.")
		}
		if f, ok := stdin.(*os.File); ok {
			if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
				return invalid("Pipe a speech API key to standard input.")
			}
		}
		data, err := io.ReadAll(io.LimitReader(stdin, 1027))
		secret := strings.TrimSpace(string(data))
		if err != nil || len(data) > 1026 || secret == "" || len(secret) > 1024 || strings.ContainsAny(secret, "\r\n\x00") {
			return invalid("Expected one API key of up to 1024 characters on standard input.")
		}
		params = map[string]string{"apiKey": secret}
	case "webhooks show", "webhooks calls", "webhooks check":
		if hook, _ := p["hookId"].(string); strings.TrimSpace(hook) == "" {
			return invalid("Missing required --hook")
		}
	case "auth login", "auth logout", "account list", "account select", "account rm", "account add":
		if tr.isRemote {
			return invalid("Run account commands on the host that owns the account.")
		}
		if key == "account rm" || key == "account select" {
			return changeAccount(ctx, tr, key, p)
		}
		if key == "account add" {
			return nil, tr.runtimeID, newCLIError("unsupported_capability", "Interactive provider login and account import are unavailable on this host.", nil)
		}
	}
	return tr.callFn(ctx, method, params)
}

func changeAccount(ctx context.Context, tr *cliTransport, key string, p map[string]any) (json.RawMessage, string, *CLIError) {
	provider, _ := p["agent"].(string)
	name, _ := p["account"].(string)
	name = strings.TrimSpace(name)
	if (provider != "claude" && provider != "codex") || name == "" {
		return nil, "", newCLIError("invalid_argument", "Specify --agent claude or codex and --account <id, email, label or system>.", nil)
	}
	op := "select"
	var accountID any
	if key == "account rm" {
		op = "remove"
		if name == "system" {
			return nil, "", newCLIError("invalid_argument", "Cannot remove system sign-in.", nil)
		}
	}
	if name != "system" {
		raw, id, err := tr.callFn(ctx, "accounts.list", map[string]any{"refreshUsage": false})
		if err != nil {
			return nil, id, err
		}
		var data map[string]json.RawMessage
		var providerData struct {
			Accounts []struct{ ID, Label, Email, Subject string }
		}
		if json.Unmarshal(raw, &data) != nil || json.Unmarshal(data[provider], &providerData) != nil {
			return nil, id, newCLIError("runtime_error", "Account inventory unavailable for "+provider, nil)
		}
		matches := 0
		for _, a := range providerData.Accounts {
			if a.ID == "" {
				continue
			}
			if a.ID == name {
				accountID = a.ID
				matches = 1
				break
			}
			if strings.EqualFold(a.Email, name) || strings.EqualFold(a.Label, name) || strings.EqualFold(a.Subject, name) {
				matches++
				accountID = a.ID
			}
		}
		if matches != 1 {
			return nil, id, newCLIError("invalid_argument", "Choose a unique saved account ID from account list.", nil)
		}
	}
	suffix := "Claude"
	if provider == "codex" {
		suffix = "Codex"
	}
	return tr.callFn(ctx, "accounts."+op+suffix, map[string]any{"accountId": accountID})
}

func triggerOptions(source string) (map[string]any, *CLIError) {
	events := map[string][]string{
		"slack":  {"mentioned", "message", "reaction"},
		"github": {"issue_opened", "pr_opened", "pr_pushed", "pr_merged", "comment", "review_comment", "review", "mentioned", "review_requested", "assigned", "ci_failed", "ci_passed", "ci_finished", "pr_conflicted", "pr_closed", "pr_ready", "labeled", "issue_closed", "deploy_finished", "security_alert", "workflow_finished"},
		"linear": {"assigned", "mentioned", "issue_created", "issue_moved"},
		"gmail":  {"new_email"}, "calendar": {"starting_soon"},
	}
	if source != "" && source != "webhook" && events[source] == nil {
		return nil, newCLIError("invalid_argument", "Unknown event source "+source, nil)
	}
	var guide []string
	for _, name := range []string{"slack", "github", "linear", "gmail", "calendar"} {
		if source != "" && source != name {
			delete(events, name)
			continue
		}
		guide = append(guide, name+": "+strings.Join(events[name], ", "))
	}
	return map[string]any{"events": events, "guide": strings.Join(guide, "\n")}, nil
}
