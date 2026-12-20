package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire/acp"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire/claude"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire/codex"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire/pirpc"
)

// chatAgent is an agent CLI that can run a chat: how to drive it and what
// its pickers offer.
type chatAgent struct {
	id    string
	label string
	// signIn tells a person how to sign the CLI in.
	signIn    string
	newDriver func() agentwire.Driver
	// seed lists models before the CLI has been asked; nil when only the CLI knows.
	seed        func() agentwire.Catalog
	probe       func() agentwire.Probe
	parseModels func(stdout []byte) (agentwire.Catalog, error)
	// probeAnswersInline says the probe is a server that prints its answer
	// and keeps running, so it is stopped once the answer parses.
	probeAnswersInline bool
	// permissions are the modes a chat can run in, besides the agent's own.
	permissions []agentwire.Permission
	// fast says the agent has a fast mode at all.
	fast bool
}

// chatAgents are listed in Orca's launch order.
var chatAgents = []chatAgent{
	{
		id: "claude", label: "Claude", signIn: "Run `claude` in a terminal and use /login.",
		newDriver: claude.New, seed: claude.SeedCatalog, probe: claude.ModelProbe, parseModels: claude.ParseModels,
		probeAnswersInline: true,
		permissions:        []agentwire.Permission{agentwire.PermissionAsk, agentwire.PermissionAcceptEdits, agentwire.PermissionAuto, agentwire.PermissionFullAccess},
		fast:               true,
	},
	{
		id: "codex", label: "Codex", signIn: "Run `codex login` in a terminal.",
		newDriver: codex.New, seed: codex.SeedCatalog, probe: codex.ModelProbe, parseModels: codex.ParseModels,
		probeAnswersInline: true,
		permissions:        []agentwire.Permission{agentwire.PermissionAsk, agentwire.PermissionAuto, agentwire.PermissionFullAccess},
		fast:               true,
	},
	{
		id: "antigravity", label: "Antigravity", signIn: "Run `agy login` in a terminal.",
		newDriver: func() agentwire.Driver { return acp.New(acp.Antigravity) },
		probe:     func() agentwire.Probe { return acp.ModelProbe(acp.Antigravity) },
		parseModels: func(stdout []byte) (agentwire.Catalog, error) {
			return acp.ParseModels(acp.Antigravity, stdout)
		},
		permissions: []agentwire.Permission{agentwire.PermissionAsk, agentwire.PermissionAcceptEdits, agentwire.PermissionAuto, agentwire.PermissionFullAccess},
	},
	{
		id: "pi", label: "Pi", signIn: "Run `pi` in a terminal and use /login.",
		newDriver: pirpc.New, probe: pirpc.ModelProbe, parseModels: pirpc.ParseModels,
		probeAnswersInline: true,
	},
	{
		id: "omp", label: "OMP", signIn: "Run `omp` in a terminal and use /login.",
		newDriver: func() agentwire.Driver { return acp.New(acp.OMP) },
		probe:     func() agentwire.Probe { return acp.ModelProbe(acp.OMP) },
		parseModels: func(stdout []byte) (agentwire.Catalog, error) {
			return acp.ParseModels(acp.OMP, stdout)
		},
		permissions: []agentwire.Permission{agentwire.PermissionAsk, agentwire.PermissionFullAccess},
	},
}

func chatAgentFor(id string) *chatAgent {
	for i := range chatAgents {
		if chatAgents[i].id == id {
			return &chatAgents[i]
		}
	}
	return nil
}

// chatPermission reads a saved permission choice. Values older builds wrote
// name the Claude and Codex flags they once passed.
func chatPermission(raw string) agentwire.Permission {
	switch raw {
	case "ask", "default":
		return agentwire.PermissionAsk
	case "accept-edits", "acceptEdits":
		return agentwire.PermissionAcceptEdits
	case "auto":
		return agentwire.PermissionAuto
	case "full-access", "yolo", "bypassPermissions":
		return agentwire.PermissionFullAccess
	}
	return agentwire.PermissionOwn
}

// chatOptions are the choices a session's driver runs under.
func chatOptions(rec *persistedAgentSession) agentwire.Options {
	o := agentwire.Options{
		Cwd:           rec.WorktreePath,
		Model:         strings.TrimSpace(rec.Options["model"]),
		Effort:        strings.TrimSpace(rec.Options["effort"]),
		Permission:    chatPermission(rec.Options["permissionMode"]),
		AddDirs:       slices.Clone(rec.AddDirs),
		ResumeID:      rec.ProviderSessionID,
		ClientVersion: BuildVersion,
	}
	switch rec.Options["fastMode"] {
	case "true":
		on := true
		o.Fast = &on
	case "false":
		off := false
		o.Fast = &off
	}
	return o
}

// setSessionOption stores one pick of a chat; an empty value returns the
// choice to the agent. Codex's service tier is its fast mode.
func setSessionOption(rec *persistedAgentSession, key, value string) {
	value = strings.TrimSpace(value)
	switch key {
	case "model", "effort", "fastMode", "permissionMode":
	case "serviceTier":
		key = "fastMode"
		switch value {
		case "":
		case "default":
			value = "false"
		default:
			value = "true"
		}
	default:
		return
	}
	if value == "" {
		delete(rec.Options, key)
		return
	}
	if rec.Options == nil {
		rec.Options = make(map[string]string)
	}
	rec.Options[key] = value
}

// expandAgentBinaryHome accepts both home prefixes in saved overrides,
// whatever the host OS.
func expandAgentBinaryHome(path string) string {
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// resolveAgentBinary finds the program a chat with agent runs: the
// GORCA_<AGENT>_BIN override, the Command saved in settings, then wherever a
// terminal tab would find it.
func (m *agentSessionManager) resolveAgentBinary(agent string) (string, bool) {
	upper := strings.ToUpper(agent)
	if envOverride := expandAgentBinaryHome(strings.TrimSpace(os.Getenv("GORCA_" + upper + "_BIN"))); envOverride != "" {
		if filepath.IsAbs(envOverride) {
			if resolved := agenthooks.ResolveAbsoluteBinaryOverride(envOverride); resolved != "" {
				return resolved, true
			}
		} else if st, err := os.Stat(envOverride); err == nil && !st.IsDir() {
			return envOverride, true
		}
	}
	if m.server != nil {
		if store := m.server.catalog.currentStore(); store != nil {
			if raw, err := store.ReadRawDomain(context.Background(), "settings"); err == nil && len(raw) > 0 {
				var settings map[string]json.RawMessage
				if json.Unmarshal(raw, &settings) == nil {
					var cmdMap map[string]string
					if json.Unmarshal(settings["agentCommandByAgent"], &cmdMap) == nil {
						if custom := expandAgentBinaryHome(strings.TrimSpace(cmdMap[agent])); custom != "" {
							if lp, lErr := exec.LookPath(custom); lErr == nil {
								return lp, true
							}
							if st, sErr := os.Stat(custom); sErr == nil && !st.IsDir() {
								return custom, true
							}
						}
					}
				}
			}
		}
	}
	if path := terminalAgentExecutable(agent); path != "" {
		return path, true
	}
	return "", false
}

// lookPathIn finds an executable named name in the directories of pathList.
func lookPathIn(name, pathList string) string {
	if name == "" || pathList == "" {
		return ""
	}
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		if st, err := os.Stat(candidate); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0 {
			return candidate
		}
	}
	return ""
}

// shellEnvironment is what the user's login shell exports. A daemon the
// desktop app started inherits the session's bare environment, without the
// PATH and the keys the user's agents run with in a terminal.
type shellEnvironment struct {
	mu      sync.Mutex
	env     map[string]string
	readAt  time.Time
	reading chan struct{}
	// answered says the latest read got the shell's environment.
	answered bool
	// read stands in for the user's shell in a test.
	read func() map[string]string
}

// loginShellEnv is shared by everything that looks an agent up, so a chat, a
// terminal tab and Settings agree on which agents are installed.
var loginShellEnv shellEnvironment

const (
	shellEnvironmentTTL     = 10 * time.Minute
	shellEnvironmentTimeout = 10 * time.Second
	shellEnvironmentMarker  = "__GORCA_SHELL_ENV__"
)

// get returns the login shell's environment, reading it when it was never
// read or has gone stale. Windows processes already inherit the user's
// environment, so it reports none there; a test run stays off the
// developer's shell.
func (e *shellEnvironment) get() map[string]string {
	e.mu.Lock()
	read := e.read
	if runtime.GOOS == "windows" || (read == nil && testing.Testing()) {
		e.mu.Unlock()
		return nil
	}
	if read == nil {
		read = readLoginShellEnvironment
	}
	if e.env != nil && time.Since(e.readAt) < shellEnvironmentTTL {
		env := e.env
		e.mu.Unlock()
		return env
	}
	if wait := e.reading; wait != nil {
		e.mu.Unlock()
		<-wait
		e.mu.Lock()
		env := e.env
		e.mu.Unlock()
		return env
	}
	done := make(chan struct{})
	e.reading = done
	e.mu.Unlock()

	env := read()

	e.mu.Lock()
	e.answered = env != nil
	// A failed read keeps what an earlier one learned.
	if env != nil || e.env == nil {
		e.env = env
	}
	if e.env == nil {
		e.env = map[string]string{}
	}
	e.readAt = time.Now()
	e.reading = nil
	env = e.env
	e.mu.Unlock()
	close(done)
	return env
}

// refresh reads the login shell again, so a CLI installed since the last
// read is found. It returns Orca's reason the read failed, "none" when the
// shell answered.
func (e *shellEnvironment) refresh() string {
	e.mu.Lock()
	e.readAt = time.Time{}
	e.mu.Unlock()
	if e.get() == nil {
		return "no_shell"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.answered {
		return "spawn_error"
	}
	return "none"
}

// readLoginShellEnvironment runs the user's shell as an interactive login
// shell, as a terminal tab does, and reads back what it exports.
func readLoginShellEnvironment() map[string]string {
	shell := resolveTerminalShell("")
	if shell == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), shellEnvironmentTimeout)
	defer cancel()
	// The marker separates the environment from whatever the user's rc files print.
	cmd := exec.CommandContext(ctx, shell, "-ilc", `printf '%s' "`+shellEnvironmentMarker+`"; command env -0`)
	cmd.WaitDelay = time.Second
	configureDetachedRelayProcess(cmd)
	out, err := cmd.Output()
	_, body, found := bytes.Cut(out, []byte(shellEnvironmentMarker))
	if !found || (err != nil && len(body) == 0) {
		return nil
	}
	env := make(map[string]string)
	for _, entry := range bytes.Split(body, []byte{0}) {
		key, value, ok := bytes.Cut(entry, []byte{'='})
		if !ok || len(key) == 0 {
			continue
		}
		env[string(key)] = string(value)
	}
	return env
}

// chatChildShellEnv is the part of the login shell's environment a chat's
// provider starts with: everything but what describes the shell that printed it.
func chatChildShellEnv(shellEnv map[string]string) map[string]string {
	out := make(map[string]string, len(shellEnv))
	for key, value := range shellEnv {
		switch key {
		case "_", "PWD", "OLDPWD", "SHLVL", "TERM", "TERM_PROGRAM", "TERM_PROGRAM_VERSION", "TERM_SESSION_ID", "COLORTERM", "COLUMNS", "LINES":
			continue
		}
		if isInheritedOrcaIdentityKey(key) || slices.Contains(hostCredentialEnvKeys, key) {
			continue
		}
		out[key] = value
	}
	return out
}
