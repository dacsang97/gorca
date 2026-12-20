package orcadserver

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

var terminalAgentIDs = [...]string{"claude", "codex", "gemini", "opencode", "copilot", "cursor", "aider", "amp", "omp", "pi", "antigravity"}

// terminalAgentBinaryName is the program an agent is installed as.
func terminalAgentBinaryName(id string) string {
	switch id {
	case "cursor":
		return "cursor-agent"
	case "antigravity":
		return "agy"
	}
	return id
}

func terminalAgentExecutable(id string) string {
	bin := terminalAgentBinaryName(id)
	look := func(name string) string {
		if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
			return path
		}
		return ""
	}
	if override := strings.TrimSpace(os.Getenv("GORCA_" + strings.ToUpper(id) + "_BIN")); filepath.IsAbs(override) {
		if path := agenthooks.ResolveAbsoluteBinaryOverride(override); path != "" {
			return path
		}
	}
	if path := look(bin); path != "" {
		return path
	}
	// Desktop-launched daemons may not inherit the user's shell PATH.
	if runtime.GOOS != "windows" {
		if home, err := os.UserHomeDir(); err == nil {
			dirs := []string{".local/bin", ".npm-global/bin", ".bun/bin", ".cargo/bin", ".local/share/vite-plus/bin"}
			if id == "opencode" {
				dirs = append(dirs, ".opencode/bin")
			}
			for _, dir := range dirs {
				if path := look(filepath.Join(home, dir, bin)); path != "" {
					return path
				}
			}
		}
		for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			if path := look(filepath.Join(dir, bin)); path != "" {
				return path
			}
		}
	}
	// Version managers and custom prefixes are on the PATH only the user's shell sets up.
	return lookPathIn(bin, loginShellEnv.get()["PATH"])
}

func detectAgentExecutables() []map[string]any {
	out := make([]map[string]any, 0, len(terminalAgentIDs))
	for _, id := range terminalAgentIDs {
		if path := terminalAgentExecutable(id); path != "" {
			out = append(out, map[string]any{
				"id": id, "agent": id, "name": orcarpc.AgentCLIName(id), "path": path,
				"installed": true, "available": true, "launchPicks": agentLaunchSupport(id),
			})
		}
	}
	return out
}

// agentLaunchPicks is what the New Tab launcher chose for a terminal agent.
type agentLaunchPicks struct {
	Model    string `json:"model"`
	Effort   string `json:"effort"`
	FastMode bool   `json:"fastMode"`
	Prompt   string `json:"prompt"`
}

// tabAgentPromptEnv carries a launcher prompt to the agent's shell command.
const tabAgentPromptEnv = "GORCA_TAB_AGENT_PROMPT"

// claudeFastModeSettings is a settings file that turns on Claude Code's
// fast mode for one launch. A file, because the JSON it holds does not
// survive every shell's quoting on the way to a program's arguments.
func claudeFastModeSettings(dataRoot string) (string, error) {
	if dataRoot == "" {
		return "", errors.New("the daemon has no data folder")
	}
	path := filepath.Join(dataRoot, "agent-launch", "claude-fast-mode.json")
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if err := orcad.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return "", err
	}
	return path, orcad.WritePrivateFileAtomic(path, []byte(`{"fastMode":true}`+"\n"))
}

// agentPickArgs are the flags that start a terminal agent on picks. A pick
// the agent has no flag for is left out: the tab still opens. fastSettings
// is the file of claudeFastModeSettings.
func agentPickArgs(agent string, picks agentLaunchPicks, fastSettings string) []string {
	var args []string
	add := func(value string, flag ...string) {
		if value != "" {
			args = append(args, flag...)
		}
	}
	switch agent {
	case "claude":
		add(picks.Model, "--model", picks.Model)
		add(picks.Effort, "--effort", picks.Effort)
		if picks.FastMode {
			args = append(args, "--settings", fastSettings)
		}
	case "codex":
		add(picks.Model, "--model", picks.Model)
		add(picks.Effort, "-c", "model_reasoning_effort="+picks.Effort)
		if picks.FastMode {
			args = append(args, "-c", "service_tier=fast")
		}
	case "omp", "pi":
		add(picks.Model, "--model", picks.Model)
		add(picks.Effort, "--thinking", picks.Effort)
	case "antigravity":
		add(picks.Model, "--model", picks.Model)
		add(picks.Effort, "--effort", picks.Effort)
	default:
		if flag := agentModelFlag[agent]; flag != "" {
			add(picks.Model, flag, picks.Model)
		}
	}
	return args
}

// agentLaunchSupport says which launcher picks a terminal tab can start
// agent on, so a client offers only those.
func agentLaunchSupport(agent string) map[string]bool {
	_, _, prompt := agentPromptFlags(agent)
	return map[string]bool{
		"model":    len(agentPickArgs(agent, agentLaunchPicks{Model: "m"}, "")) > 0,
		"effort":   len(agentPickArgs(agent, agentLaunchPicks{Effort: "e"}, "")) > 0,
		"fastMode": len(agentPickArgs(agent, agentLaunchPicks{FastMode: true}, "")) > 0,
		"prompt":   prompt,
	}
}

// agentPromptFlags says how agent takes an opening prompt on its command line.
func agentPromptFlags(agent string) (before, after string, ok bool) {
	if agent == "antigravity" {
		return "--prompt-interactive", "", true
	}
	spec, ok := agentPromptArgs[agent]
	return spec.before, spec.after, ok
}

// pickedAgentCommand is detectedAgentCommand with the launcher's picks. The
// prompt travels in the environment, as data, like the executable's path.
// dataRoot is where the daemon keeps its files.
func pickedAgentCommand(agent string, picks agentLaunchPicks, shell string, env map[string]string, dataRoot string) (string, string, map[string]string, *orcarpc.RPCError) {
	command, shell, env := detectedAgentCommand(agent, shell, env)
	picks.Prompt = strings.TrimSpace(picks.Prompt)
	if picks == (agentLaunchPicks{}) {
		return command, shell, env, nil
	}
	// Every pick is quoted for the shell below; only what no quoting carries is refused.
	for _, value := range []string{picks.Model, picks.Effort} {
		if strings.ContainsFunc(value, unicode.IsControl) {
			return "", "", nil, rpcError("invalid_argument", "The model or effort contains unsupported characters")
		}
	}
	fastSettings := ""
	if picks.FastMode && agent == "claude" {
		path, err := claudeFastModeSettings(dataRoot)
		if err != nil {
			return "", "", nil, rpcError("runtime_error", "Could not prepare fast mode: "+err.Error())
		}
		fastSettings = path
	}
	_, dialect := ResolvePTYStartupShell(shell)
	parts := []string{command}
	for _, arg := range agentPickArgs(agent, picks, fastSettings) {
		parts = append(parts, QuoteStartupArg(arg, dialect))
	}
	if picks.Prompt != "" {
		before, after, ok := agentPromptFlags(agent)
		if !ok {
			return "", "", nil, rpcError("invalid_argument", orcarpc.AgentCLIName(agent)+" can't be started with a prompt. Start it, then type the prompt.")
		}
		if dialect == StartupShellCmd {
			return "", "", nil, rpcError("unsupported", "Starting an agent with a prompt needs PowerShell on Windows")
		}
		if before != "" {
			parts = append(parts, QuoteStartupArg(before, dialect))
		}
		if after != "" {
			// Quoted: Windows PowerShell drops a bare -- before native commands.
			parts = append(parts, "'"+after+"'")
		}
		if dialect == StartupShellPowerShell {
			parts = append(parts, "$env:"+tabAgentPromptEnv)
		} else {
			parts = append(parts, `"$`+tabAgentPromptEnv+`"`)
		}
		if env == nil {
			env = make(map[string]string, 1)
		}
		env[tabAgentPromptEnv] = picks.Prompt
	}
	return strings.Join(parts, " "), shell, env, nil
}

// Pass the resolved executable as data, not as text embedded in shell code.
// An explicitly supplied shell/command stays under the caller's control.
func detectedAgentCommand(id, shell string, env map[string]string) (string, string, map[string]string) {
	if shell != "" {
		return id, shell, env
	}
	for _, known := range terminalAgentIDs {
		if known != id {
			continue
		}
		if path := terminalAgentExecutable(id); path != "" {
			if env == nil {
				env = make(map[string]string, 1)
			}
			env["GORCA_TAB_AGENT_EXEC"] = path
			if runtime.GOOS == "windows" {
				if ps, err := exec.LookPath("powershell.exe"); err == nil {
					return `& $env:GORCA_TAB_AGENT_EXEC`, ps, env
				}
				return `"%GORCA_TAB_AGENT_EXEC%"`, "", env
			}
			return `"$GORCA_TAB_AGENT_EXEC"`, "", env
		}
		break
	}
	return id, shell, env
}
