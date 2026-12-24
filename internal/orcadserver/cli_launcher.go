package orcadserver

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	// WindowsCLILauncherConfigFilename is read by the native Windows CLI to resolve the profile.
	WindowsCLILauncherConfigFilename = "gorca-launcher.cfg"
	retiredLauncherSuffix            = ".retired"
)

var inheritedIdentityExactVars = []string{
	"GORCA_DEV_PROFILE",
	"GORCA_CLI_COMMAND", "GORCA_CLI_BIN_DIR", "GORCA_CLI_MULTICALL", "ORCA_CLI_MULTICALL",
	"GORCA_PROFILE", "GORCA_USER_DATA_PATH", "GORCA_USER_DATA", "GORCA_GO_ORCAD_PROFILE",
	"GORCA_ENVIRONMENT", "GORCA_PAIRING_CODE", "GORCA_REMOTE_PAIRING", "GORCA_TERMINAL_HANDLE", "GORCA_WORKTREE_ID", "GORCA_PANE_KEY", "GORCA_AGENT_SESSION_ID", "GORCA_AGENT_SESSION_TOOL_TOKEN",
	"GORCA_RUNTIME_SOURCE_ID", "GORCA_RUNTIME_SOURCE_PROFILE_PATH", "GORCA_RUNTIME_SOURCE_INCARNATION",
	"ORCA_TERMINAL_HANDLE",
	"ORCA_TERMINAL_TOKEN",
	"ORCA_PANE_KEY",
	"ORCA_TAB_ID",
	"ORCA_WORKTREE_ID",
	"ORCA_AGENT_LAUNCH_TOKEN",
	"CLAUDE_HOOK_PLUGIN_DIR_ENV",
	"ORCA_AGENT_SESSION_ID",
	"ORCA_STRUCTURED_SESSION",
	"ORCA_AGENT_SESSION_SPAWN_TOKEN",
	"ORCA_AGENT_SESSION_TOOL_TOKEN",
	"ORCA_WORKSPACE_ID",
	"ORCA_PROJECT_GROUP_ID",
	"ORCA_WORKSPACE_ROOT",
	"ORCA_BOT_TOOLS_TOKEN",
	"ORCA_MCP_TOKEN",
	"ORCA_ENVIRONMENT",
	"ORCA_PAIRING_CODE",
	"ORCA_REMOTE_PAIRING",
	"ORCA_INSTANCE_ID",
	"ORCA_RUNTIME_SOURCE_ID",
	"ORCA_RUNTIME_SOURCE_INCARNATION",
	"ORCA_RUNTIME_SOURCE_PROFILE_PATH",
	"ORCA_ENABLE_GIT_ATTRIBUTION",
	"ORCA_GIT_COMMIT_TRAILER",
	"ORCA_GH_PR_FOOTER",
	"ORCA_GH_ISSUE_FOOTER",
	"ORCA_ATTRIBUTION_SHIM_DIR",
	"ORCA_REAL_GIT",
	"ORCA_REAL_GH",
	"ORCA_ATTRIBUTION_BYPASS",
	"ORCA_PI_STATUS_OWNED",
	"ORCA_PRIME_AGENT_STATUS_OWNED",
	agenthooks.EnvHookAuth,
	agenthooks.EnvHookDiscovery,
	agenthooks.EnvHookHelper,
	agenthooks.EnvPiOwnerPID,
	agenthooks.EnvOmpOwnerPID,
}

// Delete host integration credentials from the inherited environment, not from explicit overrides.
var hostCredentialEnvKeys = []string{
	"ORCA_AZURE_DEVOPS_TOKEN",
	"ORCA_AZURE_DEVOPS_PAT",
	"ORCA_AZURE_DEVOPS_ACCESS_TOKEN",
	"ORCA_GITEA_TOKEN",
	"ORCA_BITBUCKET_ACCESS_TOKEN",
	"ORCA_BITBUCKET_API_TOKEN",
}

var inheritedIdentityPrefixes = []string{
	"ORCA_SCRUB_SAFE_",
	"ORCA_AGENT_HOOK_",
	"ORCA_AGENT_TEAMS_",
	"ORCA_ORCHESTRATION_COMPATIBILITY_",
	"GORCA_AGENT_HOOK_",
}

// ScrubInheritedOrcaEnv removes inherited terminal/session/runtime-source environment variables
// from the daemon's own process environment so child shells and agents never inherit a parent desktop's pane.
func ScrubInheritedOrcaEnv() {
	for _, k := range inheritedIdentityExactVars {
		_ = os.Unsetenv(k)
	}
	for _, entry := range os.Environ() {
		name, _, ok := strings.Cut(entry, "=")
		if ok && isInheritedOrcaIdentityKey(name) {
			_ = os.Unsetenv(name)
		}
	}
}

func isInheritedOrcaIdentityKey(name string) bool {
	if name == "" {
		return false
	}
	upper := strings.ToUpper(strings.TrimSpace(name))
	for _, exact := range inheritedIdentityExactVars {
		if strings.EqualFold(upper, exact) {
			return true
		}
	}
	for _, pref := range inheritedIdentityPrefixes {
		if strings.HasPrefix(upper, pref) {
			return true
		}
	}
	return false
}

// PrepareProfileCLILauncher materializes the profile-scoped `gorca` CLI launcher inside `<userDataRoot>/cli/gorca-bin`
// (`gorca` mode 0700 on Unix, plus `gorca-ide` on Linux; native `gorca.exe` + `gorca-launcher.cfg` with `.retired`
// locked-image rotation on Windows) and prepares the POSIX Zsh startup wrapper so login/interactive shells keep
// `<userDataRoot>/cli/gorca-bin` first on PATH even after `/etc/zprofile` (`path_helper`) or user rc files run.
func PrepareProfileCLILauncher(userDataRoot, explicitCliBinary string) (string, error) {
	return prepareProfileCLI(userDataRoot, explicitCliBinary, false)
}

func prepareProfileCLI(userDataRoot, explicitCliBinary string, dev bool) (string, error) {
	name := "gorca"
	if dev {
		name = "gorca-dev"
	}
	if strings.TrimSpace(userDataRoot) == "" {
		return "", errors.New("orcad: userDataRoot is required for CLI launcher")
	}
	absRoot, err := filepath.Abs(userDataRoot)
	if err != nil {
		return "", err
	}
	targetBin := explicitCliBinary
	if !dev || targetBin == "" {
		targetBin, err = resolveNativeCLIBinary(explicitCliBinary)
	}
	if err != nil {
		return "", err
	}
	binDir := filepath.Join(absRoot, "cli", "gorca-bin")
	if err := orcad.EnsurePrivateDir(filepath.Join(absRoot, "cli")); err != nil {
		return "", err
	}
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		return prepareWindowsCLILauncher(absRoot, binDir, targetBin, name)
	}
	if err := preparePosixZshStartupWrapper(absRoot); err != nil {
		return "", err
	}
	if err := prepareAgentCLIAlias(absRoot, targetBin, name); err != nil {
		return "", err
	}
	return prepareUnixCLILauncher(absRoot, binDir, targetBin, name)
}

func resolveNativeCLIBinary(explicit string) (string, error) {
	exeName := "gorca"
	if runtime.GOOS == "windows" {
		exeName = "gorca.exe"
	}
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		if abs, err := filepath.Abs(trimmed); err == nil {
			if st, sErr := os.Stat(abs); sErr == nil && st.Mode().IsRegular() {
				// If caller passed `gorcad[.exe]` and a sibling `gorca[.exe]` sits next to it
				// (without an explicit `GORCA_CLI_BIN` override), prefer the slim standalone CLI.
				base := strings.ToLower(strings.TrimSuffix(filepath.Base(abs), ".exe"))
				if base == "gorcad" && orcad.CLIBinaryOverride() == "" {
					sibling := filepath.Join(filepath.Dir(abs), exeName)
					if sibSt, sibErr := os.Stat(sibling); sibErr == nil && sibSt.Mode().IsRegular() {
						return sibling, nil
					}
				}
				return abs, nil
			}
		}
	}
	if envBin := orcad.CLIBinaryOverride(); envBin != "" {
		if abs, err := filepath.Abs(envBin); err == nil {
			if st, sErr := os.Stat(abs); sErr == nil && st.Mode().IsRegular() {
				return abs, nil
			}
		}
	}
	selfExe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, rErr := filepath.EvalSymlinks(selfExe); rErr == nil {
		selfExe = resolved
	}
	exeDir := filepath.Dir(selfExe)
	candidates := []string{
		filepath.Join(exeDir, exeName),
		filepath.Join(exeDir, "bin", exeName),
		filepath.Join(exeDir, "..", "Resources", "bin", exeName),
	}
	for _, cand := range candidates {
		if st, sErr := os.Stat(cand); sErr == nil && st.Mode().IsRegular() {
			if abs, aErr := filepath.Abs(cand); aErr == nil {
				return abs, nil
			}
			return cand, nil
		}
	}
	return selfExe, nil
}

func prepareUnixCLILauncher(userDataRoot, binDir, targetBin, name string) (string, error) {
	script := unixLauncher(targetBin, userDataRoot, name)
	names := []string{name}
	if runtime.GOOS == "linux" {
		names = append(names, name+"-ide")
	}
	for _, name := range names {
		dst := filepath.Join(binDir, name)
		cur, err := os.ReadFile(dst)
		if err != nil || string(cur) != script {
			if err := writeExecutableAtomic(dst, []byte(script), 0o700); err != nil {
				return "", err
			}
		}
		if err := os.Chmod(dst, 0o700); err != nil {
			return "", err
		}
	}
	return filepath.Join(binDir, name), nil
}

// agentCLIAliasDir holds `orca`, this profile's CLI under Orca's name. Only agent sessions get it
// on PATH: imported bots' notes and skills say `orca …`, which must not reach an installed Orca.
// Terminals keep the user's own `orca`.
func agentCLIAliasDir(userDataRoot string) string {
	return filepath.Join(userDataRoot, "cli", "agent-bin")
}

// prepareAgentCLIAlias writes the alias. A login shell can still put another `orca` ahead of it;
// Orca's own macOS launcher then runs ORCA_CLI_COMMAND, the session's CLI.
func prepareAgentCLIAlias(userDataRoot, targetBin, name string) error {
	dir := agentCLIAliasDir(userDataRoot)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	dst, script := filepath.Join(dir, "orca"), unixLauncher(targetBin, userDataRoot, name)
	if cur, err := os.ReadFile(dst); err != nil || string(cur) != script {
		if err := writeExecutableAtomic(dst, []byte(script), 0o700); err != nil {
			return err
		}
	}
	return os.Chmod(dst, 0o700)
}

// BuildUnixCLILauncherScript generates the POSIX profile-scoped `gorca` launcher script.
func BuildUnixCLILauncherScript(targetBin, userDataRoot string) string {
	return unixLauncher(targetBin, userDataRoot, "gorca")
}

func unixLauncher(targetBin, userDataRoot, name string) string {
	profileKey := "GORCA_PROFILE"
	if name == "gorca-dev" {
		profileKey = "GORCA_DEV_PROFILE"
	}
	return fmt.Sprintf(`#!/bin/sh
set -eu
export %s=%s
export GORCA_CLI_COMMAND=%s
export GORCA_CLI_MULTICALL=1
unset NODE_OPTIONS NODE_REPL_EXTERNAL_MODULE ELECTRON_RUN_AS_NODE
exec %s "$@"
`, profileKey, quotePosixShellWord(userDataRoot), quotePosixShellWord(name), quotePosixShellWord(targetBin))
}

func quotePosixShellWord(val string) string {
	if val == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(val, "'", `'"'"'`) + "'"
}

func prepareWindowsCLILauncher(userDataRoot, binDir, sourceBin, name string) (string, error) {
	removeRetiredWindowsLaunchers(binDir)
	dst := filepath.Join(binDir, name+".exe")
	linkedTestBin := false
	if strings.HasSuffix(strings.ToLower(sourceBin), ".test.exe") {
		if _, statErr := os.Stat(dst); errors.Is(statErr, os.ErrNotExist) {
			if os.Link(sourceBin, dst) == nil {
				linkedTestBin = true
			}
		} else if statErr == nil {
			if srcInfo, err1 := os.Stat(sourceBin); err1 == nil {
				if dstInfo, err2 := os.Stat(dst); err2 == nil && os.SameFile(srcInfo, dstInfo) {
					linkedTestBin = true
				}
			}
		}
	}
	if !linkedTestBin {
		binBytes, err := os.ReadFile(sourceBin)
		if err != nil {
			return "", err
		}
		curBytes, curErr := os.ReadFile(dst)
		if curErr != nil || !bytes.Equal(curBytes, binBytes) {
			if wErr := writeExecutableAtomic(dst, binBytes, 0o700); wErr != nil {
				// Windows locks running .exe images against overwrite/delete, but allows renaming them aside.
				var rnd [8]byte
				_, _ = rand.Read(rnd[:])
				retiredPath := fmt.Sprintf("%s.%s%s", dst, hex.EncodeToString(rnd[:]), retiredLauncherSuffix)
				if rErr := os.Rename(dst, retiredPath); rErr != nil && !errors.Is(rErr, os.ErrNotExist) {
					return "", fmt.Errorf("retire locked gorca launcher: %w (after %v)", rErr, wErr)
				}
				if wErr2 := writeExecutableAtomic(dst, binBytes, 0o700); wErr2 != nil {
					return "", wErr2
				}
			}
		}
	}
	cfgPath := filepath.Join(binDir, WindowsCLILauncherConfigFilename)
	cfgBody := fmt.Sprintf("node=%s\ncli=%s\nuser-data=%s\n", dst, dst, userDataRoot)
	if curCfg, cErr := os.ReadFile(cfgPath); cErr != nil || string(curCfg) != cfgBody {
		if err := orcad.WritePrivateFileAtomic(cfgPath, []byte(cfgBody)); err != nil {
			return "", err
		}
	}
	return dst, nil
}

func removeRetiredWindowsLaunchers(binDir string) {
	entries, err := os.ReadDir(binDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		name := ent.Name()
		if (strings.HasPrefix(strings.ToLower(name), "gorca.exe.") || strings.HasPrefix(strings.ToLower(name), "gorca-dev.exe.") || strings.HasPrefix(strings.ToLower(name), "orca.exe.")) && strings.HasSuffix(strings.ToLower(name), retiredLauncherSuffix) {
			_ = os.Remove(filepath.Join(binDir, name))
		}
	}
}

func writeExecutableAtomic(path string, content []byte, perm os.FileMode) error {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmp := fmt.Sprintf("%s.tmp.%s", path, hex.EncodeToString(rnd[:]))
	if err := os.WriteFile(tmp, content, perm); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmp, perm)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

const posixPathRestoreSnippet = `if [ -n "${ORCA_CLI_BIN_DIR:-}" ]; then
  case "${PATH:-}" in
    "$ORCA_CLI_BIN_DIR"|"$ORCA_CLI_BIN_DIR":*) ;;
    *) export PATH="$ORCA_CLI_BIN_DIR${PATH:+:$PATH}" ;;
  esac
fi`

func preparePosixZshStartupWrapper(userDataRoot string) error {
	wrapDir := filepath.Join(userDataRoot, "cli", "zsh-wrapper")
	if err := orcad.EnsurePrivateDir(wrapDir); err != nil {
		return err
	}
	zshenv := `# Gorca profile-scoped zsh startup wrapper
__gorca_deferred_path_restore() {
  builtin emulate -L zsh
  precmd_functions=(${precmd_functions:#__gorca_deferred_path_restore})
  ` + strings.ReplaceAll(posixPathRestoreSnippet, "\n", "\n  ") + `
  builtin unfunction __gorca_deferred_path_restore
}
__gorca_mark_prompt() {
  local code=$?
  builtin emulate -L zsh
  if ! zle; then
    builtin printf '\e]133;D;%d\a' $code
  fi
  [[ -o promptpercent ]] || return
  local start=$'%{\e]133;A;cl=line;redraw=1\a%}' input=$'%{\e]133;B\a%}'
  local continuation=$'%{\e]133;P;k=s\a%}'
  if [[ $PS1 != *$'\e]133;'* ]]; then
    PS1=$start${PS1//$'\n'/$'\n'$continuation}$input
  fi
  [[ $PS2 == *$'\e]133;'* ]] || PS2=$continuation$PS2$input
}
__gorca_command_start() {
  builtin printf '\e]133;C\a'
}
__gorca_install_zle_keys() {
  # The terminal sends xterm's modified arrows. Bind them in ZLE rather
  # than translating terminal input: full-screen apps may need the raw chord.
  local keymap left=$'\e[1;3D' right=$'\e[1;3C'
  for keymap in emacs viins vicmd main; do
    if [[ $(builtin bindkey -M "$keymap" "$left" 2>/dev/null) == *' undefined-key' ]]; then
      builtin bindkey -M "$keymap" "$left" backward-word
    fi
    if [[ $(builtin bindkey -M "$keymap" "$right" 2>/dev/null) == *' undefined-key' ]]; then
      # Stop at the end of the next word so autosuggestions take the word,
      # not just the leading space (Zsh's forward-word can stop there).
      builtin bindkey -M "$keymap" "$right" emacs-forward-word
    fi
  done
}
__gorca_install_prompt_marks() {
  builtin emulate -L zsh
  [[ -o interactive ]] || return
  # macOS GUI launches can leave ZLE editing UTF-8 as individual bytes.
  # Wait for the user's startup files before supplying a character locale.
  if [[ $OSTYPE == darwin* && -z ${LC_ALL:-}${LC_CTYPE:-}${LANG:-} ]]; then
    export LC_CTYPE=UTF-8
  fi
  builtin autoload -Uz add-zsh-hook
  add-zsh-hook -d precmd __gorca_install_prompt_marks
  __gorca_install_zle_keys
  builtin unfunction __gorca_install_zle_keys
  add-zsh-hook precmd __gorca_mark_prompt
  add-zsh-hook preexec __gorca_command_start
  __gorca_mark_prompt
}
builtin typeset -gi __p9k_force_term_shell_integration=1
builtin typeset -ga precmd_functions
precmd_functions+=(__gorca_deferred_path_restore __gorca_install_prompt_marks)
if [[ -n "${ORCA_ORIGINAL_ZDOTDIR:-}" ]]; then
  export ZDOTDIR="$ORCA_ORIGINAL_ZDOTDIR"
  unset ORCA_ORIGINAL_ZDOTDIR
else
  unset ZDOTDIR
fi
if [[ -f "${ZDOTDIR:-$HOME}/.zshenv" ]]; then
  source "${ZDOTDIR:-$HOME}/.zshenv"
fi
` + posixPathRestoreSnippet + "\n"

	p := filepath.Join(wrapDir, ".zshenv")
	if cur, err := os.ReadFile(p); err != nil || string(cur) != zshenv {
		if err := orcad.WritePrivateFileAtomic(p, []byte(zshenv)); err != nil {
			return err
		}
	}
	return nil
}

// ChildEnvParams configures environment stamping for PTY shells and structured agent children.
type ChildEnvParams struct {
	UserDataRoot      string
	LauncherPath      string
	InstallationID    string
	RuntimeID         string
	TerminalHandle    string
	WorktreeID        string
	StructuredSession bool
	AgentSessionID    string
	SpawnToken        string
	// ToolToken is the session's own tool token (ORCA_AGENT_SESSION_TOOL_TOKEN): what its orca CLI
	// calls carry so orcad knows which chat asks. Given here, never through ExtraEnv (which drops
	// every inherited Orca identity variable, this one included).
	ToolToken         string
	ShellOverride     string
	Command           string
	HookAuth          string
	HookDiscoveryPath string
	HookHelperPath    string
	ExtraEnv          map[string]string
}

// BuildChildProcessEnv constructs the child environment map and deletion list for PTY or agent spawns,
// guaranteeing `<UserDataRoot>/cli/gorca-bin` is prepended FIRST on `PATH` and `ORCA_CLI_COMMAND` + runtime source
// fence variables are stamped cleanly.
func BuildChildProcessEnv(p ChildEnvParams) (map[string]string, []string) {
	env := make(map[string]string, len(p.ExtraEnv)+12)
	// Fig/Amazon Q wrapper markers belong to the parent terminal, not a fresh pane.
	toDelete := slices.Concat(inheritedIdentityExactVars, hostCredentialEnvKeys, []string{"ORCA_USER_DATA_PATH", "ORCA_USER_DATA", "Q_TERM", "Q_TERM_TMUX", "QTERM_SESSION_ID"})
	for k, v := range p.ExtraEnv {
		if isInheritedOrcaIdentityKey(k) {
			continue
		}
		if runtime.GOOS == "windows" && !p.StructuredSession {
			switch key := strings.ToUpper(k); key {
			case "TERM", "COLORTERM", "NO_COLOR":
				k = key
			}
		}
		env[k] = v
	}

	pathKey, basePath := resolveInheritedPath(env)
	if p.LauncherPath != "" {
		binDir := filepath.Dir(p.LauncherPath)
		if p.StructuredSession && p.UserDataRoot != "" && runtime.GOOS != "windows" {
			basePath = PrependDirToPath(agentCLIAliasDir(p.UserDataRoot), basePath)
		}
		env[pathKey] = PrependDirToPath(binDir, basePath)
		env["GORCA_CLI_COMMAND"] = p.LauncherPath
		env["ORCA_CLI_COMMAND"] = p.LauncherPath
		if runtime.GOOS != "windows" {
			env["GORCA_CLI_BIN_DIR"] = binDir
			env["ORCA_CLI_BIN_DIR"] = binDir
		}
		if _, hasBrowser := env["BROWSER"]; !hasBrowser && os.Getenv("BROWSER") == "" {
			env["BROWSER"] = p.LauncherPath
		}
	}
	if p.UserDataRoot != "" {
		if strings.TrimSuffix(filepath.Base(p.LauncherPath), ".exe") == "gorca-dev" {
			env["GORCA_DEV_PROFILE"] = p.UserDataRoot
		} else {
			env["GORCA_PROFILE"] = p.UserDataRoot
		}
		env["ORCA_RUNTIME_SOURCE_PROFILE_PATH"] = p.UserDataRoot
	}
	if p.InstallationID != "" {
		env["ORCA_RUNTIME_SOURCE_ID"] = p.InstallationID
	}
	if p.RuntimeID != "" {
		env["ORCA_RUNTIME_SOURCE_INCARNATION"] = p.RuntimeID
	}
	if p.StructuredSession {
		env["ORCA_STRUCTURED_SESSION"] = "1"
		if p.AgentSessionID != "" {
			env["ORCA_AGENT_SESSION_ID"] = p.AgentSessionID
		}
		if p.SpawnToken != "" {
			env["ORCA_AGENT_SESSION_SPAWN_TOKEN"] = p.SpawnToken
		}
		if p.ToolToken != "" {
			env["ORCA_AGENT_SESSION_TOOL_TOKEN"] = p.ToolToken
		}
		env["ORCA_ENVIRONMENT"] = ""
		env["ORCA_PAIRING_CODE"] = ""
		env["ORCA_REMOTE_PAIRING"] = ""
	} else {
		// The new PTY advertises its own capabilities, not those of the
		// launcher or a detached worker that may predate this runtime.
		if _, explicit := env["TERM"]; !explicit {
			env["TERM"] = "xterm-256color"
		}
		if _, explicit := env["COLORTERM"]; !explicit {
			env["COLORTERM"] = "truecolor"
		}
		// Drop stale worker settings. Honor the runtime's color opt-out unless
		// it came from a dumb terminal, where disabling color is only useful
		// for the launcher. Per-pane overrides and shell startup still win.
		toDelete = append(toDelete, "NO_COLOR")
		if _, explicit := env["NO_COLOR"]; !explicit && os.Getenv("TERM") != "dumb" {
			if value, ok := os.LookupEnv("NO_COLOR"); ok {
				env["NO_COLOR"] = value
			}
		}
		if p.TerminalHandle != "" {
			env["ORCA_TERMINAL_HANDLE"] = p.TerminalHandle
		}
		if p.WorktreeID != "" {
			env["ORCA_WORKSPACE_ID"] = p.WorktreeID
			env["ORCA_WORKTREE_ID"] = p.WorktreeID
		}
		if p.HookAuth != "" && p.HookDiscoveryPath != "" {
			env[agenthooks.EnvHookAuth] = p.HookAuth
			env[agenthooks.EnvHookDiscovery] = p.HookDiscoveryPath
			if p.HookHelperPath != "" {
				env[agenthooks.EnvHookHelper] = p.HookHelperPath
			}
		}
		if runtime.GOOS == "windows" && p.Command == "" && p.UserDataRoot != "" {
			setGitBashReadlineDefaults(p.UserDataRoot, p.ShellOverride, env)
		}
		// Keep zsh login/interactive shells restoring ORCA_CLI_BIN_DIR even when /etc/zprofile runs path_helper.
		// Callers pass the resolved terminal shell, not the inherited $SHELL.
		if runtime.GOOS != "windows" && p.Command == "" && p.UserDataRoot != "" {
			if filepath.Base(p.ShellOverride) == "zsh" {
				wrapDir := filepath.Join(p.UserDataRoot, "cli", "zsh-wrapper")
				if st, err := os.Stat(wrapDir); err == nil && st.IsDir() {
					origZdot := env["ZDOTDIR"]
					if origZdot == "" {
						origZdot = os.Getenv("ZDOTDIR")
					}
					if origZdot != "" && origZdot != wrapDir {
						env["ORCA_ORIGINAL_ZDOTDIR"] = origZdot
					}
					env["ZDOTDIR"] = wrapDir
				}
			}
		}
	}
	return env, toDelete
}

// Git for Windows enables a full-screen visual bell in /etc/inputrc. Keep its
// bindings, but don't invert the pane on Backspace at an empty Bash prompt.
func setGitBashReadlineDefaults(root, shell string, env map[string]string) {
	canon, _ := orcad.CanonicalizeWindowsShellOverride(shell)
	if canon == orcad.WindowsShellGitBash || canon == "bash.exe" {
		shell = orcad.ResolveGitBashPath()
	}
	if !orcad.IsGitForWindowsBashPath(shell) || os.Getenv("INPUTRC") != "" {
		return
	}

	// Readline normally prefers the user's file over /etc/inputrc.
	home, profile := os.Getenv("HOME"), os.Getenv("USERPROFILE")
	for key, value := range env {
		switch {
		case strings.EqualFold(key, "INPUTRC"):
			return
		case strings.EqualFold(key, "HOME"):
			home = value
		case strings.EqualFold(key, "USERPROFILE"):
			profile = value
		}
	}
	if home == "" {
		home = profile
	}
	if !filepath.IsAbs(home) {
		return
	}
	if _, err := os.Stat(filepath.Join(home, ".inputrc")); !errors.Is(err, os.ErrNotExist) {
		return
	}

	const defaults = "$include /etc/inputrc\n$if Bash\nset bell-style none\n$endif\n"
	path := filepath.Join(root, "cli", "git-bash.inputrc")
	if cur, err := os.ReadFile(path); err != nil || string(cur) != defaults {
		if err := orcad.WritePrivateFileAtomic(path, []byte(defaults)); err != nil {
			return // A read-only profile must not prevent shell startup.
		}
	}
	env["INPUTRC"] = filepath.ToSlash(path)
}

func resolveInheritedPath(overrides map[string]string) (string, string) {
	if runtime.GOOS == "windows" {
		for k, v := range overrides {
			if strings.EqualFold(k, "PATH") {
				return k, v
			}
		}
		for _, entry := range os.Environ() {
			k, v, ok := strings.Cut(entry, "=")
			if ok && strings.EqualFold(k, "PATH") {
				return k, v
			}
		}
		return "Path", ""
	}
	if v, ok := overrides["PATH"]; ok {
		return "PATH", v
	}
	return "PATH", os.Getenv("PATH")
}

// PrependDirToPath places `firstDir` strictly at index 0 of `rawPath`, stripping empty and duplicate entries.
func PrependDirToPath(firstDir, rawPath string) string {
	sep := string(os.PathListSeparator)
	parts := strings.Split(rawPath, sep)
	out := make([]string, 0, 1+len(parts))
	if strings.TrimSpace(firstDir) != "" {
		out = append(out, firstDir)
	}
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		if pathsEqualForEnv(seg, firstDir) {
			continue
		}
		out = append(out, seg)
	}
	return strings.Join(out, sep)
}

func pathsEqualForEnv(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}
