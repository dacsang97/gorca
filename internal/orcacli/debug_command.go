package orcacli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// `gorca debug` is GOrca's own command, so it is parsed here rather than from
// the command specs, which mirror Orca's CLI exactly.

const debugUsage = `Usage: gorca debug <command> [target] [options]

Read GOrca's logs and runtime state. Every command is read-only, and the
target must have Developer Mode on (Settings → Developer).

Commands:
  status                 Build, version, uptime, platform, profile and logs
  logs                   Log files with their sizes
  log                    Newest matching lines of one log
  rpc <method>           One read-only Orcad call

Target (default: the GOrca that started this terminal):
  --build prod|dev       This computer's packaged GOrca or its ns dev build
  --environment <name>   A saved remote server (gorca environment list)

log options:
  --name <log>           orcad (default), orcad.previous, desktop, desktop.previous
  --lines <n>            Most lines to return (default 200, at most 2000)
  --contains <text>      Keep lines containing this text (case-insensitive)
  --regex <re>           Keep lines matching this Go regular expression
  --since <age|time>     Keep lines since an age such as 15m or an RFC 3339 time
  --cursor <cursor>      Only lines written after an earlier read's cursor

rpc options:
  --params <json>        Method parameters as a JSON object

  --json                 Print the result as JSON
`

type debugArgs struct {
	command    string
	positional []string
	flags      map[string]string
	json       bool
	help       bool
}

var debugValueFlags = map[string]bool{
	"build": true, "environment": true, "name": true, "lines": true, "contains": true,
	"regex": true, "since": true, "cursor": true, "params": true,
}

func parseDebugArgs(argv []string) (debugArgs, *CLIError) {
	a := debugArgs{flags: map[string]string{}}
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		name, ok := strings.CutPrefix(arg, "--")
		if !ok || name == "" {
			if a.command == "" {
				a.command = arg
			} else {
				a.positional = append(a.positional, arg)
			}
			continue
		}
		name, value, hasValue := strings.Cut(name, "=")
		switch {
		case name == "json":
			a.json = true
		case name == "help":
			a.help = true
		case debugValueFlags[name]:
			if !hasValue {
				if i+1 >= len(argv) {
					return a, newCLIError("invalid_argument", "Missing value for --"+name, nil)
				}
				i++
				value = argv[i]
			}
			a.flags[name] = value
		default:
			return a, newCLIError("invalid_argument", "Unknown option --"+name+" for "+InvokedCLICommandName()+" debug", nil)
		}
	}
	return a, nil
}

// debugRequest turns parsed arguments into the gorca.debug.* call to make.
func debugRequest(a debugArgs) (string, map[string]any, *CLIError) {
	allowed := map[string][]string{
		"status": nil,
		"logs":   nil,
		"log":    {"name", "lines", "contains", "regex", "since", "cursor"},
		"rpc":    {"params"},
	}
	opts, known := allowed[a.command]
	if !known {
		return "", nil, newCLIError("invalid_argument", fmt.Sprintf("Unknown debug command %q. Run "+InvokedCLICommandName()+" debug --help.", a.command), nil)
	}
	for name := range a.flags {
		if name != "build" && name != "environment" && !slices.Contains(opts, name) {
			return "", nil, newCLIError("invalid_argument", "--"+name+" does not apply to "+InvokedCLICommandName()+" debug "+a.command, nil)
		}
	}
	if a.command != "rpc" && len(a.positional) > 0 {
		return "", nil, newCLIError("invalid_argument", "Unexpected argument "+a.positional[0], nil)
	}
	switch a.command {
	case "status":
		return "gorca.debug.status", map[string]any{}, nil
	case "logs":
		return "gorca.debug.listLogs", map[string]any{}, nil
	case "log":
		params := map[string]any{}
		for _, k := range []string{"name", "contains", "regex", "since", "cursor"} {
			if v, ok := a.flags[k]; ok {
				params[k] = v
			}
		}
		if raw, ok := a.flags["lines"]; ok {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				return "", nil, newCLIError("invalid_argument", "--lines must be a positive number", nil)
			}
			params["lines"] = n
		}
		return "gorca.debug.readLog", params, nil
	}
	if len(a.positional) != 1 {
		return "", nil, newCLIError("invalid_argument", InvokedCLICommandName()+" debug rpc takes one method. Run "+InvokedCLICommandName()+" debug rpc --help for the list.", nil)
	}
	params := map[string]any{"method": a.positional[0]}
	if raw, ok := a.flags["params"]; ok {
		var obj map[string]any
		if json.Unmarshal([]byte(raw), &obj) != nil {
			return "", nil, newCLIError("invalid_argument", "--params must be a JSON object", nil)
		}
		params["params"] = obj
	}
	return "gorca.debug.rpc", params, nil
}

func debugRPCHelp() string {
	methods := make([]string, 0, len(orcarpc.DebugRPCMethods))
	for m := range orcarpc.DebugRPCMethods {
		methods = append(methods, m)
	}
	slices.Sort(methods)
	var b strings.Builder
	b.WriteString("Usage: " + InvokedCLICommandName() + " debug rpc <method> [--params '<json object>'] [target] [--json]\n\nRead-only methods:\n")
	for _, m := range methods {
		fmt.Fprintf(&b, "  %-22s %s\n", m, orcarpc.DebugRPCMethods[m])
	}
	return b.String()
}

// debugProfile resolves --build to an Orcad profile on this computer.
func debugProfile(build string) (string, *CLIError) {
	var (
		dir string
		err error
	)
	switch strings.ToLower(strings.TrimSpace(build)) {
	case "prod", "production":
		dir, err = orcad.ProductionRuntimeProfile()
	case "dev", "development":
		dir, err = orcad.DevRuntimeProfile()
	default:
		return "", newCLIError("invalid_argument", "--build must be prod or dev", nil)
	}
	if err != nil {
		return "", newCLIError("runtime_error", err.Error(), nil)
	}
	return dir, nil
}

func runDebugCommand(ctx context.Context, argv []string, stdout, stderr io.Writer) int {
	a, pErr := parseDebugArgs(argv)
	cmdPath := []string{"debug"}
	if pErr != nil {
		ReportCLIError(stdout, stderr, pErr, a.json, cmdPath, false)
		return 1
	}
	if a.command == "rpc" && a.help {
		fmt.Fprint(stdout, debugRPCHelp())
		return 0
	}
	if a.command == "" || a.command == "help" || a.help {
		fmt.Fprint(stdout, strings.ReplaceAll(debugUsage, "gorca ", InvokedCLICommandName()+" "))
		return 0
	}
	method, params, rErr := debugRequest(a)
	if rErr != nil {
		ReportCLIError(stdout, stderr, rErr, a.json, cmdPath, false)
		return 1
	}
	build, hasBuild := a.flags["build"]
	env, hasEnv := a.flags["environment"]
	if hasBuild && hasEnv {
		cliErr := newCLIError("invalid_argument", "Use either --build or --environment, not both.", nil)
		ReportCLIError(stdout, stderr, cliErr, a.json, cmdPath, false)
		return 1
	}
	var (
		userDataPath string
		cErr         *CLIError
		ignoreRemote bool
	)
	if hasBuild {
		userDataPath, cErr = debugProfile(build)
		ignoreRemote = true
	} else {
		var err error
		if userDataPath, err = resolveUserDataPath(); err != nil {
			cErr = newCLIError("runtime_error", err.Error(), nil)
		}
	}
	if cErr != nil {
		ReportCLIError(stdout, stderr, cErr, a.json, cmdPath, false)
		return 1
	}
	parsed := ParsedArgs{Flags: map[string]FlagValue{}}
	if hasEnv {
		parsed.Flags["environment"] = FlagValue{Str: env}
	}
	tr, cErr := openCLITransport(ctx, userDataPath, parsed, ignoreRemote)
	if cErr != nil {
		ReportCLIError(stdout, stderr, cErr, a.json, cmdPath, false)
		return 1
	}
	defer tr.close()
	raw, rtID, callErr := tr.callFn(ctx, method, params)
	if callErr != nil {
		if callErr.Code == "method_not_found" {
			callErr = newCLIError("debug_unsupported", "This GOrca runtime does not support "+InvokedCLICommandName()+" debug. Update its runtime helpers, then try again.", nil)
		}
		ReportCLIError(stdout, stderr, callErr, a.json, cmdPath, false)
		return 1
	}
	if a.json {
		writeCLISuccess(stdout, "debug", rtID, raw, true)
		return 0
	}
	writeDebugText(stdout, method, raw)
	return 0
}

// writeDebugText prints log text and RPC results as they are, and other
// results as indented JSON.
func writeDebugText(stdout io.Writer, method string, raw json.RawMessage) {
	var res struct {
		Text      string `json:"text"`
		Result    string `json:"result"`
		Truncated bool   `json:"truncated"`
	}
	_ = json.Unmarshal(raw, &res)
	switch {
	case method == "gorca.debug.readLog" && res.Text != "":
		fmt.Fprint(stdout, res.Text)
	case method == "gorca.debug.rpc" && res.Result != "":
		fmt.Fprintln(stdout, res.Result)
		if res.Truncated {
			fmt.Fprintln(stdout, "…(truncated at 256 KiB)")
		}
	default:
		b, _ := jsonMarshalIndentNoEscape(raw)
		fmt.Fprintln(stdout, string(b))
	}
}
