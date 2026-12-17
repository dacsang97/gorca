package orcadserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

var terminalAgentIDs = [...]string{"claude", "codex", "gemini", "opencode", "copilot", "cursor", "aider", "amp", "omp", "pi", "antigravity"}

func terminalAgentExecutable(id string) string {
	bin := id
	switch id {
	case "cursor":
		bin = "cursor-agent"
	case "antigravity":
		bin = "agy"
	}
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
			for _, dir := range []string{".local/bin", ".npm-global/bin", ".bun/bin", ".cargo/bin"} {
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
	return ""
}

func detectAgentExecutables() []map[string]any {
	out := make([]map[string]any, 0, len(terminalAgentIDs))
	for _, id := range terminalAgentIDs {
		if path := terminalAgentExecutable(id); path != "" {
			out = append(out, map[string]any{
				"id": id, "agent": id, "name": orcarpc.AgentCLIName(id), "path": path,
				"installed": true, "available": true,
			})
		}
	}
	return out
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
