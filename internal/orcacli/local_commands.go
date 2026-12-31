package orcacli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Resolve IANA zones on clients without system tzdata.

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
)

// runLocalSkillsCommand serves commands Orca handles in its own executable,
// before connecting to a runtime. Bundled skill guides stay version-matched to
// the binary; unsupported local plugin and MCP commands fail before host lookup.
func runLocalSkillsCommand(key string, parsed ParsedArgs, jsonOut bool, stdout io.Writer) (int, *CLIError, bool) {
	if code, err, handled := runLocalPluginCommand(key); handled {
		return code, err, true
	}
	if code, err, handled := runLocalMcpCommand(key); handled {
		return code, err, true
	}
	switch key {
	case "skills list":
		type topic struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		var topics []topic
		for _, g := range orcaskills.Guides() {
			topics = append(topics, topic{Name: g.Name, Description: g.Description})
		}
		if jsonOut {
			writeJSONLine(stdout, map[string]any{"topics": topics})
		} else {
			for _, t := range topics {
				fmt.Fprintf(stdout, "%s: %s\n", t.Name, t.Description)
			}
		}
		return 0, nil, true
	case "skills get", "skills show":
		return runSkillsGet(parsed, jsonOut, stdout)
	case "skills install", "skills update":
		return runSkillsInstall(parsed, jsonOut, stdout)
	}
	return 0, nil, false
}

func runSkillsGet(parsed ParsedArgs, jsonOut bool, stdout io.Writer) (int, *CLIError, bool) {
	full := parsed.HasFlag("full")
	listRefs := parsed.BoolFlag("references")
	ref, hasRef := parsed.StringFlag("reference")
	switch {
	case listRefs && full:
		return 1, newCLIError("invalid_argument", "Use either --references or --full, not both.", nil), true
	case listRefs && parsed.HasFlag("reference"):
		return 1, newCLIError("invalid_argument", "Use either --references or --reference, not both.", nil), true
	case full && parsed.HasFlag("reference"):
		return 1, newCLIError("invalid_argument", "Use either --full or --reference, not both.", nil), true
	case parsed.HasFlag("reference") && (!hasRef || strings.TrimSpace(ref) == ""):
		return 1, newCLIError("invalid_argument", "Missing required --reference", nil), true
	}
	topic, _ := parsed.StringFlag("topic")
	guide, err := orcaskills.Lookup(topic)
	if err != nil {
		return 1, skillsCLIError(err), true
	}
	if listRefs {
		names, err := guide.ReferenceNames()
		if err != nil {
			return 1, skillsCLIError(err), true
		}
		if jsonOut {
			writeJSONLine(stdout, map[string]any{"name": guide.Name, "references": names})
		} else {
			fmt.Fprintln(stdout, strings.Join(names, "\n"))
		}
		return 0, nil, true
	}
	if hasRef {
		r, err := guide.Reference(ref)
		if err != nil {
			return 1, skillsCLIError(err), true
		}
		if jsonOut {
			writeJSONLine(stdout, map[string]any{"name": guide.Name, "reference": r.Name, "markdown": r.Markdown})
		} else {
			fmt.Fprintln(stdout, strings.TrimRight(r.Markdown, "\n"))
		}
		return 0, nil, true
	}
	md := guide.Markdown
	if full {
		md = guide.Full()
	}
	if jsonOut {
		writeJSONLine(stdout, map[string]any{"name": guide.Name, "full": full, "markdown": md})
	} else {
		fmt.Fprintln(stdout, strings.TrimRight(md, "\n"))
	}
	return 0, nil, true
}

// runSkillsInstall installs GOrca's bundled skills into this computer's global
// agent skill folders. Only the Orchestrator pair ships with GOrca.
func runSkillsInstall(parsed ParsedArgs, jsonOut bool, stdout io.Writer) (int, *CLIError, bool) {
	for _, name := range parsed.StringSliceFlag("skill") {
		for _, n := range strings.Split(name, ",") {
			if n = strings.TrimSpace(n); n != "" && !contains(orcaskills.OrchestratorSkills, n) {
				return 1, newCLIError("invalid_argument", fmt.Sprintf("GOrca bundles only %s; %q is not available.", strings.Join(orcaskills.OrchestratorSkills, " and "), n), nil), true
			}
		}
	}
	if parsed.BoolFlag("local") {
		return 1, newCLIError("invalid_argument", "GOrca installs bundled skills globally; --local is not supported.", nil), true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return 1, newCLIError("runtime_error", err.Error(), nil), true
	}
	env := orcaskills.Env{Home: home, Getenv: os.Getenv}
	var st orcaskills.Status
	if parsed.BoolFlag("dry-run") {
		st = env.GetStatus(nil)
	} else if st, err = env.Install(nil); err != nil {
		return 1, newCLIError("skill_install_failed", err.Error(), st), true
	}
	if jsonOut {
		writeJSONLine(stdout, st)
		return 0, nil, true
	}
	for _, r := range st.Roots {
		state := "missing"
		if r.Installed {
			state = "installed"
		}
		fmt.Fprintf(stdout, "%s: %s (%s)\n", r.Path, state, strings.Join(st.Skills, ", "))
	}
	return 0, nil, true
}

func skillsCLIError(err error) *CLIError {
	if errors.Is(err, orcaskills.ErrInvalidArgument) {
		return newCLIError("invalid_argument", strings.TrimPrefix(err.Error(), orcaskills.ErrInvalidArgument.Error()+": "), nil)
	}
	return newCLIError("runtime_error", err.Error(), nil)
}

func writeJSONLine(w io.Writer, v any) {
	b, _ := jsonMarshalIndentNoEscape(v)
	fmt.Fprintln(w, string(b))
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// fileBackedFlags lists `--x-file` flags whose contents replace `--x`, so
// multiline specs and reports never pass through shell quoting.
var fileBackedFlags = map[string]string{
	"specFile":   "spec",
	"bodyFile":   "body",
	"noteFile":   "note",
	"promptFile": "prompt",
	// bot item add/set/comment/cancel
	"commentFile":     "comment",
	"textFile":        "text",
	"reasonFile":      "reason",
	"descriptionFile": "description",
	"doneMeansFile":   "doneMeans",
}

func inlineFileFlags(params map[string]any, cwd string) *CLIError {
	for fileKey, key := range fileBackedFlags {
		raw, ok := params[fileKey].(string)
		if !ok || strings.TrimSpace(raw) == "" {
			continue
		}
		if _, both := params[key]; both {
			return newCLIError("invalid_argument", fmt.Sprintf("Use either --%s or --%s, not both.", camelToKebab(key), camelToKebab(fileKey)), nil)
		}
		p := raw
		if !filepath.IsAbs(p) && cwd != "" {
			p = filepath.Join(cwd, p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return newCLIError("invalid_argument", fmt.Sprintf("Could not read --%s: %v", camelToKebab(fileKey), err), nil)
		}
		text := strings.TrimPrefix(string(b), "\ufeff")
		if strings.TrimSpace(text) == "" {
			return newCLIError("invalid_argument", fmt.Sprintf("--%s: %s is empty", camelToKebab(fileKey), raw), nil)
		}
		params[key] = text
		delete(params, fileKey)
	}
	return nil
}

func camelToKebab(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('-')
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func effectiveCWD(cwd string) string {
	if strings.TrimSpace(cwd) != "" {
		return cwd
	}
	wd, _ := os.Getwd()
	return wd
}

// resolveCurrentWorktreeParam turns `--worktree current|active` into the
// workspace enclosing this shell: the terminal's own workspace when the shell
// runs in a GOrca terminal, else the innermost workspace containing the cwd.
func resolveCurrentWorktreeParam(ctx context.Context, tr *cliTransport, key string, params map[string]any, cwd string) *CLIError {
	sel, _ := params["worktree"].(string)
	if sel != "current" && sel != "active" {
		return nil
	}
	if key == "worktree rm" {
		return newCLIError("invalid_argument", "worktree rm needs an explicit selector; `current` and `active` are refused.", nil)
	}
	if tr.isRemote {
		return newCLIError("invalid_argument", "`current` resolves on this machine's Orca; pass an explicit selector from that environment.", nil)
	}
	if id := strings.TrimSpace(os.Getenv("ORCA_WORKTREE_ID")); id != "" {
		params["worktree"] = "id:" + strings.TrimPrefix(id, "id:")
		return nil
	}
	selector, err := findEnclosingWorktree(ctx, tr, cwd, "--worktree")
	if err != nil {
		return err
	}
	params["worktree"] = selector
	return nil
}

// prepareRuntimeParams finishes the request parameters that depend on this
// shell: file-backed flags, the `current` workspace, and the caller's terminal,
// which orchestration uses to route replies and wake the right agent.
func prepareRuntimeParams(ctx context.Context, tr *cliTransport, key string, params map[string]any, cwd string) *CLIError {
	if key == "bot create" && params["on"] != nil {
		// Old hosts ignore `on`, producing an apparently valid *local* card.
		if tr.isRemote {
			return newCLIError("mailbox_is_local", "Use --on from the proposing bot's computer, without --environment.", nil)
		}
		status := tr.cachedStatus
		if status == nil {
			raw, _, err := tr.callFn(ctx, "status.get", nil)
			if err != nil {
				return err
			}
			status = &orcarpc.StatusResult{}
			if json.Unmarshal(raw, status) != nil {
				return newCLIError("invalid_runtime_response", "The runtime returned an invalid status response.", nil)
			}
		}
		if !contains(status.Capabilities, "bots.create-offer-destination.v1") {
			return newCLIError("incompatible_runtime", "Update the host running this chat before making an offer on another server.", nil)
		}
	}
	if err := inlineFileFlags(params, effectiveCWD(cwd)); err != nil {
		return err
	}
	if err := prepareConnectorParams(ctx, tr, key, params, effectiveCWD(cwd)); err != nil {
		return err
	}
	if err := preparePluginRouteParams(ctx, tr, key, params, cwd); err != nil {
		return err
	}
	if strings.HasPrefix(key, "automations ") {
		if err := prepareAutomationsRuntimeParams(ctx, tr, key, params, cwd); err != nil {
			return err
		}
		// Who asks, for a call that changes or runs an automation: a worker's terminal is told
		// apart from the owner's shell by its terminal token.
		switch key {
		case "automations create", "automations edit", "automations update", "automations remove", "automations run", "automations rerun", "automations cancel-run", "automations watch-pr":
			if tr == nil || !tr.isRemote {
				attachCallerTerminal(params)
			}
		}
		return nil
	}
	if err := checkServerPlacement(tr, key, params); err != nil {
		return err
	}
	if err := resolveCurrentWorktreeParam(ctx, tr, key, params, cwd); err != nil {
		return err
	}
	if (key == "file open" || key == "file diff") && !tr.isRemote {
		return prepareLocalFilePath(ctx, tr, params, effectiveCWD(cwd))
	}
	if (strings.HasPrefix(key, "orchestration ") || strings.HasPrefix(key, "bot ")) && !tr.isRemote {
		attachCallerTerminal(params)
		if wt := strings.TrimSpace(os.Getenv("ORCA_WORKTREE_ID")); wt != "" {
			params["callerWorktree"] = wt
		}
	}
	return nil
}

// checkServerPlacement keeps `--on <server>` and `--environment` apart. With --on this computer's
// Orca coordinates, so the worker reports here; a call sent to another Orca through --environment
// has no agent there to report to.
func checkServerPlacement(tr *cliTransport, key string, params map[string]any) *CLIError {
	switch key {
	case "orchestration worker-start", "orchestration send":
	default:
		return nil
	}
	on, _ := params["on"].(string)
	if tr != nil && tr.isRemote {
		return newCLIError("mailbox_is_local", "`"+key+"` runs on this computer's Orca, where your mail arrives. Leave out --environment and pass --on <server>. No effects were applied.", nil)
	}
	if strings.TrimSpace(on) == "" {
		return nil
	}
	if sel, _ := params["worktree"].(string); sel == "current" || sel == "active" {
		return newCLIError("invalid_argument", "`"+sel+"` is a workspace of this computer; with --on pass an exact selector from that server, or new-child or new-top-level with --repo. No effects were applied.", nil)
	}
	return nil
}

func attachCallerTerminal(params map[string]any) {
	if h := strings.TrimSpace(os.Getenv("ORCA_TERMINAL_HANDLE")); h != "" {
		params["callerTerminal"] = h
		if tok := strings.TrimSpace(os.Getenv("ORCA_TERMINAL_TOKEN")); tok != "" {
			params["callerTerminalToken"] = tok
		}
	}
}

func prepareLocalFilePath(ctx context.Context, tr *cliTransport, params map[string]any, cwd string) *CLIError {
	path, _ := params["path"].(string)
	first, _, _ := strings.Cut(filepath.ToSlash(path), "/")
	if first != "." && first != ".." {
		return nil
	}
	selector, _ := params["worktree"].(string)
	if selector == "" {
		return nil // The runtime reports the missing selector.
	}
	raw, _, rpcErr := tr.callFn(ctx, "worktree.show", map[string]any{"worktree": selector})
	if rpcErr != nil {
		return rpcErr
	}
	var result struct {
		Worktree orcarpc.WorktreeInfo `json:"worktree"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Worktree.Path == "" {
		return newCLIError("runtime_error", "The runtime did not return a workspace path.", nil)
	}
	root := result.Worktree.Path
	rel, err := filepath.Rel(root, filepath.Join(cwd, path))
	inside := func(rel string, err error) bool {
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	if !inside(rel, err) {
		// The workspace and the shell can spell the same root differently via symlinks.
		realRoot, rootErr := filepath.EvalSymlinks(root)
		realCWD, cwdErr := filepath.EvalSymlinks(cwd)
		if rootErr == nil && cwdErr == nil {
			rel, err = filepath.Rel(realRoot, filepath.Join(realCWD, path))
		}
	}
	if !inside(rel, err) || rel == "." {
		return newCLIError("invalid_argument", "File path must name a file inside the selected workspace.", nil)
	}
	params["path"] = filepath.ToSlash(rel)
	return nil
}

func resolveCurrentOrActiveSelector(ctx context.Context, tr *cliTransport, cwd string) (string, *CLIError) {
	if tr != nil && tr.isRemote {
		return "", newCLIError("invalid_argument", "`current` resolves on this machine's Orca; pass an explicit selector from that environment.", nil)
	}
	if id := strings.TrimSpace(os.Getenv("ORCA_WORKTREE_ID")); id != "" {
		return "id:" + strings.TrimPrefix(id, "id:"), nil
	}
	if tr == nil || tr.callFn == nil {
		return "", newCLIError("selector_not_found", "No active Orca workspace could be resolved.", nil)
	}
	return findEnclosingWorktree(ctx, tr, cwd, "--workspace or --repo")
}

func findEnclosingWorktree(ctx context.Context, tr *cliTransport, cwd, selectors string) (string, *CLIError) {
	raw, _, cErr := tr.callFn(ctx, "worktree.list", map[string]any{})
	if cErr != nil {
		return "", cErr
	}
	var listed struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	_ = json.Unmarshal(raw, &listed)
	dir := effectiveCWD(cwd)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	best := ""
	bestLen := -1
	for _, wt := range listed.Worktrees {
		root := wt.Path
		if real, err := filepath.EvalSymlinks(root); err == nil {
			root = real
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if len(root) > bestLen {
			best, bestLen = wt.ID, len(root)
		}
	}
	if best == "" {
		return "", newCLIError("selector_not_found", "No Orca workspace contains "+dir+". Pass an explicit "+selectors+" selector.", nil)
	}
	return "id:" + best, nil
}

func prepareAutomationsRuntimeParams(ctx context.Context, tr *cliTransport, key string, params map[string]any, cwd string) *CLIError {
	switch key {
	case "automations trigger-options":
		return nil
	case "automations watch-pr":
		return prepareWatchPRParams(ctx, tr, params)
	case "automations show", "automations remove", "automations run":
		id, _ := params["id"].(string)
		if strings.TrimSpace(id) == "" {
			return newCLIError("invalid_argument", "Missing required automation <id>.", nil)
		}
		return nil
	case "automations cancel-run", "automations rerun":
		id, _ := params["id"].(string)
		runID, _ := params["run"].(string)
		if strings.TrimSpace(id) == "" || strings.TrimSpace(runID) == "" {
			return newCLIError("invalid_argument", "Usage: "+InvokedCLICommandName()+" "+key+" <automation-id> --run <run-id>", nil)
		}
		params["automationId"] = strings.TrimSpace(id)
		params["runId"] = strings.TrimSpace(runID)
		delete(params, "id")
		delete(params, "run")
		return nil
	case "automations runs":
		if id, ok := params["id"].(string); ok && strings.TrimSpace(id) != "" {
			params["automationId"] = strings.TrimSpace(id)
			delete(params, "id")
		}
		return nil
	case "automations list":
		return nil
	}

	// Shared processing for `automations create` and `automations edit`
	isCreate := key == "automations create"
	if !isCreate {
		id, _ := params["id"].(string)
		if strings.TrimSpace(id) == "" {
			return newCLIError("invalid_argument", "Missing required automation <id>.", nil)
		}
	}

	// --on (repeatable): rules the runtime parses and checks; a bot's automation only.
	onSpecs := cliStringList(params["on"])
	delete(params, "on")
	if isCreate && strings.TrimSpace(stringValue(params["resultsTo"])) == "thread" && !slices.ContainsFunc(onSpecs, func(spec string) bool {
		spec = strings.TrimSpace(spec)
		return strings.HasPrefix(spec, "github.") || strings.HasPrefix(spec, "discord.")
	}) {
		return newCLIError("invalid_argument", "--results-to thread needs a GitHub or Discord event.", nil)
	}
	isBot, isWait, bErr := prepareBotAutomationFlags(ctx, tr, isCreate, params)
	if bErr != nil {
		return bErr
	}
	if len(onSpecs) > 0 {
		if isCreate && !isBot {
			return newCLIError("invalid_argument", "--on needs --bot: only a bot's automation starts on events.", nil)
		}
		for _, spec := range onSpecs {
			if strings.TrimSpace(spec) == "none" {
				if isCreate || len(onSpecs) != 1 {
					return newCLIError("invalid_argument", "Use --on none alone on edit to remove the saved events.", nil)
				}
				onSpecs = []string{}
				break
			}
		}
		params["on"] = onSpecs
	}

	// Enabled / Disabled boolean pair
	_, hasEnabled := params["enabled"]
	_, hasDisabled := params["disabled"]
	if hasEnabled && hasDisabled {
		return newCLIError("invalid_argument", "Use either --enabled or --disabled, not both.", nil)
	}
	if hasDisabled {
		params["enabled"] = false
		delete(params, "disabled")
	}

	// ReuseSession / FreshSession boolean pair
	_, hasReuse := params["reuseSession"]
	_, hasFresh := params["freshSession"]
	if hasReuse && hasFresh {
		return newCLIError("invalid_argument", "Use either --reuse-session or --fresh-session, not both.", nil)
	}
	if hasFresh {
		params["reuseSession"] = false
		delete(params, "freshSession")
	}

	// Provider / Agent normalization
	if prov, ok := params["provider"].(string); ok && strings.TrimSpace(prov) != "" {
		params["agentId"] = strings.TrimSpace(prov)
		delete(params, "provider")
	} else if ag, ok := params["agent"].(string); ok && strings.TrimSpace(ag) != "" && params["agentId"] == nil {
		params["agentId"] = strings.TrimSpace(ag)
		delete(params, "agent")
	}

	// LaunchPreferences synthesis from `--model`, `--effort`, `--permission-mode`
	launchPrefs := map[string]any{}
	if m, ok := params["model"].(string); ok && strings.TrimSpace(m) != "" {
		launchPrefs["model"] = strings.TrimSpace(m)
		delete(params, "model")
	}
	if eff, ok := params["effort"].(string); ok && strings.TrimSpace(eff) != "" {
		launchPrefs["options"] = map[string]string{"effort": strings.TrimSpace(eff)}
		delete(params, "effort")
	}
	if pm, ok := params["permissionMode"].(string); ok && strings.TrimSpace(pm) != "" {
		launchPrefs["permissionMode"] = strings.TrimSpace(pm)
		delete(params, "permissionMode")
	}
	if len(launchPrefs) > 0 {
		params["launchPreferences"] = launchPrefs
	}

	// WorkspaceMode normalization (`new-per-run` -> `new_per_run`)
	if wm, ok := params["workspaceMode"].(string); ok {
		switch wm {
		case "existing":
			params["workspaceMode"] = "existing"
		case "new-per-run", "new_per_run":
			params["workspaceMode"] = "new_per_run"
		default:
			return newCLIError("invalid_argument", "--workspace-mode must be existing or new-per-run", nil)
		}
	}

	// Setup flag (`--setup run|skip|inherit`)
	if setupVal, ok := params["setup"].(string); ok {
		switch setupVal {
		case "run", "skip", "inherit":
			params["setupDecision"] = setupVal
			delete(params, "setup")
		default:
			return newCLIError("invalid_argument", "--setup must be run or skip", nil)
		}
	}

	// Integer flags (`--missed-run-grace-minutes`, `--run-timeout-minutes`, `--keep-clean-workspaces`)
	for _, numKey := range []string{"missedRunGraceMinutes", "runTimeoutMinutes", "keepCleanWorkspaces"} {
		if rawStr, ok := params[numKey].(string); ok {
			iv, err := strconv.Atoi(strings.TrimSpace(rawStr))
			if err != nil {
				return newCLIError("invalid_argument", fmt.Sprintf("--%s requires an integer value.", camelToKebab(numKey)), nil)
			}
			params[numKey] = iv
		}
	}

	// Precheck (`--precheck`, `--precheck-timeout`)
	rawPC, hasPC := params["precheck"]
	rawPCT, hasPCT := params["precheckTimeout"]
	delete(params, "precheckTimeout")
	if hasPC || hasPCT {
		timeoutSec := 60
		if hasPCT {
			pctStr, _ := rawPCT.(string)
			iv, err := strconv.Atoi(strings.TrimSpace(pctStr))
			if err != nil || iv < 1 || iv > 600 {
				return newCLIError("invalid_argument", "--precheck-timeout must be an integer between 1 and 600 seconds.", nil)
			}
			timeoutSec = iv
		}
		if hasPC {
			pcStr, _ := rawPC.(string)
			if strings.TrimSpace(pcStr) == "" {
				if isCreate {
					return newCLIError("invalid_argument", "--precheck requires a non-empty command.", nil)
				}
				params["precheck"] = nil
			} else {
				params["precheck"] = map[string]any{
					"command":        strings.TrimSpace(pcStr),
					"timeoutSeconds": timeoutSec,
				}
			}
		} else if !isCreate && hasPCT {
			// Retime existing precheck on edit by fetching current automation first if transport is present.
			id, _ := params["id"].(string)
			if tr != nil && tr.callFn != nil && id != "" {
				rawShow, _, sErr := tr.callFn(ctx, "automation.show", map[string]any{"id": id})
				if sErr != nil {
					return sErr
				}
				var shown struct {
					Automation struct {
						Precheck *struct {
							Command string `json:"command"`
						} `json:"precheck"`
					} `json:"automation"`
				}
				if json.Unmarshal(rawShow, &shown) == nil && shown.Automation.Precheck != nil && shown.Automation.Precheck.Command != "" {
					params["precheck"] = map[string]any{
						"command":        shown.Automation.Precheck.Command,
						"timeoutSeconds": timeoutSec,
					}
				} else {
					return newCLIError("invalid_argument", "--precheck-timeout requires --precheck because this automation has no saved precheck.", nil)
				}
			}
		} else if isCreate && hasPCT {
			return newCLIError("invalid_argument", "--precheck-timeout requires --precheck.", nil)
		}
	}

	// Schedule / Trigger translation (`--trigger` / `--schedule`, `--time`, `--day`)
	trigStr, hasTrig := params["trigger"].(string)
	schedStr, hasSched := params["schedule"].(string)
	delete(params, "trigger")
	delete(params, "schedule")
	if hasTrig && hasSched && trigStr != "" && schedStr != "" {
		return newCLIError("invalid_argument", "Use either --trigger or --schedule, not both.", nil)
	}
	rawTrig := strings.TrimSpace(firstNonEmptyStr(trigStr, schedStr))
	_, hasTime := params["time"]
	_, hasDay := params["day"]
	timeStr, _ := params["time"].(string)
	dayStr, _ := params["day"].(string)
	delete(params, "time")
	delete(params, "day")

	if rawTrig == "" {
		if hasTime || hasDay {
			return newCLIError("invalid_argument", "--time and --day require --trigger or --schedule.", nil)
		}
		if isCreate && !isWait && len(onSpecs) == 0 {
			return newCLIError("invalid_argument", "Missing required flag --trigger <preset|cron|rrule>.", nil)
		}
	} else if !isCreate && rawTrig == "none" {
		if hasTime || hasDay {
			return newCLIError("invalid_argument", "--time and --day need a schedule.", nil)
		}
		// Orca's EVENT_ONLY_SCHEDULE, not a real daily midnight schedule.
		params["rrule"] = "FREQ=DAILY;BYHOUR=0;BYMINUTE=0"
		params["dtstart"] = int64(253370764800000)
	} else if isWait {
		return newCLIError("invalid_argument", "A wait (--once) runs at --by, or after 7 days without it; drop --trigger.", nil)
	} else {
		rrule, cErr := translateCLIScheduleTrigger(rawTrig, hasTime, timeStr, hasDay, dayStr)
		if cErr != nil {
			return cErr
		}
		params["rrule"] = rrule
		params["dtstart"] = time.Now().UnixMilli()
	}

	if _, hasTZ := params["timezone"]; hasTZ {
		params["timezoneExplicit"] = true
	}

	// Workspace / Repo target resolution
	if wsSel, ok := params["workspace"].(string); ok && (wsSel == "current" || wsSel == "active") {
		resolved, rErr := resolveCurrentOrActiveSelector(ctx, tr, cwd)
		if rErr != nil {
			return rErr
		}
		params["workspace"] = resolved
	}
	if projSel, ok := params["project"].(string); ok && strings.TrimSpace(projSel) != "" && params["repo"] == nil {
		params["repo"] = strings.TrimSpace(projSel)
		delete(params, "project")
	}

	if isCreate {
		name, _ := params["name"].(string)
		if strings.TrimSpace(name) == "" {
			return newCLIError("invalid_argument", "Missing required flag --name <name>.", nil)
		}
		prompt, _ := params["prompt"].(string)
		if strings.TrimSpace(prompt) == "" {
			return newCLIError("invalid_argument", "Missing required flag --prompt <text>.", nil)
		}
		ag, _ := params["agentId"].(string)
		if isBot {
			return nil // the bot brings its own agent and folder
		}
		if strings.TrimSpace(ag) == "" {
			return newCLIError("invalid_argument", "Missing required flag --provider <agent>.", nil)
		}
		// Only fall back to enclosing workspace / ORCA_WORKTREE_ID on create when NO explicit target flag was passed!
		hasExplicitTarget := params["repo"] != nil || params["workspace"] != nil || params["projectHostSetup"] != nil
		if !hasExplicitTarget && (tr == nil || !tr.isRemote) {
			if resolved, rErr := resolveCurrentOrActiveSelector(ctx, tr, cwd); rErr == nil && resolved != "" {
				if wm, _ := params["workspaceMode"].(string); wm == "new_per_run" {
					// Extract repoId from `id:<repoId>::<path>` so `--workspace-mode new-per-run` works cleanly from CWD.
					cleanID := strings.TrimPrefix(resolved, "id:")
					if repoID, _, hasSep := strings.Cut(cleanID, "::"); hasSep && repoID != "" {
						params["repo"] = "id:" + repoID
					} else {
						params["workspace"] = resolved
					}
				} else {
					params["workspace"] = resolved
				}
			}
		}
	} else {
		// Wrap edit fields into `{ id, updates }` matching Orca's `automation.update` wire contract!
		id, _ := params["id"].(string)
		updates := make(map[string]any, len(params))
		caller := map[string]any{}
		for k, v := range params {
			if k == "id" {
				continue
			}
			if k == "callerToolToken" || k == "callerInAgentSession" {
				caller[k] = v // who asks, not a change
				continue
			}
			updates[k] = v
		}
		clear(params)
		params["id"] = strings.TrimSpace(id)
		params["updates"] = updates
		for k, v := range caller {
			params[k] = v
		}
	}
	return nil
}

func translateCLIScheduleTrigger(raw string, hasTime bool, timeStr string, hasDay bool, dayStr string) (string, *CLIError) {
	if raw == "manual" || raw == "none" {
		return "", newCLIError("invalid_argument", "Choose a schedule or use --on with --bot. Only an edit can remove a schedule with --trigger none.", nil)
	}
	isPreset := raw == "hourly" || raw == "daily" || raw == "weekdays" || raw == "weekly"
	if !isPreset {
		if hasTime {
			return "", newCLIError("invalid_argument", "--time can only be used with preset automation triggers", nil)
		}
		if hasDay {
			return "", newCLIError("invalid_argument", "--day can only be used with the weekly automation preset", nil)
		}
		return raw, nil
	}
	if raw == "hourly" && hasTime {
		return "", newCLIError("invalid_argument", "--time cannot be used with the hourly automation preset; use a cron trigger such as \"30 * * * *\" to choose the minute", nil)
	}
	if raw != "weekly" && hasDay {
		return "", newCLIError("invalid_argument", "--day can only be used with the weekly automation preset", nil)
	}
	hour, minute := 9, 0
	if raw == "hourly" {
		hour, minute = 0, 0
	} else if hasTime {
		parts := strings.Split(strings.TrimSpace(timeStr), ":")
		if len(parts) != 2 || len(parts[1]) != 2 {
			return "", newCLIError("invalid_argument", "--time must use HH:MM format", nil)
		}
		h, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			return "", newCLIError("invalid_argument", "--time must be a valid 24-hour time", nil)
		}
		hour, minute = h, m
	}
	dayCodes := [...]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}
	dow := 1
	if raw == "weekly" && hasDay {
		d, err := strconv.Atoi(strings.TrimSpace(dayStr))
		if err != nil || d < 0 || d > 6 {
			return "", newCLIError("invalid_argument", "--day must be an integer from 0 to 6", nil)
		}
		dow = d
	}
	switch raw {
	case "hourly":
		return fmt.Sprintf("FREQ=HOURLY;BYMINUTE=%d", minute), nil
	case "daily":
		return fmt.Sprintf("FREQ=DAILY;BYHOUR=%d;BYMINUTE=%d", hour, minute), nil
	case "weekdays":
		return fmt.Sprintf("FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=%d;BYMINUTE=%d", hour, minute), nil
	case "weekly":
		return fmt.Sprintf("FREQ=WEEKLY;BYDAY=%s;BYHOUR=%d;BYMINUTE=%d", dayCodes[dow], hour, minute), nil
	default:
		return raw, nil
	}
}

// botAutomationNotWithFlags are a project automation's: a bot brings its own folder and session.
var botAutomationNotWithFlags = []struct{ key, flag string }{
	{"repo", "repo"},
	{"workspace", "workspace"},
	{"project", "project"},
	{"host", "host"},
	{"projectHostSetup", "project-host-setup"},
	{"sourceContext", "source-context"},
	{"workspaceMode", "workspace-mode"},
	{"baseBranch", "base-branch"},
	{"reuseSession", "reuse-session"},
	{"freshSession", "fresh-session"},
	{"setup", "setup"},
	{"surface", "surface"},
	{"keepCleanWorkspaces", "keep-clean-workspaces"},
	{"permissionMode", "permission-mode"},
}

func parseAutomationDeadline(raw, timezone string) (time.Time, *CLIError) {
	raw = strings.TrimSpace(raw)
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}

	loc := time.Local
	if timezone != "" {
		var err error
		loc, err = time.LoadLocation(timezone)
		if err != nil {
			return time.Time{}, newCLIError("invalid_argument", "--timezone must be a valid IANA time zone, such as America/New_York", nil)
		}
	}
	raw = strings.Replace(raw, " ", "T", 1)
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", time.DateOnly} {
		if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, newCLIError("invalid_argument", "--by must be an ISO date or date and time, such as 2026-11-06T17:00:00-05:00", nil)
}

// prepareBotAutomationFlags turns --bot, --once/--by, --runs-in, --results-to and --item into
// Orca's automation.create/update fields (bot, once, runsInDefault, item). isBot: the automation
// runs as a bot; isWait: it is a wait, which takes no schedule.
func prepareBotAutomationFlags(ctx context.Context, tr *cliTransport, isCreate bool, params map[string]any) (isBot, isWait bool, cErr *CLIError) {
	_, hasOnce := params["once"]
	byRaw, hasBy := params["by"].(string)
	_, hasRunsIn := params["runsIn"]
	_, hasResultsTo := params["resultsTo"]
	delete(params, "by")
	if hasBy && !hasOnce {
		return false, false, newCLIError("invalid_argument", "--by needs --once", nil)
	}
	var once map[string]any
	if hasOnce {
		once = map[string]any{}
		if hasBy {
			timezone, _ := params["timezone"].(string)
			t, err := parseAutomationDeadline(byRaw, timezone)
			if err != nil {
				return false, false, err
			}
			if !t.After(time.Now()) {
				return false, false, newCLIError("invalid_argument", "--by must be a time in the future", nil)
			}
			once["by"] = t.UnixMilli()
		}
	}
	delete(params, "once")
	sel, _ := params["bot"].(string)
	sel = strings.TrimSpace(sel)
	delete(params, "bot")
	if !isCreate {
		if sel != "" {
			return false, false, newCLIError("invalid_argument", "An automation's bot can't change; make a new automation for the other bot.", nil)
		}
		if !hasRunsIn && !hasResultsTo && once == nil && !hasBotAgentEdit(params) {
			return false, false, nil
		}
	} else if sel == "" {
		if hasRunsIn || hasResultsTo || once != nil || params["item"] != nil {
			return false, false, newCLIError("invalid_argument", "--runs-in, --results-to, --once and --item need --bot", nil)
		}
		return false, false, nil
	}
	target := map[string]any{}
	if !isCreate && (hasRunsIn || hasResultsTo || hasBotAgentEdit(params)) {
		var shown struct {
			Automation struct {
				Bot map[string]any `json:"bot"`
			} `json:"automation"`
		}
		if err := connectorCall(ctx, tr, "automation.show", map[string]any{"id": strings.TrimSpace(stringValue(params["id"]))}, &shown); err != nil {
			return false, false, err
		}
		target = shown.Automation.Bot
		if target == nil {
			if hasRunsIn || hasResultsTo || once != nil || params["agent"] == "bot" {
				return false, false, newCLIError("invalid_argument", "These flags apply only to a bot's automation.", nil)
			}
			return false, false, nil // project model and effort use launchPreferences
		}
	}
	for _, f := range botAutomationNotWithFlags {
		if _, ok := params[f.key]; ok {
			return false, false, newCLIError("invalid_argument", "--"+f.flag+" cannot be used with --bot", nil)
		}
	}
	if _, ok := params["provider"]; ok {
		return false, false, newCLIError("invalid_argument", "--provider cannot be used with --bot; use --agent instead.", nil)
	}
	if _, ok := params["extraAgentArgs"]; ok {
		return false, false, newCLIError("invalid_argument", "A bot's runs are chats and take no agent arguments.", nil)
	}
	if sel != "" {
		target["botId"] = sel
	}
	if hasRunsIn {
		raw, _ := params["runsIn"].(string)
		raw = strings.TrimSpace(raw)
		delete(target, "chat")
		switch {
		case raw == "new" || raw == "chat":
			target["runsIn"] = raw
		case strings.HasPrefix(raw, "chat:") && strings.TrimSpace(strings.TrimPrefix(raw, "chat:")) != "":
			target["runsIn"] = "chat"
			target["chat"] = map[string]any{"sessionId": strings.TrimSpace(strings.TrimPrefix(raw, "chat:"))}
		default:
			return false, false, newCLIError("invalid_argument", "--runs-in must be new, chat or chat:<id>", nil)
		}
	} else if isCreate {
		// A wait answers whoever asked, so it runs in a chat; the host moves one made from another of
		// the bot's chats to that chat.
		target["runsIn"] = map[bool]string{true: "chat", false: "new"}[once != nil]
		params["runsInDefault"] = true
	}
	delete(params, "runsIn")
	if hasResultsTo {
		raw, _ := params["resultsTo"].(string)
		switch raw = strings.TrimSpace(raw); {
		case raw == "chat" || raw == "none" || raw == "thread":
			target["resultsTo"] = raw
			if raw != "chat" {
				delete(target, "letBotReact")
			}
			if raw == "thread" && isCreate && !hasRunsIn {
				target["runsIn"] = "new"
				delete(params, "runsInDefault")
			}
		default:
			return false, false, newCLIError("invalid_argument", "--results-to must be chat, none or thread", nil)
		}
	} else if isCreate {
		target["resultsTo"] = "chat"
	}
	delete(params, "resultsTo")
	if target["resultsTo"] == "thread" && target["runsIn"] == "chat" {
		return false, false, newCLIError("invalid_argument", "Use --runs-in new for replies to the source conversation.", nil)
	}
	if isCreate || hasRunsIn || hasResultsTo || hasBotAgentEdit(params) {
		if err := prepareBotAgentSetup(ctx, tr, params, target); err != nil {
			return false, false, err
		}
		params["bot"] = target
	}
	if once != nil {
		params["once"] = once
	}
	return true, once != nil, nil
}

// cliStringList is a flag's values: one, or each of a repeated flag.
func cliStringList(v any) []string {
	var out []string
	switch v := v.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	case []string:
		for _, x := range v {
			if strings.TrimSpace(x) != "" {
				out = append(out, x)
			}
		}
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

var watchForText = regexp.MustCompile(`^(?:(\d+)h)?(?:(\d+)m)?$`)

// prepareWatchPRParams turns `automations watch-pr <owner/repo#n> --bot <you>` into
// automation.watchPr's fields; the runtime builds the wait it stands for.
func prepareWatchPRParams(ctx context.Context, tr *cliTransport, params map[string]any) *CLIError {
	pr, _ := params["pr"].(string)
	if strings.TrimSpace(pr) == "" {
		return newCLIError("invalid_argument", "watch-pr takes one pull request: owner/repo#123 or its link", nil)
	}
	if bot, _ := params["bot"].(string); strings.TrimSpace(bot) == "" {
		return newCLIError("invalid_argument", "watch-pr needs --bot <name>", nil)
	}
	if raw, ok := params["prompt"]; ok {
		prompt, _ := raw.(string)
		if strings.TrimSpace(prompt) == "" {
			return newCLIError("invalid_argument", "--prompt requires a non-empty value.", nil)
		}
	}
	byRaw, hasBy := params["by"].(string)
	forRaw, hasFor := params["for"].(string)
	delete(params, "for")
	if hasBy && hasFor {
		return newCLIError("invalid_argument", "Use --by or --for, not both", nil)
	}
	if hasBy {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(byRaw))
		if err != nil || !t.After(time.Now()) {
			return newCLIError("invalid_argument", "--by must be a future date and time, such as 2026-11-06T17:00:00-05:00", nil)
		}
		params["by"] = t.UnixMilli()
	}
	if hasFor {
		m := watchForText.FindStringSubmatch(strings.ToLower(strings.TrimSpace(forRaw)))
		h, mins := 0, 0
		if m != nil {
			h, _ = strconv.Atoi(m[1])
			mins, _ = strconv.Atoi(m[2])
		}
		ms := int64((h*60 + mins) * 60 * 1000)
		if m == nil || ms <= 0 || ms > (365*24*time.Hour).Milliseconds() {
			return newCLIError("invalid_argument", "--for takes a length like 45m, 2h or 1h30m", nil)
		}
		params["forMs"] = ms
	}
	if raw, ok := params["runsIn"].(string); ok {
		switch raw = strings.TrimSpace(raw); {
		case raw == "new" || raw == "chat":
		case strings.HasPrefix(raw, "chat:") && strings.TrimSpace(strings.TrimPrefix(raw, "chat:")) != "":
			params["runsIn"] = "chat"
			params["chat"] = map[string]any{"sessionId": strings.TrimSpace(strings.TrimPrefix(raw, "chat:"))}
		default:
			return newCLIError("invalid_argument", "--runs-in must be new, chat or chat:<id>", nil)
		}
	}
	if raw, ok := params["resultsTo"].(string); ok {
		switch raw {
		case "chat", "none":
		case "thread":
			if params["runsIn"] == "chat" {
				return newCLIError("invalid_argument", "Use --runs-in new for replies to the source conversation.", nil)
			}
			params["runsIn"] = "new"
		default:
			return newCLIError("invalid_argument", "--results-to must be chat, none or thread", nil)
		}
	}
	if hasBotAgentEdit(params) {
		target := map[string]any{"botId": params["bot"], "runsIn": params["runsIn"]}
		if err := prepareBotAgentSetup(ctx, tr, params, target); err != nil {
			return err
		}
		params["bot"] = target["botId"]
		if setup := target["agentSetup"]; setup != nil {
			params["agentSetup"] = setup
		}
	}
	return nil
}
