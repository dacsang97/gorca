package orcadserver

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

const ExtraAgentArgsMaxBytes = 4096

type AgentStartupShell string

const (
	StartupShellPosix      AgentStartupShell = "posix"
	StartupShellPowerShell AgentStartupShell = "powershell"
	StartupShellCmd        AgentStartupShell = "cmd"
)

var (
	knownAutomationAgents = map[string]string{
		"claude":      "Claude",
		"codex":       "Codex",
		"gemini":      "Gemini",
		"opencode":    "OpenCode",
		"copilot":     "Copilot",
		"cursor":      "Cursor",
		"aider":       "Aider",
		"amp":         "Amp",
		"omp":         "OMP",
		"pi":          "Pi",
		"antigravity": "Antigravity",
		"codebuddy":   "CodeBuddy",
		"grok":        "Grok",
	}

	piThinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh"}

	allowedPermissionModes = map[string]bool{
		"default":           true,
		"plan":              true,
		"acceptEdits":       true,
		"auto":              true,
		"full-access":       true,
		"bypassPermissions": true,
	}

	autonomousPermissionModes = map[string]bool{
		"auto":              true,
		"full-access":       true,
		"bypassPermissions": true,
	}
)

type extraAgentArgOption struct {
	kind          string // "model" | "effort" | "repeatable"
	aliases       []string
	valuePrefix   string
	values        []string
	separateValue bool
}

var extraAgentArgOptionsByAgent = map[string][]extraAgentArgOption{
	"antigravity": {
		{kind: "model", aliases: []string{"--model"}},
		{kind: "effort", aliases: []string{"--effort"}},
	},
	"claude": {
		{kind: "model", aliases: []string{"--model"}},
		{kind: "effort", aliases: []string{"--effort"}},
		{kind: "repeatable", aliases: []string{"--add-dir"}},
	},
	"codex": {
		{kind: "model", aliases: []string{"-m", "--model"}},
		{kind: "effort", aliases: []string{"-c", "--config"}, valuePrefix: "model_reasoning_effort="},
	},
	"codebuddy": {
		{kind: "model", aliases: []string{"--model"}},
		{kind: "effort", aliases: []string{"--effort"}},
	},
	"cursor": {
		{kind: "model", aliases: []string{"-m", "--model"}},
	},
	"grok": {
		{kind: "model", aliases: []string{"-m", "--model"}},
		{kind: "effort", aliases: []string{"--effort", "--reasoning-effort"}},
	},
	"omp": {
		{kind: "model", aliases: []string{"--model"}},
	},
	"pi": {
		{kind: "model", aliases: []string{"--model"}, separateValue: true},
		{kind: "effort", aliases: []string{"--thinking"}, values: piThinkingLevels, separateValue: true},
	},
}

// NormalizeAutomationAgentID normalizes aliases (such as "agy" -> "antigravity") and validates against known TUI agents.
func NormalizeAutomationAgentID(raw string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(raw))
	if id == "agy" {
		id = "antigravity"
	}
	if id == "" {
		return "", errors.New("Missing provider")
	}
	if _, ok := knownAutomationAgents[id]; !ok {
		return "", fmt.Errorf("Unknown provider: %s", raw)
	}
	return id, nil
}

// SupportsStructuredAutomationSurface reports whether an agent supports explicit `surface: "chat"` zero-PTY Structured Relay.
func SupportsStructuredAutomationSurface(agentID string) bool {
	norm, err := NormalizeAutomationAgentID(agentID)
	if err != nil {
		return false
	}
	return norm == "claude" || norm == "codex"
}

// NormalizeAutomationSurface defaults omitted surface to "terminal" (so Orca Mobile's Open agent shortcut works out of the box)
// while permitting explicit "chat" opt-in for Claude and Codex.
func NormalizeAutomationSurface(agentID, surface string) (string, error) {
	s := strings.TrimSpace(surface)
	if s == "" || s == "terminal" {
		return "terminal", nil
	}
	if s == "chat" {
		if !SupportsStructuredAutomationSurface(agentID) {
			return "", fmt.Errorf("Agent %q does not support chat surface automations; use terminal surface.", agentID)
		}
		return "chat", nil
	}
	return "", fmt.Errorf("Invalid automation surface %q: expected \"terminal\" or \"chat\".", surface)
}

func hasExtraAgentControlChar(s string) bool {
	for _, r := range s {
		if r <= 0x1f || (r >= 0x7f && r <= 0x9f) || r == 0x2028 || r == 0x2029 {
			return true
		}
	}
	return false
}

type commandTokenSpan struct {
	start             int
	end               int
	divergesFromShell bool
}

// TokenizePosixCommandTemplate tokenizes POSIX-style quoted arguments without performing variable/glob expansion,
// flagging shell metacharacters, command operators, subshells, and expansions via `divergesFromShell`.
func TokenizePosixCommandTemplate(template string) ([]string, []commandTokenSpan, error) {
	var tokens []string
	var spans []commandTokenSpan
	var cur strings.Builder
	inToken := false
	tokenStart := 0
	diverges := false
	var quote byte
	i := 0
	for i < len(template) {
		ch := template[i]
		if quote != 0 {
			if ch == '\\' && quote == '"' && i+1 < len(template) {
				next := template[i+1]
				if next != '$' && next != '`' && next != '"' && next != '\\' {
					diverges = true
				}
				cur.WriteByte(next)
				i += 2
				continue
			}
			if quote == '"' && (ch == '`' || (ch == '$' && i+1 < len(template) && (template[i+1] == '(' || template[i+1] == '{'))) {
				diverges = true
			}
			if ch == quote {
				quote = 0
				inToken = true
				i++
				continue
			}
			cur.WriteByte(ch)
			i++
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			if !inToken {
				tokenStart = i
			}
			inToken = true
			i++
			continue
		}
		if ch == '\\' && i+1 < len(template) {
			if template[i+1] == '\n' {
				diverges = true
			}
			cur.WriteByte(template[i+1])
			if !inToken {
				tokenStart = i
			}
			inToken = true
			i += 2
			continue
		}
		if unicode.IsSpace(rune(ch)) {
			if inToken {
				tokens = append(tokens, cur.String())
				spans = append(spans, commandTokenSpan{start: tokenStart, end: i, divergesFromShell: diverges})
				cur.Reset()
				inToken = false
				diverges = false
			}
			i++
			continue
		}
		if !inToken {
			tokenStart = i
		}
		if ch == '\\' && i+1 >= len(template) {
			diverges = true
		}
		if strings.ContainsRune(";&|<>`", rune(ch)) ||
			(ch == '#' && cur.Len() == 0) ||
			(ch == '$' && (i+1 >= len(template) || strings.ContainsRune("({'\"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_0123456789", rune(template[i+1])))) {
			diverges = true
		}
		cur.WriteByte(ch)
		inToken = true
		i++
	}
	if quote != 0 {
		return nil, nil, errors.New("Unclosed quote in command template.")
	}
	if inToken {
		tokens = append(tokens, cur.String())
		spans = append(spans, commandTokenSpan{start: tokenStart, end: len(template), divergesFromShell: diverges})
	}
	return tokens, spans, nil
}

type ParsedExtraAgentArgs struct {
	Tokens     []string
	Model      string
	Effort     string
	AddDirs    []string
	HasModel   bool
	HasEffort  bool
	Normalized string
}

func allowedOptionSummary(opts []extraAgentArgOption) string {
	var parts []string
	seen := make(map[string]bool)
	for _, o := range opts {
		var label string
		if o.valuePrefix != "" {
			label = o.aliases[0] + " " + o.valuePrefix + "…"
		} else {
			label = o.aliases[len(o.aliases)-1]
		}
		if !seen[label] {
			seen[label] = true
			parts = append(parts, label)
		}
	}
	return strings.Join(parts, ", ")
}

func matchExtraOption(tokens []string, opts []extraAgentArgOption) (*extraAgentArgOption, string, int, bool) {
	if len(tokens) == 0 {
		return nil, "", 0, false
	}
	tok := tokens[0]
	for i := range opts {
		opt := &opts[i]
		for _, alias := range opt.aliases {
			if tok == alias {
				if len(tokens) >= 2 && !strings.HasPrefix(tokens[1], "-") {
					return opt, tokens[1], 2, true
				}
				return opt, "", 1, true
			}
			if strings.HasPrefix(tok, alias+"=") {
				return opt, tok[len(alias)+1:], 1, true
			}
		}
	}
	return nil, "", 0, false
}

// ParseAndValidateExtraAgentArgs enforces Orca's strict flag allowlist (`--model`, `--effort`, `--thinking`, `--add-dir`),
// rejecting shell syntax, control characters, `--`, and any raw permission/config/MCP flags (e.g. `--dangerously-skip-permissions`).
func ParseAndValidateExtraAgentArgs(agentID, raw string, containRoot, forbiddenOrcadRoot string) (ParsedExtraAgentArgs, error) {
	normAgent, err := NormalizeAutomationAgentID(agentID)
	if err != nil {
		return ParsedExtraAgentArgs{}, err
	}
	if strings.TrimSpace(raw) == "" {
		return ParsedExtraAgentArgs{}, nil
	}
	opts, ok := extraAgentArgOptionsByAgent[normAgent]
	if !ok {
		return ParsedExtraAgentArgs{}, errors.New("Extra arguments aren't supported for this agent yet.")
	}
	if len(raw) > ExtraAgentArgsMaxBytes {
		return ParsedExtraAgentArgs{}, errors.New("Extra arguments must be 4 KB or less.")
	}
	if hasExtraAgentControlChar(raw) {
		return ParsedExtraAgentArgs{}, errors.New("Extra arguments cannot contain control characters or line breaks.")
	}
	text := strings.TrimSpace(raw)
	tokens, spans, err := TokenizePosixCommandTemplate(text)
	if err != nil {
		return ParsedExtraAgentArgs{}, fmt.Errorf("Extra arguments are invalid: %s", err.Error())
	}
	for _, sp := range spans {
		if sp.divergesFromShell {
			return ParsedExtraAgentArgs{}, fmt.Errorf("%s uses shell syntax that extra arguments don't allow.", text[sp.start:sp.end])
		}
	}

	label := knownAutomationAgents[normAgent]
	allowed := allowedOptionSummary(opts)
	var res ParsedExtraAgentArgs
	for idx := 0; idx < len(tokens); idx++ {
		tok := tokens[idx]
		if tok == "--" {
			return ParsedExtraAgentArgs{}, errors.New(`"--" isn't allowed in extra arguments.`)
		}
		if !strings.HasPrefix(tok, "-") {
			return ParsedExtraAgentArgs{}, fmt.Errorf("%q isn't an option. Extra arguments for %s accept only: %s.", tok, label, allowed)
		}
		optName := tok
		if eq := strings.IndexByte(tok, '='); eq > 0 {
			optName = tok[:eq]
		}
		window := tokens[idx:]
		if len(window) > 2 {
			window = window[:2]
		}
		opt, val, consumed, matched := matchExtraOption(window, opts)
		if !matched {
			return ParsedExtraAgentArgs{}, fmt.Errorf("%q isn't allowed in extra arguments for %s. Allowed: %s.", optName, label, allowed)
		}
		if val == "" {
			return ParsedExtraAgentArgs{}, fmt.Errorf("%q needs a value.", optName)
		}
		if len(opt.values) > 0 && !slices.Contains(opt.values, val) {
			return ParsedExtraAgentArgs{}, fmt.Errorf("Extra arguments are invalid: %s accepts %s", optName, strings.Join(opt.values, ", "))
		}
		if opt.valuePrefix != "" && (!strings.HasPrefix(val, opt.valuePrefix) || len(val) == len(opt.valuePrefix)) {
			return ParsedExtraAgentArgs{}, fmt.Errorf("%q isn't allowed. %s extra arguments accept only \"%s %s<level>\".", optName+" "+val, label, optName, opt.valuePrefix)
		}
		switch opt.kind {
		case "model":
			if res.HasModel {
				return ParsedExtraAgentArgs{}, errors.New("Extra arguments set the model more than once.")
			}
			res.HasModel = true
			res.Model = val
		case "effort":
			if res.HasEffort {
				return ParsedExtraAgentArgs{}, errors.New("Extra arguments set the effort more than once.")
			}
			res.HasEffort = true
			if opt.valuePrefix != "" {
				res.Effort = strings.TrimPrefix(val, opt.valuePrefix)
			} else {
				res.Effort = val
			}
		case "repeatable":
			if optName == "--add-dir" {
				if err := ValidateContainedAddDir(val, containRoot, forbiddenOrcadRoot); err != nil {
					return ParsedExtraAgentArgs{}, err
				}
				res.AddDirs = append(res.AddDirs, val)
			}
		}
		if opt.separateValue {
			res.Tokens = append(res.Tokens, optName, val)
		} else {
			res.Tokens = append(res.Tokens, tokens[idx:idx+consumed]...)
		}
		idx += consumed - 1
	}
	quoted := make([]string, len(res.Tokens))
	for i, t := range res.Tokens {
		quoted[i] = QuoteStartupArg(t, StartupShellPosix)
	}
	res.Normalized = strings.Join(quoted, " ")
	return res, nil
}

// ValidateContainedAddDir resolves `dirArg` relative to `containRoot` via `filepath.EvalSymlinks`
// and verifies strict containment inside `containRoot` while forbidding `/` and `orcad`'s private root.
func ValidateContainedAddDir(dirArg, containRoot, forbiddenOrcadRoot string) error {
	cleaned := strings.TrimSpace(dirArg)
	if cleaned == "" || strings.ContainsRune(cleaned, 0) {
		return errors.New("--add-dir requires a valid relative directory path inside the repository.")
	}
	// Reject Windows drive-relative paths (`C:foo` without `/` or `\`, including unquoted Windows paths
	// whose backslashes were consumed by POSIX command-template tokenization) and NTFS ADS / colon segments.
	hasWinDrivePrefix := len(cleaned) >= 2 && ((cleaned[0] >= 'A' && cleaned[0] <= 'Z') || (cleaned[0] >= 'a' && cleaned[0] <= 'z')) && cleaned[1] == ':'
	if hasWinDrivePrefix {
		if len(cleaned) < 3 || (cleaned[2] != '/' && cleaned[2] != '\\') {
			return fmt.Errorf("Invalid --add-dir path %q.", dirArg)
		}
		if strings.ContainsRune(cleaned[2:], ':') {
			return fmt.Errorf("Invalid --add-dir path %q.", dirArg)
		}
	} else if strings.ContainsRune(cleaned, ':') {
		return fmt.Errorf("Invalid --add-dir path %q.", dirArg)
	}
	candidate := cleaned
	if strings.TrimSpace(containRoot) == "" {
		return fmt.Errorf("--add-dir %q requires a resolved repository or workspace root.", dirArg)
	}
	if !filepath.IsAbs(candidate) && !hasWinDrivePrefix && !strings.HasPrefix(candidate, "/") && !strings.HasPrefix(candidate, `\`) {
		candidate = filepath.Join(containRoot, candidate)
	}
	absCand, err := filepath.Abs(candidate)
	if err != nil {
		return fmt.Errorf("Invalid --add-dir path %q.", dirArg)
	}
	if absCand == string(filepath.Separator) || (len(absCand) <= 3 && strings.HasSuffix(absCand, `:\`)) {
		return errors.New("--add-dir cannot reference the filesystem root.")
	}
	resolvedCand := resolveExistingAncestorsSymlinks(absCand)
	if forbiddenOrcadRoot != "" {
		resolvedOrcad := resolveExistingAncestorsSymlinks(forbiddenOrcadRoot)
		if isSameOrSubpath(resolvedOrcad, resolvedCand) || isSameOrSubpath(resolvedCand, resolvedOrcad) {
			return errors.New("--add-dir cannot reference orcad's private profile directory.")
		}
	}
	resolvedRoot := resolveExistingAncestorsSymlinks(containRoot)
	if !isSameOrSubpath(resolvedRoot, resolvedCand) {
		return fmt.Errorf("--add-dir %q escapes repository/workspace root.", dirArg)
	}
	return nil
}

func resolveExistingAncestorsSymlinks(p string) string {
	abs, err := filepath.Abs(p)
	if err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(real)
	}
	cur := filepath.Clean(p)
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append(tail, filepath.Base(cur))
		if realParent, err := filepath.EvalSymlinks(parent); err == nil {
			slices.Reverse(tail)
			parts := append([]string{realParent}, tail...)
			return filepath.Clean(filepath.Join(parts...))
		}
		cur = parent
	}
	return filepath.Clean(p)
}

func isSameOrSubpath(root, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// ValidateAutomationBaseBranch verifies `baseBranch` is non-flag-like (`!strings.HasPrefix("-", ...)`)
// and satisfies `git check-ref-format --branch`.
func ValidateAutomationBaseBranch(ctx context.Context, baseBranch string) (string, error) {
	trimmed := strings.TrimSpace(baseBranch)
	if trimmed == "" {
		return "", nil
	}
	if !isSafeGitRefOrArg(trimmed) || strings.ContainsAny(trimmed, " \t\r\n~^:?*[\\") || strings.Contains(trimmed, "..") || strings.HasSuffix(trimmed, ".lock") || strings.HasSuffix(trimmed, "/") || strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("Invalid base branch %q.", baseBranch)
	}
	if _, lookErr := exec.LookPath("git"); lookErr == nil {
		cCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cCtx, "git", "check-ref-format", "--branch", trimmed)
		orcad.HideConsoleWindow(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			_ = out
			return "", fmt.Errorf("Invalid base branch %q.", baseBranch)
		}
	}
	return trimmed, nil
}

// ApplyAndValidateLaunchSetup resolves and validates `surface`, `extraAgentArgs`, `launchSetupPatch`,
// `launchPreferences` (including the owner-only `principal == nil` gate on autonomous `permissionMode`),
// and `reuseSession` compatibility.
func ApplyAndValidateLaunchSetup(
	agentID string,
	principal *paired.Principal,
	current *Automation,
	inputSurface string,
	hasExtraArgs bool,
	inputExtraArgs string,
	patch *AutomationLaunchSetupPatch,
	directPrefs *AutomationLaunchPreferences,
	reuseSession bool,
	containRoot string,
	forbiddenOrcadRoot string,
) (AutomationLaunchSetup, error) {
	normAgent, err := NormalizeAutomationAgentID(agentID)
	if err != nil {
		return AutomationLaunchSetup{}, err
	}
	if patch != nil && hasExtraArgs {
		return AutomationLaunchSetup{}, errors.New("Save automation arguments through one launch setup change.")
	}

	var setup AutomationLaunchSetup
	var prevPermMode string
	if current != nil {
		prevAgent, _ := NormalizeAutomationAgentID(current.AgentID)
		if current.LaunchPreferences != nil {
			prevPermMode = current.LaunchPreferences.PermissionMode
		} else if current.LaunchSetup != nil && current.LaunchSetup.LaunchPreferences != nil {
			prevPermMode = current.LaunchSetup.LaunchPreferences.PermissionMode
		}
		if prevAgent == normAgent {
			setup.Surface = current.Surface
			setup.ExtraAgentArgs = current.ExtraAgentArgs
			if current.LaunchPreferences != nil {
				cp := *current.LaunchPreferences
				setup.LaunchPreferences = &cp
			}
			if current.AgentArgs != nil {
				aa := *current.AgentArgs
				setup.AgentArgs = &aa
			}
		} else {
			setup.Surface = current.Surface
		}
	}

	// Validate every argument string carried anywhere inside `patch` before applying!
	validateArgString := func(s string) error {
		if strings.TrimSpace(s) == "" {
			return nil
		}
		_, vErr := ParseAndValidateExtraAgentArgs(normAgent, s, containRoot, forbiddenOrcadRoot)
		return vErr
	}

	if patch != nil {
		if patch.Copy != nil {
			if err := validateArgString(patch.Copy.ExtraAgentArgs); err != nil {
				return AutomationLaunchSetup{}, err
			}
			if patch.Copy.AgentArgs != nil {
				if err := validateArgString(*patch.Copy.AgentArgs); err != nil {
					return AutomationLaunchSetup{}, err
				}
			}
			cp := *patch.Copy
			setup = cp
		}
		if patch.Surface != nil {
			setup.Surface = *patch.Surface
		}
		if patch.Arguments != nil {
			switch patch.Arguments.Kind {
			case "legacy-extras":
				if err := validateArgString(patch.Arguments.Value); err != nil {
					return AutomationLaunchSetup{}, err
				}
				setup.ExtraAgentArgs = strings.TrimSpace(patch.Arguments.Value)
			case "value":
				if err := validateArgString(patch.Arguments.Value); err != nil {
					return AutomationLaunchSetup{}, err
				}
				val := strings.TrimSpace(patch.Arguments.Value)
				setup.ExtraAgentArgs = ""
				if val == "" {
					setup.AgentArgs = nil
				} else {
					setup.AgentArgs = &val
				}
			case "empty":
				setup.ExtraAgentArgs = ""
				setup.AgentArgs = nil
			case "inherit":
				setup.ExtraAgentArgs = ""
				setup.AgentArgs = nil
			default:
				return AutomationLaunchSetup{}, fmt.Errorf("Invalid launchSetupPatch.arguments.kind %q.", patch.Arguments.Kind)
			}
		}
		if patch.Sources != nil {
			if patch.Sources.LegacyArguments != nil {
				if err := validateArgString(*patch.Sources.LegacyArguments); err != nil {
					return AutomationLaunchSetup{}, err
				}
				setup.ExtraAgentArgs = strings.TrimSpace(*patch.Sources.LegacyArguments)
			}
			if patch.Sources.Arguments != nil {
				switch patch.Sources.Arguments.Kind {
				case "value":
					if err := validateArgString(patch.Sources.Arguments.Value); err != nil {
						return AutomationLaunchSetup{}, err
					}
					val := strings.TrimSpace(patch.Sources.Arguments.Value)
					if val == "" {
						setup.AgentArgs = nil
					} else {
						setup.AgentArgs = &val
					}
				case "empty", "inherit":
					setup.AgentArgs = nil
				default:
					return AutomationLaunchSetup{}, fmt.Errorf("Invalid launchSetupPatch.sources.arguments.kind %q.", patch.Sources.Arguments.Kind)
				}
			}
			if patch.Sources.ExtraAgentArgs != nil {
				if err := validateArgString(*patch.Sources.ExtraAgentArgs); err != nil {
					return AutomationLaunchSetup{}, err
				}
				setup.ExtraAgentArgs = strings.TrimSpace(*patch.Sources.ExtraAgentArgs)
			}
			for _, retired := range patch.Sources.RetiredChoices {
				if setup.LaunchPreferences == nil {
					continue
				}
				switch {
				case retired == "model":
					setup.LaunchPreferences.Model = ""
				case retired == "permissionMode":
					setup.LaunchPreferences.PermissionMode = ""
				case strings.HasPrefix(retired, "options.") && setup.LaunchPreferences.Options != nil:
					delete(setup.LaunchPreferences.Options, strings.TrimPrefix(retired, "options."))
				}
			}
		}
		if patch.Choices != nil {
			setup.LaunchPreferences = mergeLaunchPreferences(setup.LaunchPreferences, patch.Choices)
		}
	}

	if directPrefs != nil {
		setup.LaunchPreferences = mergeLaunchPreferences(setup.LaunchPreferences, directPrefs)
	}

	if inputSurface != "" {
		setup.Surface = inputSurface
	}
	resolvedSurface, err := NormalizeAutomationSurface(normAgent, setup.Surface)
	if err != nil {
		return AutomationLaunchSetup{}, err
	}
	setup.Surface = resolvedSurface

	if hasExtraArgs {
		if err := validateArgString(inputExtraArgs); err != nil {
			return AutomationLaunchSetup{}, err
		}
		setup.ExtraAgentArgs = strings.TrimSpace(inputExtraArgs)
	} else if setup.ExtraAgentArgs != "" {
		if err := validateArgString(setup.ExtraAgentArgs); err != nil {
			return AutomationLaunchSetup{}, err
		}
	}
	if setup.AgentArgs != nil && strings.TrimSpace(*setup.AgentArgs) != "" {
		if err := validateArgString(*setup.AgentArgs); err != nil {
			return AutomationLaunchSetup{}, err
		}
	}

	// Enforce launchPreferences validation & Owner-only (`principal == nil`) autonomous permission gate!
	if setup.LaunchPreferences != nil {
		if m := strings.TrimSpace(setup.LaunchPreferences.Model); m != "" {
			if len(m) > 256 || hasExtraAgentControlChar(m) || strings.HasPrefix(m, "-") {
				return AutomationLaunchSetup{}, fmt.Errorf("Invalid launchPreferences.model %q.", m)
			}
			setup.LaunchPreferences.Model = m
		}
		for optKey, optVal := range setup.LaunchPreferences.Options {
			v := strings.TrimSpace(optVal)
			if optKey != "effort" || v == "" || len(v) > 128 || hasExtraAgentControlChar(v) || strings.HasPrefix(v, "-") {
				return AutomationLaunchSetup{}, fmt.Errorf("Invalid launchPreferences.options.%s %q.", optKey, optVal)
			}
			if normAgent == "pi" && !slices.Contains(piThinkingLevels, v) {
				return AutomationLaunchSetup{}, fmt.Errorf("Invalid pi thinking level %q.", v)
			}
			setup.LaunchPreferences.Options[optKey] = v
		}
		pm := strings.TrimSpace(setup.LaunchPreferences.PermissionMode)
		if pm == "default" {
			pm = ""
		}
		if pm != "" {
			if !allowedPermissionModes[pm] {
				return AutomationLaunchSetup{}, fmt.Errorf("Invalid launchPreferences.permissionMode %q.", pm)
			}
			if autonomousPermissionModes[pm] && principal != nil && pm != prevPermMode {
				return AutomationLaunchSetup{}, errors.New("Autonomous permission modes (auto / full-access / bypassPermissions) can only be configured from the local owner desktop or owner CLI.")
			}
		}
		setup.LaunchPreferences.PermissionMode = pm
		if setup.LaunchPreferences.Model == "" && setup.LaunchPreferences.PermissionMode == "" && len(setup.LaunchPreferences.Options) == 0 {
			setup.LaunchPreferences = nil
		}
	}

	hasCustomArgs := strings.TrimSpace(setup.ExtraAgentArgs) != "" ||
		(setup.AgentArgs != nil && strings.TrimSpace(*setup.AgentArgs) != "") ||
		setup.LaunchPreferences != nil
	if reuseSession && hasCustomArgs {
		return AutomationLaunchSetup{}, errors.New("Extra arguments and custom launch preferences require a fresh session for every run (--fresh-session).")
	}

	return setup, nil
}

func mergeLaunchPreferences(dst, src *AutomationLaunchPreferences) *AutomationLaunchPreferences {
	if src == nil {
		return dst
	}
	out := &AutomationLaunchPreferences{}
	if dst != nil {
		*out = *dst
		if dst.Options != nil {
			out.Options = make(map[string]string, len(dst.Options))
			for k, v := range dst.Options {
				out.Options[k] = v
			}
		}
	}
	if src.Model != "" {
		out.Model = strings.TrimSpace(src.Model)
	}
	if src.PermissionMode != "" {
		if src.PermissionMode == "default" {
			out.PermissionMode = ""
		} else {
			out.PermissionMode = strings.TrimSpace(src.PermissionMode)
		}
	}
	if len(src.Options) > 0 {
		if out.Options == nil {
			out.Options = make(map[string]string, len(src.Options))
		}
		for k, v := range src.Options {
			if strings.TrimSpace(v) == "" {
				delete(out.Options, k)
			} else {
				out.Options[k] = strings.TrimSpace(v)
			}
		}
	}
	return out
}

// QuoteStartupArg formats a single literal argv token for `shell` (`posix`/`fish`, `powershell`, or `cmd`)
// so metacharacters are never interpreted by `$SHELL -lc` / `powershell -Command` / `cmd /C`.
func QuoteStartupArg(value string, shell AgentStartupShell) string {
	switch shell {
	case StartupShellPowerShell:
		return quotePowerShellArg(value)
	case StartupShellCmd:
		return quoteCmdArg(value)
	default:
		return quotePortableUnixArg(value)
	}
}

func quotePortableUnixArg(value string) string {
	if value == "" {
		return "''"
	}
	var out strings.Builder
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			out.WriteByte('\'')
			out.WriteString(lit.String())
			out.WriteByte('\'')
			lit.Reset()
		}
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		switch ch {
		case '\'':
			flush()
			out.WriteString(`"'"`)
		case '\\':
			flush()
			out.WriteString(`"\\"`)
		default:
			lit.WriteByte(ch)
		}
	}
	flush()
	return out.String()
}

func quotePowerShellArg(value string) string {
	if strings.ContainsAny(value, "\r\n") {
		var b strings.Builder
		b.WriteByte('"')
		for _, r := range value {
			switch r {
			case '\r':
				b.WriteString("`r")
			case '\n':
				b.WriteString("`n")
			case '`', '$', '"', '\u201C', '\u201D', '\u201E':
				b.WriteByte('`')
				b.WriteRune(r)
			default:
				b.WriteRune(r)
			}
		}
		b.WriteByte('"')
		return b.String()
	}
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range value {
		switch r {
		case '\'', '\u2018', '\u2019', '\u201A', '\u201B':
			b.WriteRune(r)
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func quoteCmdArg(value string) string {
	if value == "" {
		return `""`
	}
	parts := strings.Split(value, "%")
	quotedParts := make([]string, len(parts))
	for i, part := range parts {
		if part == "" {
			continue
		}
		quotedParts[i] = `"` + escapeCmdDoubleQuoted(part) + `"`
	}
	return strings.Join(quotedParts, "^%")
}

func escapeCmdDoubleQuoted(part string) string {
	var b strings.Builder
	bs := 0
	for i := 0; i < len(part); i++ {
		ch := part[i]
		if ch == '\\' {
			bs++
			continue
		}
		if ch == '"' {
			for range bs * 2 {
				b.WriteByte('\\')
			}
			bs = 0
			b.WriteString(`""`)
			continue
		}
		for range bs {
			b.WriteByte('\\')
		}
		bs = 0
		b.WriteByte(ch)
	}
	for range bs * 2 {
		b.WriteByte('\\')
	}
	return b.String()
}
