package orcacli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// ShouldRunAsCLI returns true when an executable was invoked as the `orca` / `orca-dev` / `orca-ide` CLI
// or explicitly via `ORCA_CLI_MULTICALL=1`.
func ShouldRunAsCLI(exePath string) bool {
	if os.Getenv("GORCA_CLI_MULTICALL") == "1" || os.Getenv("ORCA_CLI_MULTICALL") == "1" {
		return true
	}
	base := strings.ToLower(filepath.Base(exePath))
	base = strings.TrimSuffix(base, ".exe")
	return base == "gorca" || base == "gorca-dev" || base == "gorca-ide" || base == "orca" || base == "orca-dev" || base == "orca-ide"
}

const cliOneShotConnectTimeout = 6 * time.Second

// DevMain selects the isolated development profile.
func DevMain() int {
	_ = os.Setenv("GORCA_CLI_COMMAND", "gorca-dev")
	return Main()
}

func Main() int {
	for _, suffix := range []string{"CLI_CWD", "ENVIRONMENT", "PAIRING_CODE", "REMOTE_PAIRING", "RUNTIME_SOURCE_ID", "RUNTIME_SOURCE_PROFILE_PATH", "RUNTIME_SOURCE_INCARNATION", "TERMINAL_HANDLE", "WORKTREE_ID", "PANE_KEY", "AGENT_SESSION_ID", "AGENT_SESSION_TOOL_TOKEN"} {
		if value, ok := os.LookupEnv("GORCA_" + suffix); ok {
			_ = os.Setenv("ORCA_"+suffix, value)
		}
	}
	argv := os.Args[1:]
	if len(argv) >= 2 && (argv[0] == "--gorca-agent-hook" || argv[0] == "-gorca-agent-hook") {
		return agenthooks.RunCLIHelper(argv[1], os.Stdin, os.Stdout)
	}
	if len(argv) == 1 {
		switch argv[0] {
		case "--version", "-v":
			fmt.Fprintln(os.Stdout, PinnedCLIVersion)
			return 0
		case "--orca-administrator-status":
			fmt.Fprintln(os.Stdout, currentProcessAdminStatus())
			return 0
		}
	}
	if runtime.GOOS == "windows" {
		applySiblingLauncherConfig()
	}
	cwd := strings.TrimSpace(os.Getenv("ORCA_CLI_CWD"))
	return Run(context.Background(), argv, cwd, os.Stdin, os.Stdout, os.Stderr)
}

func applySiblingLauncherConfig() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cfgPath := filepath.Join(filepath.Dir(exe), "gorca-launcher.cfg")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if val, ok := strings.CutPrefix(line, "user-data="); ok && strings.TrimSpace(val) != "" {
			key := "GORCA_PROFILE"
			if strings.EqualFold(filepath.Base(exe), "gorca-dev.exe") {
				key = "GORCA_DEV_PROFILE"
			}
			_ = os.Setenv(key, strings.TrimSpace(val))
			_ = os.Setenv("GORCA_CLI_COMMAND", filepath.Base(exe))
			_ = os.Unsetenv("ORCA_USER_DATA")
			return
		}
	}
}

func resolveUserDataPath() (string, error) {
	if InvokedCLICommandName() == "gorca-dev" {
		return orcad.DevRuntimeProfile()
	}
	return orcad.RuntimeProfile()
}

func isWindowsAbsolutePathLike(p string) bool {
	if len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	return strings.HasPrefix(p, `\\`)
}

func shouldFenceRuntimeSource(srcID, srcProf, userDataPath string) bool {
	if srcID == "" {
		return false
	}
	if srcProf != "" && runtime.GOOS != "windows" && isWindowsAbsolutePathLike(srcProf) {
		return false
	}
	if srcProf == "" || sameUserDataPath(userDataPath, srcProf) {
		return true
	}
	if defDir, err := orcad.ResolveUserDataDir(); err == nil && defDir != "" && sameUserDataPath(userDataPath, defDir) {
		return true
	}
	return false
}

func sameUserDataPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, err1 := filepath.Abs(a)
	cb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		ca, cb = filepath.Clean(a), filepath.Clean(b)
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

type cliTransport struct {
	environmentID string
	runtimeID     string
	isRemote      bool
	cachedStatus  *orcarpc.StatusResult
	callFn        func(ctx context.Context, method string, params any) (json.RawMessage, string, *CLIError)
	closeFn       func()
}

func (t *cliTransport) close() {
	if t != nil && t.closeFn != nil {
		t.closeFn()
	}
}

func openCLITransport(ctx context.Context, userDataPath string, parsed ParsedArgs, ignoreRemote bool) (*cliTransport, *CLIError) {
	pairingCode, hasPairing := parsed.StringFlag("pairing-code")
	envSel, hasEnv := parsed.StringFlag("environment")
	if !ignoreRemote {
		if !hasPairing {
			if v := strings.TrimSpace(os.Getenv("ORCA_PAIRING_CODE")); v != "" {
				pairingCode, hasPairing = v, true
			} else if v2 := strings.TrimSpace(os.Getenv("ORCA_REMOTE_PAIRING")); v2 != "" {
				pairingCode, hasPairing = v2, true
			}
		}
		if !hasEnv {
			if v := strings.TrimSpace(os.Getenv("ORCA_ENVIRONMENT")); v != "" {
				envSel, hasEnv = v, true
			}
		}
	} else {
		hasPairing = false
		hasEnv = false
	}

	isExplicitLocal := hasEnv && (envSel == "local" || envSel == "this-computer")
	if isExplicitLocal && hasPairing {
		return nil, newCLIError("invalid_argument", "Use either --pairing-code or --environment, not both.", nil)
	}

	if hasPairing && !isExplicitLocal {
		return connectViaPairingCode(ctx, userDataPath, pairingCode)
	}
	if hasEnv && !isExplicitLocal {
		return connectViaSavedEnvironment(ctx, userDataPath, envSel)
	}
	return connectViaLocalMetadata(ctx, userDataPath)
}

func connectViaPairingCode(ctx context.Context, userDataPath, rawCode string) (*cliTransport, *CLIError) {
	codeStr := strings.TrimSpace(rawCode)
	if strings.HasPrefix(codeStr, "orca://") {
		u, err := url.Parse(codeStr)
		if err != nil {
			return nil, newCLIError("invalid_argument", "Invalid pairing URL", nil)
		}
		codeStr = u.Query().Get("code")
	}
	rawJSON, err := base64.RawURLEncoding.DecodeString(codeStr)
	if err != nil {
		rawJSON, err = base64.URLEncoding.DecodeString(codeStr)
		if err != nil {
			return nil, newCLIError("invalid_argument", "Invalid pairing code encoding", nil)
		}
	}
	var payload struct {
		Endpoint     string `json:"endpoint"`
		DeviceToken  string `json:"deviceToken"`
		Token        string `json:"token"`
		PublicKeyB64 string `json:"publicKeyB64"`
		Key          string `json:"key"`
	}
	if json.Unmarshal(rawJSON, &payload) != nil || payload.Endpoint == "" {
		return nil, newCLIError("invalid_argument", "Pairing code is missing endpoint, token, or host key", nil)
	}
	tok := firstNonEmptyStr(payload.DeviceToken, payload.Token)
	pub := firstNonEmptyStr(payload.PublicKeyB64, payload.Key)
	if tok == "" || pub == "" {
		return nil, newCLIError("invalid_argument", "Pairing code is missing deviceToken or publicKeyB64", nil)
	}
	pin, err := orcarpc.DecodeBase64Key32(pub)
	if err != nil {
		return nil, newCLIError("invalid_argument", "Invalid host public key in pairing code", nil)
	}
	httpCli := orcarpc.TailnetHTTPClient(payload.Endpoint, userDataPath, nil)
	connTimeout := time.Duration(0)
	if httpCli == nil {
		connTimeout = cliOneShotConnectTimeout
	}
	ws := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		HTTPClient:         httpCli,
		Endpoint:           payload.Endpoint,
		DeviceToken:        tok,
		PinnedDesktopPub:   pin,
		ClientCapabilities: orcarpc.CLIRuntimeClientCapabilities,
		DisableReconnect:   true,
		ConnectTimeout:     connTimeout,
	})
	if err := ws.Connect(ctx); err != nil {
		ws.Close()
		return nil, newCLIError("runtime_unavailable", "Could not connect using pairing code: "+err.Error(), nil)
	}
	return &cliTransport{
		isRemote: true,
		callFn: func(cCtx context.Context, method string, params any) (json.RawMessage, string, *CLIError) {
			var raw json.RawMessage
			if cErr := ws.Call(cCtx, method, params, &raw); cErr != nil {
				rtID := ws.LastMetaRuntimeID()
				return nil, rtID, rpcErrToCLIError(cErr, rtID)
			}
			return raw, ws.LastMetaRuntimeID(), nil
		},
		closeFn: func() { ws.Close() },
	}, nil
}

func connectViaSavedEnvironment(ctx context.Context, userDataPath, selector string) (*cliTransport, *CLIError) {
	cat, err := orcarpc.ReadSavedRemoteCatalog(userDataPath)
	if err != nil {
		return nil, newCLIError("runtime_error", err.Error(), nil)
	}
	targetID := selector
	for _, sum := range cat.Summaries() {
		if sum.ID == selector || strings.EqualFold(sum.Name, selector) || sum.Host == selector {
			targetID = sum.ID
			break
		}
	}
	resolved, err := cat.Resolve(targetID)
	if err != nil {
		return nil, newCLIError("runtime_unavailable", err.Error(), nil)
	}
	httpCli := orcarpc.TailnetHTTPClient(resolved.URL, userDataPath, nil)
	connTimeout := time.Duration(0)
	if httpCli == nil {
		connTimeout = cliOneShotConnectTimeout
	}
	cli, err := cat.ConnectResolved(ctx, resolved, orcarpc.ConnectOptions{
		RemoteHTTPClient:   httpCli,
		ClientCapabilities: orcarpc.CLIRuntimeClientCapabilities,
		DisableReconnect:   true,
		ConnectTimeout:     connTimeout,
	})
	if err != nil {
		return nil, newCLIError("runtime_unavailable", err.Error(), nil)
	}
	return &cliTransport{
		environmentID: targetID,
		runtimeID:     cli.RuntimeID,
		isRemote:      true,
		cachedStatus:  cli.InitialStatus,
		callFn: func(cCtx context.Context, method string, params any) (json.RawMessage, string, *CLIError) {
			var raw json.RawMessage
			if cErr := cli.Call(cCtx, method, params, &raw); cErr != nil {
				return nil, cli.RuntimeID, rpcErrToCLIError(cErr, cli.RuntimeID)
			}
			return raw, cli.RuntimeID, nil
		},
		closeFn: func() { cli.Close() },
	}, nil
}

func connectViaLocalMetadata(ctx context.Context, userDataPath string) (*cliTransport, *CLIError) {
	meta, err := orcad.ReadRuntimeMetadata(userDataPath)
	return connectViaLoadedLocalMetadata(ctx, userDataPath, meta, err)
}

func connectViaLoadedLocalMetadata(_ context.Context, userDataPath string, meta *orcad.RuntimeMetadata, err error) (*cliTransport, *CLIError) {
	if err != nil || meta == nil {
		return nil, newCLIError("runtime_unavailable", "Orca runtime is not running for profile "+userDataPath, nil)
	}
	localCli, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		return nil, newCLIError("runtime_unavailable", err.Error(), nil)
	}

	// Enforce RuntimeSourceFence (`ORCA_RUNTIME_SOURCE_ID` / `ORCA_RUNTIME_SOURCE_INCARNATION` / `ORCA_RUNTIME_SOURCE_PROFILE_PATH`).
	srcID := strings.TrimSpace(os.Getenv("ORCA_RUNTIME_SOURCE_ID"))
	srcInc := strings.TrimSpace(os.Getenv("ORCA_RUNTIME_SOURCE_INCARNATION"))
	srcProf := strings.TrimSpace(os.Getenv("ORCA_RUNTIME_SOURCE_PROFILE_PATH"))
	fenced := shouldFenceRuntimeSource(srcID, srcProf, userDataPath)
	verifiedInc := srcInc == meta.RuntimeID

	return &cliTransport{
		runtimeID: meta.RuntimeID,
		isRemote:  false,
		callFn: func(cCtx context.Context, method string, params any) (json.RawMessage, string, *CLIError) {
			if fenced && method != "status.get" {
				if !verifiedInc {
					localCli.SetExpectedRuntimeSource(nil)
					var st orcarpc.StatusResult
					if pErr := localCli.Call(cCtx, "status.get", map[string]any{}, &st); pErr != nil {
						return nil, meta.RuntimeID, newCLIError("runtime_source_unverifiable", "Could not confirm that the running Orca is the one that launched this terminal: "+pErr.Error(), nil)
					}
					gotSource := ""
					if st.HostDescriptor != nil {
						gotSource = st.HostDescriptor.InstallationID
					}
					if gotSource == "" {
						return nil, meta.RuntimeID, newCLIError("runtime_source_unverifiable", "The running Orca does not report which profile it serves.", nil)
					}
					if gotSource != srcID {
						return nil, meta.RuntimeID, newCLIError(
							"runtime_source_mismatch",
							"The running Orca is not the one that launched this terminal (another profile or instance took over its runtime record). Nothing was sent. Open a new terminal from the Orca you want to control.",
							nil,
						)
					}
					verifiedInc = true
				}
				localCli.SetExpectedRuntimeSource(&orcarpc.ExpectedRuntimeSource{
					SourceID:  srcID,
					RuntimeID: meta.RuntimeID,
				})
			} else {
				localCli.SetExpectedRuntimeSource(nil)
			}

			var raw json.RawMessage
			if cErr := localCli.Call(cCtx, method, params, &raw); cErr != nil {
				if errors.Is(cErr, os.ErrNotExist) || strings.Contains(cErr.Error(), "connect:") || strings.Contains(cErr.Error(), "PeerIdentityMismatchError") {
					return nil, meta.RuntimeID, newCLIError("runtime_unavailable", "Orca runtime is not reachable: "+cErr.Error(), nil)
				}
				return nil, meta.RuntimeID, rpcErrToCLIError(cErr, meta.RuntimeID)
			}
			return raw, meta.RuntimeID, nil
		},
		closeFn: func() { _ = localCli.Close() },
	}, nil
}

func rpcErrToCLIError(err error, runtimeID string) *CLIError {
	var rpcErr *orcarpc.RPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		return &CLIError{
			Code:    rpcErr.Code,
			Message: rpcErr.Message,
			Response: &orcarpc.Response{
				ID:    "local",
				OK:    false,
				Error: rpcErr,
				Meta:  &orcarpc.EnvelopeMeta{RuntimeID: runtimeID},
			},
		}
	}
	return newCLIError("runtime_error", err.Error(), nil)
}

// Run executes an `orca` CLI invocation and returns the exit code without calling `os.Exit`.
func Run(ctx context.Context, argv []string, cwd string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(argv) >= 2 && (argv[0] == "--gorca-agent-hook" || argv[0] == "-gorca-agent-hook") {
		return agenthooks.RunCLIHelper(argv[1], stdin, stdout)
	}
	if len(argv) == 1 && argv[0] == "--orca-administrator-status" {
		fmt.Fprintln(stdout, currentProcessAdminStatus())
		return 0
	}
	if len(argv) == 1 && (argv[0] == "--version" || argv[0] == "-v") {
		fmt.Fprintln(stdout, PinnedCLIVersion)
		return 0
	}
	if len(argv) == 2 && argv[0] == "__bot-tool-pipe" {
		return runBotToolPipe(argv[1], stdin, stdout, stderr)
	}
	if len(argv) > 0 && argv[0] == "debug" {
		return runDebugCommand(ctx, argv[1:], stdout, stderr)
	}
	if len(argv) > 0 && argv[0] == "agent-teams-tmux" {
		return runAgentTeamsTmuxShim(ctx, argv[1:], stdout, stderr)
	}
	if len(argv) > 0 && argv[0] == "claude-teams" {
		if len(argv) == 2 && (argv[1] == "--help" || argv[1] == "-h") {
			return PrintHelp(stdout, effectiveCommandSpecs(), []string{"claude-teams"})
		}
		if runtime.GOOS == "windows" {
			cliErr := newCLIError("unsupported_platform", "Claude Agent Teams native panes are not supported on Windows.", nil)
			ReportCLIError(stdout, stderr, cliErr, false, []string{"claude-teams"}, false)
			return 1
		}
		if os.Getenv("ORCA_PANE_KEY") == "" && os.Getenv("ORCA_TERMINAL_HANDLE") == "" {
			cliErr := newCLIError("invalid_environment", InvokedCLICommandName()+" claude-teams must be run inside an Orca terminal.", nil)
			ReportCLIError(stdout, stderr, cliErr, false, []string{"claude-teams"}, false)
			return 1
		}
		cliErr := newCLIError("unsupported_capability", "Claude Teams native pane launch is unavailable on this host.", nil)
		ReportCLIError(stdout, stderr, cliErr, false, []string{"claude-teams"}, false)
		return 1
	}

	specs := effectiveCommandSpecs()
	if len(argv) == 0 || (len(argv) == 1 && (argv[0] == "--help" || argv[0] == "-h")) {
		return PrintHelp(stdout, specs, nil)
	}

	commandArgv := argv
	if len(argv) == 1 && (strings.HasPrefix(strings.ToLower(argv[0]), "http://") || strings.HasPrefix(strings.ToLower(argv[0]), "https://")) {
		commandArgv = []string{"open-url", "--url", argv[0]}
	}

	parsed := NormalizeCommandPositionals(specs, ParseArgs(commandArgv, specs))
	if helpPath, isHelp := ResolveHelpPath(parsed); isHelp || len(parsed.CommandPath) == 0 {
		code := PrintHelp(stdout, specs, helpPath)
		if len(helpPath) == 0 {
			for flag := range parsed.Flags {
				if !slices.Contains(cliGlobalFlags, flag) {
					return 1
				}
			}
		}
		return code
	}
	if len(parsed.Flags) == 0 && FindCommandSpec(specs, parsed.CommandPath) == nil && IsCommandGroup(specs, parsed.CommandPath) {
		return PrintHelp(stdout, specs, parsed.CommandPath)
	}

	jsonOut := parsed.BoolFlag("json")
	fullFlag := parsed.BoolFlag("full")
	fail := func(err *CLIError) int {
		ReportCLIError(stdout, stderr, err, jsonOut, parsed.CommandPath, fullFlag)
		return CLIExitCode(err, parsed.CommandPath)
	}

	if vErr := ValidateCommandAndFlags(specs, parsed); vErr != nil {
		return fail(vErr)
	}

	key := strings.Join(parsed.CommandPath, " ")
	if key == "agent-context" {
		return printAgentContext(stdout, jsonOut)
	}
	if key == "automations trigger-options" && !parsed.HasFlag("bot") {
		options, err := triggerOptions(firstFlagOr(parsed, "source", ""))
		if err != nil {
			return fail(err)
		}
		if jsonOut {
			raw, _ := json.Marshal(options)
			writeCLISuccess(stdout, "local", "local", raw, true)
		} else {
			fmt.Fprintln(stdout, options["guide"])
		}
		return 0
	}
	if code, lErr, handled := runLocalSkillsCommand(key, parsed, jsonOut, stdout); handled {
		if lErr != nil {
			return fail(lErr)
		}
		return code
	}

	userDataPath, uErr := resolveUserDataPath()
	if uErr != nil {
		cliErr := newCLIError("runtime_error", uErr.Error(), nil)
		ReportCLIError(stdout, stderr, cliErr, jsonOut, parsed.CommandPath, fullFlag)
		return 1
	}

	// Drop foreign terminal handle if profile path differs from stamped profile path.
	if srcProf := strings.TrimSpace(os.Getenv("ORCA_RUNTIME_SOURCE_PROFILE_PATH")); srcProf != "" && !sameUserDataPath(userDataPath, srcProf) {
		_ = os.Unsetenv("ORCA_TERMINAL_HANDLE")
	}

	if key == "agent hooks prepare-codex" || key == "agent hooks on" || key == "agent hooks off" {
		if parsed.HasFlag("environment") || parsed.HasFlag("pairing-code") {
			err := newCLIError("invalid_argument", "Change agent hooks on the local host.", nil)
			return fail(err)
		}
		if key == "agent hooks prepare-codex" {
			// Older wrappers call this on every launch. Only WSL needs preparation.
			if distro := strings.TrimSpace(os.Getenv("WSL_DISTRO_NAME")); distro != "" {
				if local, err := openCLITransport(ctx, userDataPath, parsed, true); err == nil {
					defer local.close()
					_, _, _ = local.callFn(ctx, "agentHooks.prepareCodexForWslPane", map[string]string{"codexHome": os.Getenv("CODEX_HOME"), "orcaCodexHome": os.Getenv("ORCA_CODEX_HOME"), "wslDistro": distro})
				}
			}
			return 0
		}
	}
	if isLocalEnvironmentCommand(key) {
		if code, lErr, handled := runLocalEnvironmentCommand(ctx, key, parsed, userDataPath, jsonOut, stdout); handled {
			if lErr != nil {
				return fail(lErr)
			}
			return code
		}
	}
	if vErr := validateEnvironmentCommand(key, parsed); vErr != nil {
		return fail(vErr)
	}
	if key == "status" {
		return runStatusCommand(ctx, userDataPath, parsed, jsonOut, stdout, stderr)
	}

	ignoreRemote := key == "agent hooks on" || key == "agent hooks off" || key == "open" || key == "host list" || key == "host rm" || strings.HasPrefix(key, "serve") || strings.HasPrefix(key, "pair") || strings.HasPrefix(key, "environment") || strings.HasPrefix(key, "profile") || (strings.HasPrefix(key, "mcp ") && key != "mcp list")
	tr, cErr := openCLITransport(ctx, userDataPath, parsed, ignoreRemote)
	if cErr != nil {
		return fail(cErr)
	}
	defer tr.close()

	// Trade ORCA_AGENT_SESSION_TOOL_TOKEN fail-closed when running local tool calls from a structured agent session!
	callerToolToken := ""
	if !tr.isRemote {
		if toolTok := strings.TrimSpace(os.Getenv("ORCA_AGENT_SESSION_TOOL_TOKEN")); toolTok != "" {
			callerToolToken = toolTok
			for _, idVar := range []string{"ORCA_AGENT_SESSION_ID", "ORCA_WORKSPACE_ID", "ORCA_WORKTREE_ID", "ORCA_TERMINAL_HANDLE", "ORCA_PANE_KEY"} {
				_ = os.Unsetenv(idVar)
			}
			raw, _, tErr := tr.callFn(ctx, "agentSession.toolCaller", map[string]any{"token": toolTok})
			if tErr != nil {
				cliErr := newCLIError("session_tool_caller_unavailable", "Could not verify agent session tool token: "+tErr.Message, nil)
				return fail(cliErr)
			}
			var adopted struct {
				Env map[string]string `json:"env"`
			}
			if json.Unmarshal(raw, &adopted) != nil || len(adopted.Env) == 0 {
				cliErr := newCLIError("session_tool_caller_ended", "The agent session that issued this tool token is no longer active.", nil)
				return fail(cliErr)
			}
			for k, v := range adopted.Env {
				_ = os.Setenv(k, v)
			}
		}
	}

	// A look-around run (its token says so) only reads: anything else is refused here, and the
	// runtime refuses it again by the token, which every call then carries.
	readOnlyRun := callerToolToken != "" && os.Getenv(readOnlyRunEnv) == "1"
	if readOnlyRun && !readOnlyRunCommands[key] {
		cliErr := newCLIError("read_only_run", "Looking around can only read. Suggest this as a next step instead.", nil)
		return fail(cliErr)
	}
	if key == "bot import read" {
		// Read here, on this computer, and only in the folder the calling bot was made to take
		// over (orcad says which, by the chat's token): nothing of the file goes to orcad.
		path, _ := parsed.StringFlag("path")
		lErr := func() *CLIError {
			if callerToolToken == "" {
				return newCLIError("invalid_argument", "Run this from a bot's chat.", nil)
			}
			raw, _, cErr := tr.callFn(ctx, "bots.import.roots", map[string]any{"callerToolToken": callerToolToken})
			if cErr != nil {
				return cErr
			}
			var scope importScope
			if json.Unmarshal(raw, &scope) != nil || len(scope.Roots) == 0 {
				return newCLIError("runtime_error", "orcad did not say what this bot may read", nil)
			}
			return runBotImportRead(strings.TrimSpace(path), cwd, stdin, stdout, scope)
		}()
		if lErr != nil {
			return fail(lErr)
		}
		return 0
	}
	if code, lErr, handled := runEnvironmentRuntimeCommand(ctx, tr, key, parsed, userDataPath, jsonOut, stdout); handled {
		if lErr != nil {
			return fail(lErr)
		}
		return code
	}

	if handled, rpcMethod, rawResult, runtimeID, dispatchErr := dispatchRepoProjectWorkspaceCommand(ctx, tr, key, parsed, cwd); handled {
		return finishCLIResult(stdout, stderr, parsed.CommandPath, rpcMethod, runtimeID, rawResult, dispatchErr, jsonOut, fullFlag)
	}

	rpcMethod, rpcParams, localResult, mapErr := mapCLICommandToRPC(key, parsed, cwd, stdin)
	if mapErr != nil {
		return fail(mapErr)
	}
	if readOnlyRun && rpcParams == nil {
		rpcParams = map[string]any{}
	}
	if params, ok := rpcParams.(map[string]any); ok {
		inAgent := callerToolToken != "" || os.Getenv("ORCA_AGENT_SESSION_ID") != "" || os.Getenv("ORCA_STRUCTURED_SESSION") != ""
		attachCallerIdentity(rpcMethod, params, callerToolToken, inAgent)
		if readOnlyRun {
			params["callerToolToken"] = callerToolToken
		}
		if pErr := prepareRuntimeParams(ctx, tr, key, params, cwd); pErr != nil {
			return fail(pErr)
		}
	}
	if localResult != nil {
		rawLocal, _ := jsonMarshalNoEscape(localResult)
		writeCLISuccess(stdout, "local", tr.runtimeID, rawLocal, jsonOut)
		return 0
	}

	rawRes, rtID, callErr := runtimeCommand(ctx, tr, key, rpcMethod, rpcParams, cwd, stdin)
	return finishCLIResult(stdout, stderr, parsed.CommandPath, rpcMethod, rtID, rawRes, callErr, jsonOut, fullFlag)
}

func finishCLIResult(stdout, stderr io.Writer, path []string, rpcMethod, runtimeID string, result json.RawMessage, callErr *CLIError, jsonOut, fullFlag bool) int {
	if callErr == nil && rpcMethod == "terminal.create" {
		var reply struct {
			Terminal struct {
				Handle string `json:"handle"`
			} `json:"terminal"`
		}
		if json.Unmarshal(result, &reply) != nil || strings.TrimSpace(reply.Terminal.Handle) == "" {
			callErr = newCLIError("invalid_runtime_response", "The host returned no usable terminal handle. The terminal may already exist. Run `"+InvokedCLICommandName()+" terminal list` on the same host (using the same environment or pairing options) before retrying.", nil)
		}
	}
	if callErr != nil && len(path) > 0 && path[0] == "terminal" {
		switch callErr.Code {
		case "terminal_not_found", "terminal_handle_stale", "terminal_split_source_not_found":
			hint := " Run `" + InvokedCLICommandName() + " terminal list` on the same host (using the same environment or pairing options) to see current handles."
			updated := *callErr
			updated.Message += hint
			if updated.Response != nil && updated.Response.Error != nil {
				response := *updated.Response
				rpcErr := *response.Error
				rpcErr.Message += hint
				response.Error = &rpcErr
				updated.Response = &response
			}
			callErr = &updated
		}
	}
	if callErr != nil {
		ReportCLIError(stdout, stderr, callErr, jsonOut, path, fullFlag)
		return CLIExitCode(callErr, path)
	}
	return writeCLIResult(stdout, rpcMethod, runtimeID, result, jsonOut)
}

func writeCLIResult(stdout io.Writer, method, runtimeID string, result json.RawMessage, jsonOut bool) int {
	code := 0
	switch method {
	case "agent.wait":
		var reply struct{ Status string }
		if json.Unmarshal(result, &reply) != nil || reply.Status != "done" {
			code = 1
			if reply.Status == "timed_out" {
				code = 2
			}
		}
	case "browser.tabClose":
		var reply struct {
			Closed *bool `json:"closed"`
		}
		if json.Unmarshal(result, &reply) == nil && reply.Closed != nil && !*reply.Closed {
			if !jsonOut {
				fmt.Fprintln(stdout, "No tab closed: Orca found no browser tab to close.")
				return 1
			}
			code = 1
		}
	case "browser.profileDelete":
		var reply struct {
			Deleted bool `json:"deleted"`
		}
		if json.Unmarshal(result, &reply) != nil || !reply.Deleted {
			code = 1
		}
	}
	if !jsonOut {
		if method == "browser.eval" {
			var reply struct {
				Result json.RawMessage `json:"result"`
			}
			if json.Unmarshal(result, &reply) == nil && len(reply.Result) != 0 {
				var text string
				if reply.Result[0] == '"' && json.Unmarshal(reply.Result, &text) == nil {
					fmt.Fprintln(stdout, text)
				} else {
					fmt.Fprintln(stdout, string(reply.Result))
				}
				return code
			}
		}
		if formatted, ok := formatRepoProjectWorkspaceResult(method, result); ok {
			fmt.Fprintln(stdout, formatted)
			return code
		}
		if (method == "bots.list" || method == "bots.roster") && len(result) > 0 {
			if formatted, ok := formatBotRosterCLI(result); ok {
				fmt.Fprint(stdout, formatted)
				return code
			}
		}
	}
	writeCLISuccess(stdout, "local-1", runtimeID, result, jsonOut)
	return code
}

func formatBotRosterCLI(raw json.RawMessage) (string, bool) {
	var payload struct {
		Bots []map[string]any `json:"bots"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Bots == nil {
		return "", false
	}
	cli := InvokedCLICommandName()
	if len(payload.Bots) == 0 {
		return "No bots configured.\n", true
	}
	var b strings.Builder
	for i, bot := range payload.Bots {
		if i > 0 {
			b.WriteByte('\n')
		}
		id, _ := bot["id"].(string)
		name, _ := bot["name"].(string)
		agent, _ := bot["agent"].(string)
		specialty, _ := bot["specialty"].(string)
		paused, _ := bot["paused"].(bool)
		model := ""
		if launch, ok := bot["launch"].(map[string]any); ok {
			model, _ = launch["model"].(string)
		}
		header := firstNonEmptyStr(name, id)
		if paused {
			header += " (paused)"
		}
		b.WriteString(header)
		b.WriteByte('\n')
		if id != "" {
			b.WriteString("  id address: bot:" + id + "\n")
		}
		if agent != "" {
			line := "  Agent: " + agent
			if strings.TrimSpace(model) != "" {
				line += " (model: " + strings.TrimSpace(model) + ")"
			}
			b.WriteString(line + "\n")
		}
		if strings.TrimSpace(specialty) != "" {
			b.WriteString("  For: " + strconv.Quote(strings.TrimSpace(specialty)) + "\n")
		}
	}
	b.WriteString("\nAsk or hand off work: `" + cli + " orchestration send --to \"bot:<name>\" --type question|handoff --subject \"...\" --body \"...\"` (pass `--json` for full records).\n")
	return b.String(), true
}

func runStatusCommand(ctx context.Context, userDataPath string, parsed ParsedArgs, jsonOut bool, stdout, stderr io.Writer) int {
	envVal := firstFlagOr(parsed, "environment", strings.TrimSpace(os.Getenv("ORCA_ENVIRONMENT")))
	hasPairing := parsed.HasFlag("pairing-code") || strings.TrimSpace(os.Getenv("ORCA_PAIRING_CODE")) != "" || strings.TrimSpace(os.Getenv("ORCA_REMOTE_PAIRING")) != ""
	isLocalEnv := envVal == "" || envVal == "local" || envVal == "this-computer"
	hasRemote := hasPairing || !isLocalEnv
	if hasRemote {
		tr, err := openCLITransport(ctx, userDataPath, parsed, false)
		if err != nil {
			ReportCLIError(stdout, stderr, err, jsonOut, []string{"status"}, false)
			return 1
		}
		defer tr.close()
		var st orcarpc.StatusResult
		rtID := tr.runtimeID
		if tr.cachedStatus != nil {
			st = *tr.cachedStatus
		} else {
			var raw json.RawMessage
			var cErr *CLIError
			raw, rtID, cErr = tr.callFn(ctx, "status.get", map[string]any{})
			if cErr != nil {
				ReportCLIError(stdout, stderr, cErr, jsonOut, []string{"status"}, false)
				return 1
			}
			_ = json.Unmarshal(raw, &st)
		}
		if rtID == "" {
			rtID = st.RuntimeID
		}
		proj := map[string]any{
			"target": map[string]any{"kind": "remote"},
			"app":    map[string]any{"running": true, "pid": nil},
			"runtime": map[string]any{
				"state":           "ready",
				"reachable":       true,
				"connectionState": "ready",
				"runtimeId":       st.RuntimeID,
				"appVersion":      st.AppVersion,
				"capabilities":    st.Capabilities,
			},
			"graph": map[string]any{"state": firstNonEmptyStr(st.GraphStatus, "ready")},
		}
		rawProj, _ := jsonMarshalNoEscape(proj)
		writeCLISuccess(stdout, "remote-status", rtID, rawProj, jsonOut)
		return 0
	}

	meta, mErr := orcad.ReadRuntimeMetadata(userDataPath)
	tr, cErr := connectViaLoadedLocalMetadata(ctx, userDataPath, meta, mErr)
	if cErr != nil {
		state := "not_running"
		if mErr == nil {
			state = "stale_bootstrap"
		}
		if jsonOut {
			offline := map[string]any{
				"target":  map[string]any{"kind": "local"},
				"app":     map[string]any{"running": false, "pid": nil},
				"runtime": map[string]any{"state": state, "reachable": false, "runtimeId": nil},
				"graph":   map[string]any{"state": "not_running"},
			}
			rawOff, _ := jsonMarshalNoEscape(offline)
			writeCLISuccess(stdout, "local-status", "none", rawOff, true)
			return 0
		}
		fmt.Fprintln(stdout, "Orca runtime: not running")
		return 1
	}
	defer tr.close()

	raw, rtID, sErr := tr.callFn(ctx, "status.get", map[string]any{})
	if sErr != nil {
		ReportCLIError(stdout, stderr, sErr, jsonOut, []string{"status"}, false)
		return 1
	}
	var st orcarpc.StatusResult
	_ = json.Unmarshal(raw, &st)
	graphState := firstNonEmptyStr(st.GraphStatus, "ready")
	rtState := "ready"
	if graphState != "ready" {
		rtState = "graph_not_ready"
	}
	var pid any
	if meta != nil && meta.PID > 0 {
		pid = meta.PID
	}
	if jsonOut {
		proj := map[string]any{
			"target": map[string]any{"kind": "local"},
			"app":    map[string]any{"running": true, "pid": pid},
			"runtime": map[string]any{
				"state":           rtState,
				"reachable":       true,
				"connectionState": "ready",
				"runtimeId":       st.RuntimeID,
				"appVersion":      st.AppVersion,
				"capabilities":    st.Capabilities,
			},
			"graph": map[string]any{"state": graphState},
		}
		if termH := os.Getenv("ORCA_TERMINAL_HANDLE"); termH != "" {
			proj["caller"] = map[string]any{"kind": "terminal", "terminal": termH}
		} else if sessID := os.Getenv("ORCA_AGENT_SESSION_ID"); sessID != "" {
			proj["caller"] = map[string]any{"kind": "agent-session", "sessionId": sessID}
		}
		rawProj, _ := jsonMarshalNoEscape(proj)
		writeCLISuccess(stdout, "local-status", rtID, rawProj, true)
	} else {
		fmt.Fprintf(stdout, "Orca runtime: %s (pid=%v, runtimeId=%s, version=%s)\n", rtState, pid, st.RuntimeID, st.AppVersion)
	}
	return 0
}

func writeCLISuccess(stdout io.Writer, id, runtimeID string, rawResult json.RawMessage, jsonOut bool) {
	if runtimeID == "" {
		runtimeID = "none"
	}
	if jsonOut {
		env := orcarpc.Response{
			ID:     id,
			OK:     true,
			Result: rawResult,
			Meta:   &orcarpc.EnvelopeMeta{RuntimeID: runtimeID},
		}
		b, _ := jsonMarshalIndentNoEscape(env)
		fmt.Fprintln(stdout, string(b))
		return
	}
	// Human-friendly compact summary
	var generic any
	if json.Unmarshal(rawResult, &generic) == nil {
		if m, ok := generic.(map[string]any); ok {
			if txt, ok := m["content"].(string); ok && len(m) <= 4 {
				fmt.Fprint(stdout, txt)
				if !strings.HasSuffix(txt, "\n") {
					fmt.Fprintln(stdout)
				}
				return
			}
		}
	}
	b, _ := jsonMarshalIndentNoEscape(rawResult)
	fmt.Fprintln(stdout, string(b))
}

func runAgentTeamsTmuxShim(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "-V" {
		fmt.Fprintln(stdout, "tmux 3.4")
		return 0
	}
	userDataPath, err := resolveUserDataPath()
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	tr, cErr := connectViaLocalMetadata(ctx, userDataPath)
	if cErr != nil {
		fmt.Fprintln(stderr, cErr.Message)
		return 1
	}
	defer tr.close()
	if len(args) == 0 {
		return 0
	}
	switch args[0] {
	case "list-panes":
		raw, _, err := tr.callFn(ctx, "terminal.list", map[string]any{})
		if err != nil {
			fmt.Fprintln(stderr, err.Message)
			return 1
		}
		fmt.Fprintln(stdout, string(raw))
		return 0
	case "split-window", "new-window":
		raw, _, err := tr.callFn(ctx, "terminal.split", map[string]any{
			"terminal": os.Getenv("ORCA_TERMINAL_HANDLE"),
			"worktree": os.Getenv("ORCA_WORKTREE_ID"),
		})
		if err != nil {
			fmt.Fprintln(stderr, err.Message)
			return 1
		}
		var created struct {
			Terminal struct {
				Handle string `json:"handle"`
			} `json:"terminal"`
		}
		_ = json.Unmarshal(raw, &created)
		fmt.Fprintln(stdout, created.Terminal.Handle)
		return 0
	case "kill-pane":
		target := os.Getenv("ORCA_TERMINAL_HANDLE")
		for i := 1; i < len(args)-1; i++ {
			if args[i] == "-t" {
				target = args[i+1]
			}
		}
		_, _, err := tr.callFn(ctx, "terminal.close", map[string]any{"terminal": target})
		if err != nil {
			fmt.Fprintln(stderr, err.Message)
			return 1
		}
		return 0
	default:
		return 0
	}
}

func flagsToCamelParams(parsed ParsedArgs) map[string]any {
	out := make(map[string]any)
	for name, fv := range parsed.Flags {
		if name == "json" || name == "help" || name == "environment" || name == "pairing-code" {
			continue
		}
		key := kebabToCamel(name)
		if fv.IsBool {
			out[key] = true
			continue
		}
		if strings.Contains(fv.Str, RepeatedFlagSeparator) {
			out[key] = strings.Split(fv.Str, RepeatedFlagSeparator)
			continue
		}
		switch key {
		case "cols", "rows", "port", "limit", "offset", "timeoutMs", "maxBytes", "scrollbackRows":
			if iv, err := strconv.Atoi(fv.Str); err == nil {
				out[key] = iv
				continue
			}
		}
		out[key] = fv.Str
	}
	defaultWorktreeCmd := len(parsed.CommandPath) > 0 && parsed.CommandPath[0] != "automations" && !isRepoProjectWorkspaceCommand(parsed.CommandPath)
	if defaultWorktreeCmd {
		if _, hasWT := out["worktree"]; !hasWT {
			if envWT := strings.TrimSpace(os.Getenv("ORCA_WORKTREE_ID")); envWT != "" {
				out["worktree"] = envWT
			}
		}
	}
	return out
}

func kebabToCamel(s string) string {
	if !strings.Contains(s, "-") {
		return s
	}
	parts := strings.Split(s, "-")
	for i := 1; i < len(parts); i++ {
		if len(parts[i]) > 0 {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}
	return strings.Join(parts, "")
}

func firstFlagOr(p ParsedArgs, name, fallback string) string {
	if s, ok := p.StringFlag(name); ok && s != "" {
		return s
	}
	return fallback
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// mapCLICommandToRPC maps every normalized CLI command path in `CommandSpecs` to its exact RPC method and payload.
func mapCLICommandToRPC(key string, parsed ParsedArgs, cwd string, stdin io.Reader) (string, any, any, *CLIError) {
	parts := parsed.CommandPath
	var selectors []string
	switch key {
	case "tab profile delete":
		profileID, err := requiredCLIFlag(parsed, "profile")
		if err != nil {
			return "", nil, nil, err
		}
		return "browser.profileDelete", map[string]any{"profileId": profileID}, nil, nil
	case "browser tab close", "tab close":
		selectors = []string{"page", "worktree", "index"}
	case "terminal send":
		if value, ok := parsed.StringFlag("text"); ok && value == "" {
			return "", nil, nil, newCLIError("invalid_argument", "--text must not be empty", nil)
		}
	case "terminal close":
		if parsed.BoolFlag("all") {
			if parsed.HasFlag("terminal") || parsed.BoolFlag("tab") || strings.TrimSpace(firstFlagOr(parsed, "worktree", "")) == "" {
				return "", nil, nil, newCLIError("invalid_argument", "--all requires --worktree and cannot be combined with --terminal or --tab", nil)
			}
		} else if parsed.HasFlag("worktree") {
			return "", nil, nil, newCLIError("invalid_argument", "--worktree requires --all", nil)
		}
	case "terminal create":
		selectors = []string{"command", "shell", "worktree"}
	case "terminal split":
		selectors = []string{"command"}
	case "open-url", "terminal list", "terminal stop":
		selectors = []string{"worktree"}
	default:
		if len(parts) > 0 && (parts[0] == "browser" || isTopLevelBrowserVerb(parts[0])) {
			selectors = []string{"worktree", "page"}
		}
	}
	for _, flag := range selectors {
		if value, ok := parsed.StringFlag(flag); ok && strings.TrimSpace(value) == "" {
			return "", nil, nil, newCLIError("invalid_argument", "--"+flag+" must not be empty", nil)
		}
	}
	p := flagsToCamelParams(parsed)
	for _, field := range [...]string{"text", "value"} {
		flag := field + "-stdin"
		if !parsed.BoolFlag(flag) {
			continue
		}
		if stdin == nil {
			return "", nil, nil, newCLIError("invalid_argument", "--"+flag+" requires stdin", nil)
		}
		b, err := io.ReadAll(stdin)
		if err != nil {
			return "", nil, nil, newCLIError("invalid_argument", fmt.Sprintf("cannot read --%s: %v", flag, err), nil)
		}
		if !utf8.Valid(b) {
			return "", nil, nil, newCLIError("invalid_argument", "--"+flag+" requires valid UTF-8", nil)
		}
		p[field] = string(b)
	}

	if method, ok := environmentRoute(key, parsed, p); ok {
		return method, p, nil, nil
	}
	if method, ok := agentTerminalRoute(key, parsed, p); ok {
		return method, p, nil, nil
	}
	if method, ok := pluginRoute(key, parsed, p); ok {
		return method, p, nil, nil
	}
	if method, ok := browserRoute(key, parsed, p); ok {
		return method, p, nil, nil
	}

	// Explicit high-traffic domain mappings
	switch key {
	case "open":
		if parsed.BoolFlag("new-window") {
			return "", nil, nil, newCLIError("unsupported_capability", "GOrca supports the main window only.", nil)
		}
		for _, flag := range []string{"target", "project", "worktree", "bot", "host"} {
			if parsed.HasFlag(flag) {
				return "", nil, nil, newCLIError("invalid_argument", "Opening a specific project, workspace or bot requires --new-window.", nil)
			}
		}
		return "window.list", map[string]any{"window": "main"}, nil, nil
	case "open-url":
		return "browser.openUrl", p, nil, nil
	case "window list", "window focus":
		return "window.list", p, nil, nil
	case "pair mobile":
		if host := firstFlagOr(parsed, "target-host", ""); host != "" {
			return "desktop.openMobilePairing", map[string]any{"environmentId": host}, nil, nil
		}
		return "desktop.openMobilePairing", map[string]any{}, nil, nil
	case "pair":
		scope := "runtime"
		if parsed.BoolFlag("mobile") {
			scope = "mobile"
		}
		relay := parsed.BoolFlag("relay")
		rotate := parsed.BoolFlag("rotate")
		grant := parsed.BoolFlag("grant-desktop-control")
		return "pairing.createOffer", map[string]any{
			"scope":               scope,
			"address":             firstFlagOr(parsed, "address", ""),
			"relay":               relay,
			"rotate":              rotate,
			"grantDesktopControl": grant,
		}, nil, nil
	case "pair devices":
		return "pairing.listDevices", nil, nil, nil
	case "pair revoke":
		return "pairing.revokeDevice", map[string]any{"deviceId": firstFlagOr(parsed, "device", firstFlagOr(parsed, "id", ""))}, nil, nil
	case "pair endpoints":
		return "pairing.getEndpoints", map[string]any{}, nil, nil
	case "environment list":
		return "remotes.list", map[string]any{}, nil, nil

	// Repo / Project / Worktree / Workspace / Reference
	case "repo list":
		return "repo.list", map[string]any{}, nil, nil
	case "repo add":
		pathStr, ok := parsed.StringFlag("path")
		if !ok {
			return "repo.add", map[string]any{}, nil, nil
		}
		params := map[string]any{"path": filepath.Clean(resolveCLIPath(pathStr, cwd))}
		if err := addOptionalRepoKind(params, parsed); err != nil {
			return "", nil, nil, err
		}
		return "repo.add", params, nil, nil
	case "repo rm":
		return "repo.rm", map[string]any{"repo": firstFlagOr(parsed, "repo", "")}, nil, nil
	case "repo show":
		return "repo.show", map[string]any{"repo": firstFlagOr(parsed, "repo", "")}, nil, nil
	case "repo hide", "repo unhide":
		params := map[string]any{"repo": firstFlagOr(parsed, "repo", "")}
		params["hidden"] = key == "repo hide"
		if host, ok := parsed.StringFlag("host"); ok && strings.TrimSpace(host) != "" {
			params["repoHostId"] = host
		}
		return "repo.setHidden", params, nil, nil
	case "repo set":
		return mapRepoSetParams(parsed)
	case "repo set-base-ref":
		params := map[string]any{"repo": firstFlagOr(parsed, "repo", ""), "ref": firstFlagOr(parsed, "ref", "")}
		return "repo.setBaseRef", params, nil, nil
	case "repo search-refs":
		params := map[string]any{"repo": firstFlagOr(parsed, "repo", ""), "query": firstFlagOr(parsed, "query", "")}
		if limit, ok := parsed.StringFlag("limit"); ok {
			parsedLimit, convErr := strconv.Atoi(limit)
			if convErr != nil || parsedLimit <= 0 {
				return "", nil, nil, newCLIError("invalid_argument", "Invalid positive integer for --limit", nil)
			}
			params["limit"] = parsedLimit
		}
		return "repo.searchRefs", params, nil, nil
	case "repo create":
		return "repo.create", p, nil, nil
	case "repo clone":
		return "repo.clone", p, nil, nil
	case "worktree list":
		return worktreeListParams(parsed)
	case "worktree show":
		params := map[string]any{"worktree": firstFlagOr(parsed, "worktree", "")}
		params["matchFolderWorkspaces"] = true
		return "worktree.show", params, nil, nil
	case "worktree current":
		return "worktree.show", map[string]any{"worktree": "current", "matchFolderWorkspaces": true}, nil, nil
	case "worktree create":
		p["cliProvenanceRequest"] = map[string]any{}
		return "worktree.create", p, nil, nil
	case "worktree rm":
		params := map[string]any{"worktree": firstFlagOr(parsed, "worktree", "")}
		if selector := params["worktree"].(string); selector == "current" || selector == "active" {
			return "", nil, nil, newCLIError("invalid_argument", "worktree rm needs an explicit selector; `current` and `active` are refused.", nil)
		}
		for _, flag := range []string{"force", "delete-branch", "run-hooks", "allow-failed-archive-hook"} {
			if parsed.BoolFlag(flag) {
				params[kebabToCamel(flag)] = true
			}
		}
		return "worktree.rm", params, nil, nil
	case "worktree activate":
		params := map[string]any{"worktree": firstFlagOr(parsed, "worktree", "")}
		params["navigation"] = "host"
		return "worktree.activate", params, nil, nil
	case "worktree archive":
		return "worktree.archive", p, nil, nil
	case "worktree restore":
		return "worktree.restore", p, nil, nil
	case "worktree set":
		return mapWorktreeSetParams(parsed)
	case "worktree ps":
		return "worktree.ps", map[string]any{}, nil, nil
	case "worktree lineage":
		return "worktree.lineageList", p, nil, nil
	case "project list":
		return "project.list", map[string]any{}, nil, nil
	case "project setups":
		return "projectHostSetup.list", map[string]any{}, nil, nil
	case "project update":
		return "project.update", p, nil, nil
	case "project setup-existing-folder":
		return mapProjectSetupExistingFolder(parsed, cwd)
	case "project setup-clone":
		return mapProjectSetupClone(parsed, cwd)
	case "project setup-create":
		return mapProjectSetupCreate(parsed, cwd)
	case "project setup-update":
		return mapProjectSetupUpdate(parsed, cwd)
	case "project setup-delete":
		return mapProjectSetupDelete(parsed)
	case "workspace cleanup preview":
		return "workspaceCleanup.preview", nil, nil, nil
	case "workspace cleanup run":
		return "workspaceCleanup.runNow", map[string]any{"trigger": "cli"}, nil, nil
	case "workspace cleanup report":
		return "workspaceCleanup.report", nil, nil, nil
	case "reference list", "reference add", "reference remove":
		return "reference.list", p, nil, nil
	case "reference find":
		return "reference.find", p, nil, nil

	// Files / Search / Ports
	case "file list":
		return "files.list", p, nil, nil
	case "file read":
		return "files.read", p, nil, nil
	case "file write":
		return "files.write", p, nil, nil
	case "file stat":
		return "files.stat", p, nil, nil
	case "file mkdir":
		return "files.createDir", p, nil, nil
	case "file mv":
		return "files.rename", p, nil, nil
	case "file cp":
		return "files.copy", p, nil, nil
	case "file rm":
		return "files.delete", p, nil, nil
	case "file open-changed":
		return "worktree.show", p, nil, nil
	case "file open":
		return "files.open", p, nil, nil
	case "file diff":
		return "files.openDiff", p, nil, nil
	case "search":
		return "files.search", p, nil, nil
	case "ports list", "ports scan":
		return "workspacePorts.scanHost", p, nil, nil
	case "ports kill":
		return "workspacePorts.killHost", p, nil, nil

	// Terminal & Terminal Daemon
	case "terminal kill":
		setTerminalHandle(p, parsed)
		return "terminal.close", p, nil, nil
	case "terminal resize":
		if _, ok := p["terminal"]; !ok {
			if id, hasID := p["id"]; hasID {
				p["terminal"] = id
			}
		}
		return "terminal.resize", p, nil, nil
	case "terminal clear":
		return "terminal.clearBuffer", p, nil, nil
	case "terminal-daemon status":
		return "terminalDaemon.severedStatus", p, nil, nil
	case "terminal-daemon restart":
		return "terminalDaemon.restartSevered", p, nil, nil
	case "terminal-daemon limit":
		if parsed.HasFlag("limit") {
			return "terminalDaemon.setLimit", p, nil, nil
		}
		return "terminalDaemon.limit", p, nil, nil

	// Agent / Chat / Agent-Context / Orchestration
	case "agent hooks prepare-codex":
		return "agentHooks.prepareCodexForWslPane", p, nil, nil
	case "agent hooks on", "agent hooks off":
		return "gorca.agentHooks.setEnabled", map[string]any{"enabled": key == "agent hooks on"}, nil, nil
	case "agent hooks question":
		return "agentHooks.question", p, nil, nil
	case "agent hooks answer":
		return "agentHooks.answer", p, nil, nil
	case "agent hooks status":
		return "agentHooks.statuses", p, nil, nil
	case "chat list", "chat history":
		return "agentSession.history", p, nil, nil
	case "chat create":
		return "agentSession.create", p, nil, nil
	case "chat send":
		return "agentSession.send", p, nil, nil
	case "chat cancel", "chat stop":
		return "agentSession.cancel", p, nil, nil
	case "chat agents":
		return "agentSession.agents", p, nil, nil
	case "chat models":
		return "agentSession.modelCatalog", p, nil, nil
	case "agent-context search":
		return "aiVault.searchSessions", p, nil, nil
	case "agent-context list":
		return "aiVault.listSessions", p, nil, nil
	case "agent-context status":
		return "aiVault.searchStatus", p, nil, nil

	// Host / Profile / Automations / Plugins / MCP / Skills / Diagnostics
	case "host list":
		return "ssh.listTargets", p, nil, nil
	case "host add":
		return "ssh.addTarget", p, nil, nil
	case "host connect":
		return "ssh.connect", p, nil, nil
	case "automations list":
		return "automation.list", p, nil, nil
	case "automations show":
		return "automation.show", p, nil, nil
	case "automations create", "automations edit", "automations update":
		flags := []string{"workspace", "repo", "timezone"}
		if key == "automations create" {
			flags = append(flags, "runs-in", "results-to")
		}
		for _, flag := range flags {
			if value, present := p[kebabToCamel(flag)].(string); present && strings.TrimSpace(value) == "" {
				return "", nil, nil, newCLIError("invalid_argument", "--"+flag+" must not be empty", nil)
			}
		}
		if key == "automations create" {
			return "automation.create", p, nil, nil
		}
		return "automation.update", p, nil, nil
	case "automations remove", "automations delete", "automations rm":
		return "automation.delete", p, nil, nil
	case "automations run":
		return "automation.runNow", p, nil, nil
	case "automations rerun":
		return "automation.rerun", p, nil, nil
	case "automations runs":
		return "automation.runs", p, nil, nil
	case "automations cancel-run":
		return "automation.cancelRun", p, nil, nil
	case "automations trigger-options":
		return "automation.triggerOptions", p, nil, nil
	case "webhooks list":
		return "webhooks.list", p, nil, nil
	case "webhooks show":
		return "webhooks.card", webhookCLIParams(p), nil, nil
	case "webhooks calls":
		wp := webhookCLIParams(p)
		if id, _ := wp["callId"].(string); strings.TrimSpace(id) != "" {
			return "webhooks.call", wp, nil, nil
		}
		return "webhooks.calls", wp, nil, nil
	case "webhooks check":
		wp := webhookCLIParams(p)
		if on, ok := wp["on"].([]any); ok && len(on) == 1 {
			wp["on"] = on[0]
		} else if on, ok := wp["on"].([]string); ok && len(on) == 1 {
			wp["on"] = on[0]
		}
		return "webhooks.check", wp, nil, nil
	case "automations watch-pr":
		return "automation.watchPr", p, nil, nil
	case "mcp add":
		return "mcpServers.add", p, nil, nil
	case "mcp rm":
		return "mcpServers.remove", p, nil, nil
	case "skills list", "skills discover":
		return "skills.discover", p, nil, nil
	case "plugin consent":
		return "plugins.consent", p, nil, nil
	case "diagnostics memory":
		return "diagnostics.memory", p, nil, nil
	}

	// Structured prefix families (`orchestration`, `browser`, `bot`, `webhooks`, `artifacts`, `account`, `auth`, `speech`, `linear`, `jira`, `github`, `gitlab`, `serve`, `vm`)
	if len(parts) >= 2 {
		var selectors []string
		switch parts[0] {
		case "jira":
			selectors = []string{"site"}
		case "linear":
			selectors = []string{"workspace"}
		case "emulator":
			selectors = []string{"device", "emulator", "worktree"}
		}
		for _, flag := range selectors {
			if value, ok := parsed.StringFlag(flag); ok && strings.TrimSpace(value) == "" {
				return "", nil, nil, newCLIError("invalid_argument", "--"+flag+" must not be empty", nil)
			}
		}
	}
	if key == "bot items link" {
		for _, candidate := range []string{firstFlagOr(parsed, "session", ""), firstFlagOr(parsed, "terminal", ""), firstFlagOr(parsed, "id", "")} {
			if strings.HasPrefix(strings.TrimSpace(candidate), "term_") {
				return "", nil, nil, newCLIError("invalid_argument", "bot items link links structured chat sessions, not terminal handles. Use `"+InvokedCLICommandName()+" orchestration worker start --terminal <handle> --item <n>` instead.", nil)
			}
		}
	}
	if key == "bot import read" {
		return "", nil, parsed, nil
	}
	if method, ok := connectorRoute(key, parsed, p); ok {
		if method == "" {
			return "", nil, nil, newCLIError("unsupported_capability", "Unavailable connector command: "+key, nil)
		}
		return method, p, nil, nil
	}
	if len(parts) >= 2 && parts[0] == "orchestration" {
		return mapOrchestrationCommand(parts[1:]), p, nil, nil
	}
	if len(parts) >= 1 && (parts[0] == "browser" || isTopLevelBrowserVerb(parts[0])) {
		sub := parts
		if parts[0] == "browser" {
			sub = parts[1:]
		}
		method := mapBrowserCommand(sub)
		if method == "browser.tabClose" && p["index"] == "" {
			return "", nil, nil, newCLIError("invalid_argument", "--index must not be empty", nil)
		}
		return method, p, nil, nil
	}
	if len(parts) >= 2 && parts[0] == "mouse" {
		return "browser.mouse" + strings.ToUpper(parts[1][:1]) + kebabToCamel(parts[1])[1:], p, nil, nil
	}
	if len(parts) >= 2 && parts[0] == "bot" {
		switch key {
		case "bot list":
			// Local discovery uses the roster contract. Local rows omit hostId
			// so clients can distinguish them from bots on paired computers.
			if firstFlagOr(parsed, "environment", "") == "local" {
				return "bots.roster", p, nil, nil
			}
		case "bot new-chat":
			return "bots.chat.reset", p, nil, nil
		case "bot chats open":
			return "bots.chats.open", p, nil, nil
		case "bot reply":
			// As in Orca: a reply goes to the place that woke the bot, an Orca chat or a connector's.
			return "connector.reply", p, nil, nil
		case "bot create":
			// --import <app> names where the old bot lives; a folder (--import-path) or --import-agent
			// alone is an Orca bot's home.
			app, hasApp := p["import"].(string)
			path, hasPath := p["importPath"].(string)
			agent, hasAgent := p["importAgent"].(string)
			if hasApp || hasPath || hasAgent {
				if !hasApp {
					app = "orca"
				}
				from := map[string]any{"app": app}
				if hasPath {
					from["path"] = path
				}
				if hasAgent {
					from["agent"] = agent
				}
				delete(p, "import")
				delete(p, "importPath")
				delete(p, "importAgent")
				p["importedFrom"] = from
			}
			model, hasModel := p["model"].(string)
			effort, hasEffort := p["effort"].(string)
			if hasModel || hasEffort {
				launch := map[string]any{}
				if m := strings.TrimSpace(model); m != "" && !strings.EqualFold(m, "default") {
					launch["model"] = m
				}
				if e := strings.TrimSpace(effort); e != "" && !strings.EqualFold(e, "default") {
					launch["options"] = map[string]string{"effort": e}
				}
				delete(p, "model")
				delete(p, "effort")
				if len(launch) > 0 {
					p["launch"] = launch
				}
			}
			if tmpl, ok := p["template"].(string); ok && strings.TrimSpace(tmpl) != "" {
				if _, hasID := p["templateId"]; !hasID {
					p["templateId"] = strings.TrimSpace(tmpl)
				}
				delete(p, "template")
			}
			if rawOffer, hasOffer := p["offer"]; hasOffer {
				isOffer := false
				switch v := rawOffer.(type) {
				case bool:
					isOffer = v
				case string:
					s := strings.TrimSpace(strings.ToLower(v))
					isOffer = s == "" || s == "true" || s == "1"
				}
				if isOffer {
					delete(p, "offer")
					if raw, present := p["on"]; present {
						on, _ := raw.(string)
						if strings.TrimSpace(on) == "" {
							return "", nil, nil, newCLIError("invalid_argument", "--on needs one saved server name or id.", nil)
						}
						if _, explicit := parsed.Flags["worktree"]; explicit {
							return "", nil, nil, newCLIError("invalid_argument", "--on cannot be combined with --worktree.", nil)
						}
						// A bot's implicit home is on the proposing computer.
						delete(p, "worktree")
						p["on"] = strings.TrimSpace(on)
					}
					return "bots.createOffer", p, nil, nil
				}
			}
			if _, present := p["on"]; present {
				return "", nil, nil, newCLIError("invalid_argument", "--on requires --offer.", nil)
			}
			return "bots.create", p, nil, nil
		case "bot set":
			return "bots.set", p, nil, nil
		case "bot import sources":
			return "bots.import.sources", p, nil, nil
		case "bot import plan", "bot import done":
			field := strings.TrimPrefix(key, "bot import ")
			if file := firstFlagOr(parsed, "file", ""); file != "" {
				card, cErr := readImportCardFile(file, cwd)
				if cErr != nil {
					return "", nil, nil, cErr
				}
				p[field] = card
			}
			delete(p, "file") // without one, orcad says what the card needs
			return "bots.import." + field, p, nil, nil
		case "bot tools":
			return "bots.tools.list", p, nil, nil
		case "bot tools add":
			return "bots.tools.add", p, nil, nil
		case "bot tools rm":
			return "bots.tools.remove", p, nil, nil
		case "bot tools connect":
			if finish, ok := p["finish"].(string); ok && strings.TrimSpace(finish) != "" {
				delete(p, "finish")
				p["address"] = finish
				return "bots.tools.finishSignIn", p, nil, nil
			}
			return "bots.tools.connect", p, nil, nil
		case "bot look-around set":
			for _, k := range []string{"on", "off", "everyDay", "weekdaysOnly"} {
				switch v := p[k].(type) {
				case string:
					b, err := strconv.ParseBool(v)
					if err != nil {
						return "", nil, nil, newCLIError("invalid_argument", "--"+camelToKebab(k)+" takes no value", nil)
					}
					p[k] = b
				}
			}
			return "bots.lookAround.set", p, nil, nil
		}
		if len(parts) == 3 && (parts[1] == "work" || parts[1] == "memory") {
			return "bots." + parts[1] + "." + kebabToCamel(parts[2]), p, nil, nil
		}
		if len(parts) == 3 && parts[1] == "item" {
			if parts[2] == "set" {
				if err := groupBotItemAsks(parsed.orderedFlags, p); err != nil {
					return "", nil, nil, err
				}
			}
			return "bots.items." + kebabToCamel(parts[2]), p, nil, nil
		}
		return "bots." + joinCamelTail(parts[1:]), p, nil, nil
	}
	switch key {
	case "emulator devices":
		return "emulator.listDevices", p, nil, nil
	case "computer wait":
		if parsed.HasFlag("window-title") {
			return "computer.listWindows", p, nil, nil
		}
		return "computer.getAppState", p, nil, nil
	case "account list":
		return "accounts.list", map[string]any{"refreshUsage": false, "refreshStaleUsage": parsed.BoolFlag("json")}, nil, nil
	case "account add", "account select", "account rm":
		return "accounts.list", p, nil, nil
	case "auth status":
		return "orcaAccount.status", nil, nil, nil
	case "auth login":
		return "orcaAccount.signIn.start", map[string]any{}, nil, nil
	case "auth logout":
		return "orcaAccount.signOut", map[string]any{}, nil, nil
	case "speech openai-key status", "speech openai-key set", "speech openai-key clear":
		return "speech.openAiKey." + parts[2], map[string]any{}, nil, nil
	}
	if len(parts) >= 2 && parts[0] == "plugin" {
		return "plugins." + joinCamelTail(parts[1:]), p, nil, nil
	}
	if len(parts) >= 2 && parts[0] == "mcp" {
		return "mcpServers." + joinCamelTail(parts[1:]), p, nil, nil
	}
	if len(parts) >= 1 && parts[0] == "vm" {
		return "runtimeEnvironment.wakeRecipeVm", p, nil, nil
	}
	if len(parts) >= 1 && parts[0] == "serve" {
		return "", nil, map[string]any{"ok": true, "command": key}, nil
	}

	// Fallback generic dotted route for remaining subcommands
	if len(parts) >= 2 {
		return kebabToCamel(parts[0]) + "." + joinCamelTail(parts[1:]), p, nil, nil
	}
	return kebabToCamel(parts[0]), p, nil, nil
}

func mapOrchestrationCommand(tail []string) string {
	joined := strings.Join(tail, " ")
	switch joined {
	case "run create":
		return "orchestration.runCreate"
	case "run use":
		return "orchestration.runUse"
	case "run current":
		return "orchestration.runCurrent"
	case "run list":
		return "orchestration.runList"
	case "run show":
		return "orchestration.runShow"
	case "run stop":
		return "orchestration.runStop"
	case "task create":
		return "orchestration.taskCreate"
	case "task list":
		return "orchestration.taskList"
	case "task update":
		return "orchestration.taskUpdate"
	case "worker start", "dispatch":
		return "orchestration.workerStart"
	case "worker list":
		return "orchestration.workerList"
	case "worker show":
		return "orchestration.workerShow"
	case "dispatch show":
		return "orchestration.dispatchShow"
	case "worker read":
		return "orchestration.workerRead"
	case "worker stop":
		return "orchestration.workerStop"
	case "worker abandon":
		return "orchestration.workerAbandon"
	case "worker release":
		return "orchestration.workerRelease"
	case "worker retain":
		return "orchestration.workerRetain"
	case "gate create":
		return "orchestration.gateCreate"
	case "gate list":
		return "orchestration.gateList"
	case "gate resolve":
		return "orchestration.gateResolve"
	case "approval answer":
		return "orchestration.approvalAnswer"
	case "caller", "caller show":
		return "orchestration.callerShow"
	case "request show":
		return "orchestration.requestShow"
	default:
		return "orchestration." + joinCamelTail(tail)
	}
}

func isTopLevelBrowserVerb(s string) bool {
	switch s {
	case "goto", "snapshot", "screenshot", "click", "dblclick", "fill", "type", "press", "hover", "eval", "console", "network", "cookies", "tabs", "tab":
		return true
	}
	return false
}

func mapBrowserCommand(sub []string) string {
	if len(sub) == 0 {
		return "browser.tabList"
	}
	joined := strings.Join(sub, " ")
	switch joined {
	case "tab list", "tabs":
		return "browser.tabList"
	case "tab show":
		return "browser.tabShow"
	case "tab current":
		return "browser.tabCurrent"
	case "tab create", "tab new":
		return "browser.tabCreate"
	case "tab switch":
		return "browser.tabSwitch"
	case "tab close":
		return "browser.tabClose"
	case "profile list":
		return "browser.profileList"
	case "extension list":
		return "browser.extensionList"
	case "extension reload":
		return "browser.extensionReload"
	default:
		return "browser." + joinCamelTail(sub)
	}
}

// botCallerMethod: a bot's own command, told which chat it comes from by the tool token
// (connector.* is `bot reply` and its siblings).
// attachCallerIdentity tells the runtime which chat a call comes from: a bot's own commands (and
// every automation call that changes or runs one) by the session's tool token,
// which the runtime checks, and whether the CLI runs in an agent at all. Ids a caller could name
// are never sent as proof.
func attachCallerIdentity(rpcMethod string, params map[string]any, callerToolToken string, inAgent bool) {
	botMethod := botCallerMethod(rpcMethod)
	automation := automationStateMethods[rpcMethod]
	if !botMethod && !automation && !strings.HasPrefix(rpcMethod, "orchestration.") {
		return
	}
	if botMethod {
		delete(params, "callerSessionId")
	}
	if botMethod || automation {
		// The owner's methods refuse any agent; this is what the CLI can see of one.
		delete(params, "callerInAgentSession")
		if inAgent {
			params["callerInAgentSession"] = true
		}
	}
	delete(params, "callerToolToken")
	if callerToolToken != "" {
		params["callerToolToken"] = callerToolToken
	}
}

// readOnlyRunEnv is set by the runtime on a look-around run's token: the run only reads.
const readOnlyRunEnv = "ORCA_SESSION_READ_ONLY"

// readOnlyRunCommands: what a look-around run may run (Orca's bot-look-around-policy; the
// runtime holds the same line by method).
var readOnlyRunCommands = map[string]bool{
	"bot connectors": true, "bot list": true, "bot chats": true, "bot item list": true, "bot item show": true,
	"bot work list": true, "bot suggest": true, "automations list": true, "automations show": true,
	"repo list": true, "worktree ps": true, "worktree list": true, "worktree show": true,
}

// automationStateMethods change or run an automation: the runtime checks who asks.
var automationStateMethods = map[string]bool{
	"automation.create": true, "automation.update": true, "automation.delete": true,
	"automation.runNow": true, "automation.rerun": true, "automation.cancelRun": true, "automation.watchPr": true,
}

func botCallerMethod(method string) bool {
	return strings.HasPrefix(method, "bots.") || strings.HasPrefix(method, "connector.") || strings.HasPrefix(method, "webhooks.")
}

func joinCamelTail(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	var sb strings.Builder
	for i, part := range parts {
		c := kebabToCamel(part)
		if i == 0 {
			sb.WriteString(c)
		} else if len(c) > 0 {
			sb.WriteString(strings.ToUpper(c[:1]) + c[1:])
		}
	}
	return sb.String()
}

// webhookCLIParams names a hook and call the way webhooks.* take them.
func webhookCLIParams(p map[string]any) map[string]any {
	if v, ok := p["hook"]; ok {
		p["hookId"] = v
		delete(p, "hook")
	}
	if v, ok := p["call"]; ok {
		p["callId"] = v
		delete(p, "call")
	}
	return p
}
