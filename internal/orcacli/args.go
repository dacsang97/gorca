package orcacli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

const RepeatedFlagSeparator = "\x00"

type CommandSpec struct {
	Path               []string
	Aliases            [][]string
	ArgumentMode       string
	Destructive        bool
	Hidden             bool
	BrowserPageTarget  bool
	AllowedFlags       []string
	RepeatableFlags    []string
	BooleanFlags       []string
	ValueFlags         []string
	PositionalArgs     []string
	VariadicPositional bool
}

func (s CommandSpec) AllPaths() [][]string {
	out := make([][]string, 0, 1+len(s.Aliases))
	out = append(out, s.Path)
	out = append(out, s.Aliases...)
	return out
}

type FlagValue struct {
	IsBool bool
	Str    string
}

type ParsedArgs struct {
	CommandPath             []string
	Flags                   map[string]FlagValue
	AssignedFlags           map[string]bool
	PositionalFlagConflicts []string
}

func (p ParsedArgs) HasFlag(name string) bool {
	_, ok := p.Flags[name]
	return ok
}

func (p ParsedArgs) BoolFlag(name string) bool {
	v, ok := p.Flags[name]
	if !ok {
		return false
	}
	if v.IsBool {
		return true
	}
	s := strings.ToLower(strings.TrimSpace(v.Str))
	return s == "true" || s == "1" || s == "yes"
}

func (p ParsedArgs) StringFlag(name string) (string, bool) {
	v, ok := p.Flags[name]
	if !ok || v.IsBool {
		return "", false
	}
	return v.Str, true
}

func (p ParsedArgs) StringSliceFlag(name string) []string {
	s, ok := p.StringFlag(name)
	if !ok || s == "" {
		return nil
	}
	return strings.Split(s, RepeatedFlagSeparator)
}

var cliGlobalValueFlags = map[string]bool{
	"pairing-code": true,
	"environment":  true,
}

var cliGlobalFlags = []string{"help", "json", "pairing-code", "environment"}

var cliRepeatableStringFlags = map[string]bool{
	"label": true,
	"skill": true,
}

var cliBooleanFlags = map[string]bool{
	"accept-changed-state":      true,
	"activate":                  true,
	"agent-wait":                true,
	"all":                       true,
	"allow-failed-archive-hook": true,
	"allow-public":              true,
	"allow-system-shortcut":     true,
	"annotate":                  true,
	"attachments":               true,
	"check":                     true,
	"children":                  true,
	"comments":                  true,
	"compact":                   true,
	"connect":                   true,
	"current":                   true,
	"current-json":              true,
	"current-sqlite":            true,
	"debug":                     true,
	"delete-branch":             true,
	"delta":                     true,
	"dry-run":                   true,
	"enter":                     true,
	"focus":                     true,
	"grant-desktop-control":     true,
	"force":                     true,
	"fresh":                     true,
	"full":                      true,
	"full-tree":                 true,
	"help":                      true,
	"httpOnly":                  true,
	"if-changed":                true,
	"inject":                    true,
	"include-archived":          true,
	"include-remote":            true,
	"include-visual-layouts":    true,
	"index-status":              true,
	"interactive":               true,
	"interrupt":                 true,
	"join":                      true,
	"keep-open":                 true,
	"json":                      true,
	"latest-json":               true,
	"local":                     true,
	"messages":                  true,
	"me":                        true,
	"mobile":                    true,
	"mobile-pairing":            true,
	"no-pairing":                true,
	"screen":                    true,
	"parent-current":            true,
	"provision":                 true,
	"ready":                     true,
	"read":                      true,
	"recipe-json":               true,
	"refuse-public":             true,
	"reclaim-stale-lock":        true,
	"references":                true,
	"relations":                 true,
	"relay":                     true,
	"remove":                    true,
	"removed":                   true,
	"reinstall":                 true,
	"restore-window":            true,
	"return-preamble":           true,
	"rotate":                    true,
	"run-hooks":                 true,
	"run-setup":                 true,
	"secure":                    true,
	"show-profile":              true,
	"staged":                    true,
	"supervise":                 true,
	"switch":                    true,
	"tab":                       true,
	"takeover-legacy":           true,
	"tasks":                     true,
	"text-stdin":                true,
	"unread":                    true,
	"urls":                      true,
	"value-stdin":               true,
	"wait":                      true,
	"yes":                       true,
}

type CLIError struct {
	Code     string
	Message  string
	Data     any
	Response *orcarpc.Response
}

func (e *CLIError) Error() string {
	return e.Message
}

func newCLIError(code, msg string, data any) *CLIError {
	return &CLIError{Code: code, Message: msg, Data: data}
}

func allCommandPaths(specs []CommandSpec) [][]string {
	var out [][]string
	for _, s := range specs {
		out = append(out, s.AllPaths()...)
	}
	return out
}

func commandPathStartsAt(argv []string, tokenIndex int, path []string) bool {
	cursor := tokenIndex
	for _, part := range path {
		for cursor < len(argv) && strings.HasPrefix(argv[cursor], "--") {
			assignment := argv[cursor][2:]
			flag, _, hasEq := strings.Cut(assignment, "=")
			if hasEq || cliBooleanFlags[flag] {
				cursor++
			} else {
				cursor += 2
			}
		}
		if cursor >= len(argv) || argv[cursor] != part {
			return false
		}
		cursor++
	}
	return true
}

func findCliCommandIndex(argv []string, commandPaths [][]string) int {
	startsAt := func(idx int) bool {
		if idx >= len(argv) {
			return false
		}
		for _, p := range commandPaths {
			if commandPathStartsAt(argv, idx, p) {
				return true
			}
		}
		return false
	}
	for index := 0; index < len(argv); {
		token := argv[index]
		if !strings.HasPrefix(token, "--") {
			if startsAt(index) {
				return index
			}
			return -1
		}
		assignment := token[2:]
		flag, _, hasEq := strings.Cut(assignment, "=")
		var next string
		hasNext := index+1 < len(argv)
		if hasNext {
			next = argv[index+1]
		}
		takesNext := !hasEq &&
			!cliBooleanFlags[flag] &&
			hasNext &&
			!strings.HasPrefix(next, "--") &&
			!(startsAt(index+1) && !startsAt(index+2))
		if takesNext {
			index += 2
		} else {
			index++
		}
	}
	return -1
}

func specForPathPrefix(specs []CommandSpec, path []string) *CommandSpec {
	var best *CommandSpec
	bestLen := -1
	for i := range specs {
		for _, cand := range specs[i].AllPaths() {
			if len(cand) <= len(path) && slices.Equal(cand, path[:len(cand)]) && len(cand) > bestLen {
				best = &specs[i]
				bestLen = len(cand)
			}
		}
	}
	return best
}

func setFlagValue(flags map[string]FlagValue, name, val string, repeatable map[string]bool) {
	existing, exists := flags[name]
	if exists && existing.IsBool && repeatable[name] && !cliBooleanFlags[name] {
		return
	}
	if exists && !existing.IsBool && repeatable[name] {
		flags[name] = FlagValue{Str: existing.Str + RepeatedFlagSeparator + val}
		return
	}
	flags[name] = FlagValue{Str: val}
}

func ParseArgs(argv []string, specs []CommandSpec) ParsedArgs {
	paths := allCommandPaths(specs)
	cmdIdx := findCliCommandIndex(argv, paths)
	var cmdPath []string
	type entry struct {
		name string
		val  FlagValue
	}
	var entries []entry
	assignedFlags := make(map[string]bool)

	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if !strings.HasPrefix(tok, "--") {
			cmdPath = append(cmdPath, tok)
			continue
		}
		assign := tok[2:]
		if flag, val, hasEq := strings.Cut(assign, "="); hasEq {
			assignedFlags[flag] = true
			entries = append(entries, entry{name: flag, val: FlagValue{Str: val}})
			continue
		}
		flag := assign
		spec := specForPathPrefix(specs, cmdPath)
		isBool := false
		if spec != nil && slices.Contains(spec.ValueFlags, flag) {
			isBool = false
		} else if cliBooleanFlags[flag] || (spec != nil && slices.Contains(spec.BooleanFlags, flag)) {
			isBool = true
		}
		if isBool {
			entries = append(entries, entry{name: flag, val: FlagValue{IsBool: true}})
			continue
		}
		if len(cmdPath) == 0 && i+1 == cmdIdx {
			entries = append(entries, entry{name: flag, val: FlagValue{IsBool: true}})
			continue
		}
		if i+1 >= len(argv) || strings.HasPrefix(argv[i+1], "--") {
			entries = append(entries, entry{name: flag, val: FlagValue{IsBool: true}})
			continue
		}
		entries = append(entries, entry{name: flag, val: FlagValue{Str: argv[i+1]}})
		i++
	}

	repeatable := make(map[string]bool, len(cliRepeatableStringFlags)+4)
	for k := range cliRepeatableStringFlags {
		repeatable[k] = true
	}
	if spec := specForPathPrefix(specs, cmdPath); spec != nil {
		for _, r := range spec.RepeatableFlags {
			repeatable[r] = true
		}
	}
	flags := make(map[string]FlagValue, len(entries))
	for _, e := range entries {
		if !e.val.IsBool {
			setFlagValue(flags, e.name, e.val.Str, repeatable)
		} else {
			flags[e.name] = FlagValue{IsBool: true}
		}
	}
	return ParsedArgs{CommandPath: cmdPath, Flags: flags, AssignedFlags: assignedFlags}
}

func NormalizeCommandPositionals(specs []CommandSpec, parsed ParsedArgs) ParsedArgs {
	for _, spec := range specs {
		if len(spec.PositionalArgs) == 0 && len(spec.Aliases) == 0 {
			continue
		}
		for _, base := range spec.AllPaths() {
			posCount := len(parsed.CommandPath) - len(base)
			if posCount < 0 || (!spec.VariadicPositional && posCount > len(spec.PositionalArgs)) {
				continue
			}
			if !slices.Equal(parsed.CommandPath[:len(base)], base) {
				continue
			}
			flags := make(map[string]FlagValue, len(parsed.Flags)+posCount)
			for k, v := range parsed.Flags {
				flags[k] = v
			}
			values := parsed.CommandPath[len(base):]
			var conflicts []string
			rep := make(map[string]bool, len(spec.RepeatableFlags))
			for _, r := range spec.RepeatableFlags {
				rep[r] = true
			}
			for idx, val := range values {
				argIdx := min(idx, len(spec.PositionalArgs)-1)
				name := spec.PositionalArgs[argIdx]
				if _, exists := parsed.Flags[name]; exists {
					conflicts = append(conflicts, name)
				} else {
					setFlagValue(flags, name, val, rep)
				}
			}
			return ParsedArgs{
				CommandPath:             slices.Clone(spec.Path),
				Flags:                   flags,
				AssignedFlags:           parsed.AssignedFlags,
				PositionalFlagConflicts: conflicts,
			}
		}
	}
	return parsed
}

func ResolveHelpPath(parsed ParsedArgs) ([]string, bool) {
	if len(parsed.CommandPath) > 0 && parsed.CommandPath[0] == "help" {
		return parsed.CommandPath[1:], true
	}
	if parsed.HasFlag("help") {
		return parsed.CommandPath, true
	}
	return nil, false
}

func FindCommandSpec(specs []CommandSpec, cmdPath []string) *CommandSpec {
	for i := range specs {
		for _, cand := range specs[i].AllPaths() {
			if slices.Equal(cand, cmdPath) {
				return &specs[i]
			}
		}
	}
	return nil
}

func IsCommandGroup(specs []CommandSpec, cmdPath []string) bool {
	if len(cmdPath) == 0 {
		return false
	}
	for _, s := range specs {
		for _, cand := range s.AllPaths() {
			if len(cand) > len(cmdPath) && slices.Equal(cand[:len(cmdPath)], cmdPath) {
				return true
			}
		}
	}
	return false
}

func EffectiveAllowedFlags(spec CommandSpec) []string {
	if spec.ArgumentMode == "passthrough" {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	add := func(f string) {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	for _, f := range cliGlobalFlags {
		add(f)
	}
	for _, f := range spec.AllowedFlags {
		add(f)
	}
	if spec.BrowserPageTarget {
		add("page")
	}
	sort.Strings(out)
	return out
}

func InvokedCLICommandName() string {
	switch strings.TrimSuffix(filepath.Base(os.Getenv("GORCA_CLI_COMMAND")), ".exe") {
	case "gorca-dev":
		return "gorca-dev"
	case "gorca-ide":
		return "gorca-ide"
	default:
		return "gorca"
	}
}

var cliNumericFlags = map[string]bool{
	"x": true, "y": true, "cols": true, "rows": true, "port": true,
	"limit": true, "offset": true, "timeout-ms": true, "max-bytes": true, "scrollback-rows": true,
}

func ValidateCommandAndFlags(specs []CommandSpec, parsed ParsedArgs) *CLIError {
	spec := FindCommandSpec(specs, parsed.CommandPath)
	if spec == nil {
		joined := strings.Join(parsed.CommandPath, " ")
		if IsCommandGroup(specs, parsed.CommandPath) {
			cmd := InvokedCLICommandName()
			return newCLIError("invalid_argument", fmt.Sprintf("Missing subcommand for: %s %s", cmd, joined), map[string]any{
				"suggestions": []string{},
				"nextSteps":   []string{fmt.Sprintf("Run `%s %s --help` to list its commands.", cmd, joined)},
			})
		}
		return newCLIError("invalid_argument", fmt.Sprintf("Unknown command: %s", joined), map[string]any{
			"nextSteps": []string{fmt.Sprintf("Run `%s --help` to list available commands.", InvokedCLICommandName())},
		})
	}
	if spec.ArgumentMode == "passthrough" {
		return nil
	}
	if len(parsed.PositionalFlagConflicts) > 0 {
		prefixed := make([]string, len(parsed.PositionalFlagConflicts))
		for i, f := range parsed.PositionalFlagConflicts {
			prefixed[i] = "--" + f
		}
		return newCLIError("invalid_argument", fmt.Sprintf("Pass %s either positionally or as a flag, not both.", strings.Join(prefixed, ", ")), nil)
	}

	var nonblankFlags []string
	if spec.BrowserPageTarget && len(spec.Path) == 1 {
		switch spec.Path[0] {
		case "get":
			nonblankFlags = []string{"element", "selector"}
		case "snapshot":
			nonblankFlags = []string{"selector"}
		case "wait":
			nonblankFlags = []string{"selector", "text", "url", "load", "fn", "state"}
		}
	}
	if len(spec.Path) >= 2 && spec.Path[0] == "computer" {
		nonblankFlags = []string{"window-id", "window-index"}
	}
	switch strings.Join(spec.Path, " ") {
	case "agent launch":
		nonblankFlags = []string{"prompt"}
	case "orchestration worker-start":
		nonblankFlags = []string{"repo", "base-branch", "task", "deps", "run"}
	case "repo add", "project setup-create", "project setup-existing-folder", "project setup-update":
		nonblankFlags = []string{"kind"}
	case "mcp exec", "mcp env", "mcp connect":
		nonblankFlags = []string{"workspace"}
	case "worktree create":
		nonblankFlags = []string{"base-branch"}
	case "orchestration ask":
		nonblankFlags = []string{"question"}
	case "orchestration check":
		nonblankFlags = []string{"run", "ack", "types", "terminal"}
	case "calendar list", "calendar get":
		nonblankFlags = []string{"calendar"}
	case "bot item link":
		nonblankFlags = []string{"ref"}
	case "bot item add":
		nonblankFlags = []string{"link"}
	case "jira label add", "jira label set", "linear label add":
		nonblankFlags = []string{"label"}
	case "linear create":
		nonblankFlags = []string{"label", "estimate"}
	case "linear save-issue":
		nonblankFlags = []string{"estimate"}
	case "computer type-text":
		nonblankFlags = append(nonblankFlags, "element-index")
	case "orchestration send":
		nonblankFlags = []string{"item", "run", "thread-id", "file"}
	case "gmail draft":
		nonblankFlags = []string{"attach"}
	case "bot reply":
		nonblankFlags = []string{"choice"}
	case "skills install", "skills update":
		nonblankFlags = []string{"skill"}
	case "bot tools add":
		nonblankFlags = []string{"name"}
	case "bot tools connect":
		nonblankFlags = []string{"finish"}
	case "webhooks calls":
		nonblankFlags = []string{"call"}
	case "orchestration task-create":
		nonblankFlags = []string{"deps", "parent", "run"}
	case "orchestration task-list":
		nonblankFlags = []string{"run", "status"}
	case "orchestration task-update":
		nonblankFlags = []string{"id", "run"}
	case "calendar create", "calendar update":
		nonblankFlags = []string{"title", "start", "end", "duration", "tz"}
	}

	repeatable := make(map[string]bool, len(cliRepeatableStringFlags)+len(spec.RepeatableFlags))
	for k := range cliRepeatableStringFlags {
		repeatable[k] = true
	}
	for _, r := range spec.RepeatableFlags {
		repeatable[r] = true
	}
	flagsSorted := make([]string, 0, len(parsed.Flags))
	for f := range parsed.Flags {
		flagsSorted = append(flagsSorted, f)
	}
	sort.Strings(flagsSorted)
	for _, flag := range flagsSorted {
		val := parsed.Flags[flag]
		isGlobal := slices.Contains(cliGlobalFlags, flag)
		if cliGlobalValueFlags[flag] && (val.IsBool || val.Str == "") {
			return newCLIError("invalid_argument", fmt.Sprintf("Flag --%s requires a value.", flag), nil)
		}
		if !isGlobal && !slices.Contains(spec.AllowedFlags, flag) && !(flag == "page" && spec.BrowserPageTarget) {
			return newCLIError("invalid_argument", fmt.Sprintf("Unknown flag --%s for command: %s", flag, strings.Join(spec.Path, " ")), map[string]any{
				"allowedFlags": EffectiveAllowedFlags(*spec),
			})
		}
		// Upstream CLI parser: reject `--<bool-flag>=<value>` on non-global boolean flags.
		isSpecBool := slices.Contains(spec.BooleanFlags, flag) || (cliBooleanFlags[flag] && !slices.Contains(spec.ValueFlags, flag) && !cliGlobalValueFlags[flag])
		if !isGlobal && isSpecBool && parsed.AssignedFlags[flag] {
			return newCLIError("invalid_argument", fmt.Sprintf("--%s does not take a value.", flag), nil)
		}
		if slices.Contains(nonblankFlags, flag) {
			if val.IsBool || strings.TrimSpace(val.Str) == "" {
				return newCLIError("invalid_argument", "--"+flag+" must not be empty", nil)
			}
			if repeatable[flag] {
				for value := range strings.SplitSeq(val.Str, RepeatedFlagSeparator) {
					if strings.TrimSpace(value) == "" {
						return newCLIError("invalid_argument", "--"+flag+" must not be empty", nil)
					}
				}
			}
		}
		if cliNumericFlags[flag] && !val.IsBool && strings.TrimSpace(val.Str) == "" {
			return newCLIError("invalid_argument", fmt.Sprintf("Flag --%s requires a numeric value.", flag), nil)
		}
		if flag == "button" && len(spec.Path) == 2 && spec.Path[0] == "mouse" && spec.BrowserPageTarget {
			switch strings.ToLower(val.Str) {
			case "left", "middle", "right":
			default:
				return newCLIError("invalid_argument", "Flag --button must be left, middle, or right.", nil)
			}
		}
		if repeatable[flag] && !cliBooleanFlags[flag] && val.IsBool {
			return newCLIError("invalid_argument", fmt.Sprintf("Flag --%s requires a value.", flag), nil)
		}
	}
	return nil
}

func PrintHelp(w io.Writer, specs []CommandSpec, helpPath []string) int {
	cmdName := InvokedCLICommandName()
	if len(helpPath) == 0 {
		printGroupHelp(w, cmdName, specs, nil)
		return 0
	}
	if spec := FindCommandSpec(specs, helpPath); spec != nil {
		printCommandHelp(w, cmdName, *spec)
		return 0
	}
	if IsCommandGroup(specs, helpPath) {
		printGroupHelp(w, cmdName, specs, helpPath)
		return 0
	}
	fmt.Fprintf(w, "Unknown command: %s\nNext step: Run `%s --help` to list available commands.\n\n", strings.Join(helpPath, " "), cmdName)
	printGroupHelp(w, cmdName, specs, nil)
	return 1
}

func printCommandHelp(w io.Writer, cmdName string, spec CommandSpec) {
	full := cmdName + " " + strings.Join(spec.Path, " ")
	pos := ""
	for _, p := range spec.PositionalArgs {
		if spec.VariadicPositional {
			pos += fmt.Sprintf(" [<%s>...]", p)
		} else {
			pos += fmt.Sprintf(" [<%s>]", p)
		}
	}
	fmt.Fprintf(w, "%s\n\nUsage:\n  %s%s [options]\n", full, full, pos)
	allowed := EffectiveAllowedFlags(spec)
	if len(allowed) > 0 {
		fmt.Fprintln(w, "\nOptions:")
		for _, f := range allowed {
			if description := worktreeOptionHelp(spec.Path, f); description != "" {
				fmt.Fprintf(w, "  --%s %s\n", f, description)
			} else {
				fmt.Fprintf(w, "  --%s\n", f)
			}
		}
	}
}

func worktreeOptionHelp(path []string, flag string) string {
	if len(path) != 2 || path[0] != "worktree" {
		return ""
	}
	switch path[1] {
	case "create":
		switch flag {
		case "repo":
			return "<selector> Repository in which to create the worktree"
		case "name":
			return "<name> Name for the new worktree"
		case "branch":
			return "<branch> Branch name for the new worktree"
		case "base-branch":
			return "<ref> Git ref from which to create the branch"
		}
	case "rm":
		switch flag {
		case "worktree":
			return "<selector> Worktree to remove; current and active are refused"
		case "force":
			return "Remove even if the worktree contains local changes"
		case "delete-branch":
			return "Also attempt to delete the local branch, even if it is unmerged"
		}
	}
	return ""
}

func printGroupHelp(w io.Writer, cmdName string, specs []CommandSpec, groupPath []string) {
	header := cmdName
	if len(groupPath) > 0 {
		header += " " + strings.Join(groupPath, " ")
	}
	fmt.Fprintf(w, "%s\n\nUsage:\n  %s <command> [options]\n\nCommands:\n", header, header)
	seen := make(map[string]bool)
	var items []string
	allHidden := true
	for _, s := range specs {
		if len(s.Path) > len(groupPath) && slices.Equal(s.Path[:len(groupPath)], groupPath) {
			if !s.Hidden {
				allHidden = false
			}
		}
	}
	for _, s := range specs {
		if len(s.Path) <= len(groupPath) || !slices.Equal(s.Path[:len(groupPath)], groupPath) {
			continue
		}
		if s.Hidden && !allHidden {
			continue
		}
		next := s.Path[len(groupPath)]
		if !seen[next] {
			seen[next] = true
			items = append(items, next)
		}
	}
	sort.Strings(items)
	for _, item := range items {
		fmt.Fprintf(w, "  %s\n", item)
	}
}

func CLIExitCode(err *CLIError, cmdPath []string) int {
	if err == nil {
		return 0
	}
	if len(cmdPath) > 0 && cmdPath[0] == "plugin" {
		switch err.Code {
		case "plugin_invalid":
			return 2
		case "approval_required", "approval_stale":
			return 3
		}
	}
	return 1
}

func ReportCLIError(stdout, stderr io.Writer, err *CLIError, jsonOut bool, cmdPath []string, fullFlag bool) {
	if err == nil {
		return
	}
	conciseOrch := len(cmdPath) > 0 && cmdPath[0] == "orchestration" && !fullFlag
	code := err.Code
	if code == "" {
		code = "runtime_error"
	}
	var rawData json.RawMessage
	if err.Data != nil {
		if b, mErr := jsonMarshalNoEscape(err.Data); mErr == nil {
			rawData = b
		}
	}
	resp := orcarpc.Response{
		ID: "local",
		OK: false,
		Error: &orcarpc.RPCError{
			Code:    code,
			Message: err.Message,
			Data:    rawData,
		},
		Meta: &orcarpc.EnvelopeMeta{RuntimeID: ""},
	}
	if err.Response != nil && err.Response.Error != nil {
		resp = *err.Response
	}
	if jsonOut {
		if conciseOrch {
			b, _ := jsonMarshalNoEscape(map[string]any{"ok": false, "error": resp.Error})
			fmt.Fprintln(stdout, string(b))
			firstLine, _, _ := strings.Cut(resp.Error.Message, "\n")
			fmt.Fprintf(stderr, "error: %s: %s\n", resp.Error.Code, firstLine)
			return
		}
		if strings.Join(cmdPath, " ") == "plugin dev watch" {
			b, _ := jsonMarshalNoEscape(resp)
			fmt.Fprintln(stdout, string(b))
			return
		}
		b, _ := jsonMarshalIndentNoEscape(resp)
		fmt.Fprintln(stdout, string(b))
		return
	}
	formatted := formatTextError(code, err.Message, resp.Error.Data)
	if conciseOrch {
		first, rest, hasRest := strings.Cut(formatted, "\n")
		if hasRest && rest != "" {
			fmt.Fprintln(stdout, rest)
		}
		fmt.Fprintf(stderr, "error: %s: %s\n", code, first)
		return
	}
	fmt.Fprintln(stderr, formatted)
}

func formatTextError(code, msg string, data any) string {
	var nextSteps []string
	if m, ok := data.(map[string]any); ok {
		switch ns := m["nextSteps"].(type) {
		case []string:
			nextSteps = ns
		case []any:
			for _, x := range ns {
				if s, ok := x.(string); ok {
					nextSteps = append(nextSteps, s)
				}
			}
		}
	}
	if code == "runtime_unavailable" && len(nextSteps) == 0 {
		cmd := InvokedCLICommandName()
		return fmt.Sprintf("%s\nOrca isn't running right now. Your terminal session is still running. Check '%s status --json' and retry this command later. Run '%s open' only if the user asks.", msg, cmd, cmd)
	}
	if len(nextSteps) == 0 {
		return msg
	}
	var sb strings.Builder
	sb.WriteString(msg)
	for _, step := range nextSteps {
		sb.WriteString("\nNext step: ")
		sb.WriteString(step)
	}
	return sb.String()
}

func jsonMarshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func jsonMarshalIndentNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// CommandSpecs is the CLI's command table, for checks outside this package (the bot preamble's
// pin test names only commands this CLI has).
func CommandSpecs() []CommandSpec { return getCommandSpecs() }
