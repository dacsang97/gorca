package orcacli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
)

// runLocalSkillsCommand serves the skill commands Orca answers from its own
// executable, so a guide always matches the binary that runs the next command.
// It reports handled=false for commands that need the runtime.
func runLocalSkillsCommand(key string, parsed ParsedArgs, jsonOut bool, stdout io.Writer) (int, *CLIError, bool) {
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
		params[key] = string(b)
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
	raw, _, cErr := tr.callFn(ctx, "worktree.list", map[string]any{})
	if cErr != nil {
		return cErr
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
		return newCLIError("selector_not_found", "No Orca workspace contains "+dir+". Pass an explicit --worktree selector.", nil)
	}
	params["worktree"] = "id:" + best
	return nil
}

// prepareRuntimeParams finishes the request parameters that depend on this
// shell: file-backed flags, the `current` workspace, and the caller's terminal,
// which orchestration uses to route replies and wake the right agent.
func prepareRuntimeParams(ctx context.Context, tr *cliTransport, key string, params map[string]any, cwd string) *CLIError {
	if err := inlineFileFlags(params, effectiveCWD(cwd)); err != nil {
		return err
	}
	if err := resolveCurrentWorktreeParam(ctx, tr, key, params, cwd); err != nil {
		return err
	}
	if strings.HasPrefix(key, "orchestration ") && !tr.isRemote {
		if h := strings.TrimSpace(os.Getenv("ORCA_TERMINAL_HANDLE")); h != "" {
			params["callerTerminal"] = h
		}
		if wt := strings.TrimSpace(os.Getenv("ORCA_WORKTREE_ID")); wt != "" {
			params["callerWorktree"] = wt
		}
	}
	return nil
}
