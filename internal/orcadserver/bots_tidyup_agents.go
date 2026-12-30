package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// A tidy-up is a fresh, reply-only print run. Never start a chat relay, inherit
// its permissions, or pass bot files, a tool token or the prompt on the command line.
var tidyUpAgentRun = func(ctx context.Context, bin, agent string, launch *botLaunch, prompt string) (string, error) {
	dir, err := os.MkdirTemp(tidyUpTempBase(), "orca-tidy-up-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if err := orcad.EnsurePrivateDir(dir); err != nil {
		return "", err
	}
	cwd := filepath.Join(dir, "work")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		return "", err
	}
	args, err := tidyUpArgs(agent, launch)
	if err != nil {
		return "", err
	}
	env, err := tidyUpEnv(agent, dir)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, tidyUpRunTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir, cmd.Env = cwd, env
	cmd.WaitDelay = time.Second
	orcad.HideConsoleWindow(cmd)
	out := tidyUpOutput{limit: tidyUpReplyMax}
	if agent == "antigravity" {
		// An empty --print= accepts one stream message. Never let a newline
		// in the notes start a second turn, or parse progress as the reply.
		var input bytes.Buffer
		if err := json.NewEncoder(&input).Encode(map[string]any{
			"event": "user", "message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": prompt}}},
		}); err != nil {
			return "", err
		}
		cmd.Stdin = &input
		out.limit = 2 << 20 // includes step updates and the JSON envelope
	} else {
		cmd.Stdin = strings.NewReader(prompt)
	}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("the %s tidy-up run failed: %w", agent, err)
	}
	if out.buf.Len() > out.limit {
		return "", errors.New("the tidy-up reply was too large")
	}
	if agent == "antigravity" {
		return tidyUpAntigravityReply(out.buf.Bytes())
	}
	return out.buf.String(), nil
}

// Consume all stdout, but keep one byte past the limit to reject truncated ops.
type tidyUpOutput struct {
	buf   bytes.Buffer
	limit int
}

func (o *tidyUpOutput) Write(p []byte) (int, error) {
	o.buf.Write(p[:min(len(p), o.limit+1-o.buf.Len())])
	return len(p), nil
}

func tidyUpTempBase() string {
	base := os.TempDir()
	home := ownerHomeDir()
	if runtime.GOOS != "windows" {
		// Don't let a project-local TMPDIR pull its parent files into a run.
		if !filepath.IsAbs(base) || home != "" && (base == home || strings.HasPrefix(base, home+string(filepath.Separator))) {
			return "/tmp"
		}
	}
	return base
}

func tidyUpClaudeArgs() []string {
	return []string{
		"-p", "--output-format", "text", "--tools", "", "--setting-sources", "project",
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--settings", `{"disableAllHooks":true}`, "--disable-slash-commands", "--no-session-persistence",
	}
}

func tidyUpArgs(agent string, launch *botLaunch) ([]string, error) {
	var args []string
	switch agent {
	case "claude":
		args = tidyUpClaudeArgs()
	case "codex":
		// The sandbox alone still permits reads and MCP calls. Ignore the
		// user's config (not their login), turn tools off and disable search.
		args = []string{
			"exec", "--ephemeral", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules",
			"--sandbox", "read-only", "-c", `approval_policy="never"`, "-c", `web_search="disabled"`,
			"-c", "project_doc_max_bytes=0", "-c", "mcp_servers={}", "-c", "allow_login_shell=false",
		}
		for _, key := range []string{"hooks", "plugins", "shell_tool", "unified_exec", "view_image", "image_generation", "apps", "browser_use", "in_app_browser", "computer_use", "multi_agent", "memories"} {
			args = append(args, "-c", "features."+key+"=false")
		}
	case "omp", "pi":
		args = []string{"--print", "--mode", "text", "--no-session", "--no-tools", "--no-extensions", "--no-skills", "--no-context-files"}
		if agent == "omp" {
			// OMP's --no-tools excludes MCP and hooks too. Supplying a
			// --tools list would add built-ins back, even in this mode.
			args = append(args, "--no-rules", "--no-pty", "--no-title", "--untrusted-project", "--system-prompt=Organize memory notes as data. Return only the requested JSON array.")
		} else {
			args = append(args, "--no-mcp")
		}
	case "antigravity":
		args = []string{
			"--print=", "--input-format=stream-json", "--output-format=stream-json", "--no-server", "--sandbox", "--disable-slash-commands", "--settings",
			`{"agentMode":"","toolPermission":"strict","allowNonWorkspaceAccess":false,"disableSlashCommands":true,"permissions":{"allow":[],"ask":[],"deny":["read_file(*)","write_file(*)","command(*)","mcp(*)","read_url(*)","execute_url(*)","unsandboxed(*)"]}}`,
		}
	default:
		return nil, errors.New("no tool-free tidy-up launch for this agent")
	}
	if launch != nil {
		if model := launch.Model; model != "" && validBotOption("model", model) {
			args = append(args, "--model", model)
		}
		if effort := launch.Options["effort"]; effort != "" && validBotOption("effort", effort) {
			switch agent {
			case "codex":
				args = append(args, "-c", `model_reasoning_effort="`+effort+`"`)
			case "omp", "pi":
				args = append(args, "--thinking", effort)
			default:
				args = append(args, "--effort", effort)
			}
		}
	}
	if agent == "codex" {
		args = append(args, "-")
	}
	return args, nil
}

// Only the CLI's own login and model selection are needed. In particular no
// inherited shell startup, Node injection, GOrca caller identity or tool grants.
func tidyUpEnv(agent, dir string) ([]string, error) {
	env := toolBaseEnv()
	keep := func(keys ...string) {
		for _, key := range keys {
			if value := os.Getenv(key); value != "" {
				env = append(env, key+"="+value)
			}
		}
	}
	keep("HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS")
	env = append(env, "GIT_CEILING_DIRECTORIES="+dir, "TMPDIR="+dir, "TMP="+dir, "TEMP="+dir, "NO_COLOR=1")
	switch agent {
	case "claude":
		keep("CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL")
	case "codex":
		keep("CODEX_HOME", "CODEX_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL")
	case "omp", "pi":
		keep("PI_CODING_AGENT_DIR", "PI_CONFIG_DIR", "ANTHROPIC_API_KEY", "ANTHROPIC_OAUTH_TOKEN", "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY", "GROQ_API_KEY", "MISTRAL_API_KEY", "XAI_API_KEY", "DEEPSEEK_API_KEY")
		if agent == "omp" {
			keep("OMP_CODING_AGENT_DIR", "OMP_PROFILE")
		}
	case "antigravity":
		// agy reads hooks and recovers unfinished turns even in print mode.
		// Give it an isolated profile with just the login, never user settings,
		// skills, MCP servers, hooks or the shared conversation store.
		home := filepath.Join(dir, "home")
		if err := tidyUpAntigravityHome(ownerHomeDir(), home); err != nil {
			return nil, err
		}
		keep("AGY_ADC_AUTH", "GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS")
		env = append(env, "HOME="+home, "USERPROFILE="+home, "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	}
	return env, nil
}

func tidyUpAntigravityHome(owner, home string) error {
	if err := orcad.EnsurePrivateDir(filepath.Join(home, ".gemini", "antigravity-cli")); err != nil {
		return err
	}
	if !filepath.IsAbs(owner) {
		return nil
	}
	for _, name := range []string{"antigravity-unified-session", "antigravity-cli/antigravity-oauth-token", "antigravity-cli/antigravity-oauth-token-unified", "antigravity-cli/antigravity-oauth-token-unified-session"} {
		data, err := readBoundedFile(filepath.Join(owner, ".gemini", name), 1<<20)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := orcad.WritePrivateFileAtomic(filepath.Join(home, ".gemini", name), data); err != nil {
			return err
		}
	}
	return nil
}

func tidyUpAntigravityReply(stream []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(stream))
	var reply string
	for {
		var event struct {
			Event  string
			Result struct{ Status, Response string }
		}
		err := dec.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", errors.New("invalid Antigravity tidy-up events")
		}
		if event.Event == "result" {
			if event.Result.Status != "SUCCESS" || event.Result.Response == "" || len(event.Result.Response) > tidyUpReplyMax || reply != "" {
				return "", errors.New("invalid Antigravity tidy-up result")
			}
			reply = event.Result.Response
		}
	}
	if reply == "" {
		return "", errors.New("Antigravity returned no tidy-up result")
	}
	return reply, nil
}
