package icons

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAgentSpecCoversSupportedProviders(t *testing.T) {
	cases := []struct {
		provider  string
		wantSVG   *ui.SVG
		wantColor bool
	}{
		{"claude", Claude, true},
		{"anthropic/claude-code", Claude, true},
		{"codex", OpenAI, false},
		{"openai", OpenAI, false},
		{"gemini", Gemini, true},
		{"google-gemini", Gemini, true},
		{"omp", OMP, true},
		{"oh-my-pi", OMP, true},
		{"pi", Pi, false},
		{"antigravity", Antigravity, true},
		{"agy", Antigravity, true},
		{"opencode", OpenCode, false},
		{"github-copilot", Copilot, false},
		{"cursor", Cursor, false},
		{"amp", Amp, true},
		{"cline", Cline, false},
		{"roo", Cline, false},
		{"kimi", Kimi, false},
		{"grok", Grok, false},
		{"goose", Goose, false},
		{"aider", Aider, false},
		{"droid", Droid, true},
		{"kilo", Kilo, true},
		{"kiro", Kiro, true},
		{"custom-unknown", Bot, false},
		{"", Shell, false},
	}

	for _, tc := range cases {
		svg, fullColor := AgentSpec(tc.provider)
		if svg == nil {
			t.Fatalf("AgentSpec(%q) returned nil SVG", tc.provider)
		}
		if svg != tc.wantSVG || fullColor != tc.wantColor {
			t.Errorf("AgentSpec(%q) = (%p, %v), want (%p, %v)", tc.provider, svg, fullColor, tc.wantSVG, tc.wantColor)
		}
	}
}

func TestShellSpecRecognizesBrandedAndUnixShells(t *testing.T) {
	cases := []struct {
		shell     string
		wantSVG   *ui.SVG
		wantColor bool
	}{
		{"pwsh", ShellPowerShell, true},
		{`C:\Program Files\PowerShell\7\pwsh.exe`, ShellPowerShell, true},
		{"powershell.exe", ShellPowerShell, true},
		{"cmd", ShellCmd, true},
		{`C:\Windows\System32\cmd.exe`, ShellCmd, true},
		{"wsl", ShellWSL, true},
		{"wsl.exe", ShellWSL, true},
		{"wsl:Ubuntu-24.04", ShellWSL, true},
		{"git-bash", ShellGitBash, true},
		{`C:\Program Files\Git\bin\bash.exe`, ShellGitBash, true},
		{"/mingw64/bin/bash", ShellGitBash, true},
		{"/bin/zsh", Terminal, false},
		{"/bin/bash", Terminal, false},
		{"fish", Terminal, false},
		{"", Terminal, false},
	}

	for _, tc := range cases {
		svg, fullColor := ShellSpec(tc.shell)
		if svg == nil {
			t.Fatalf("ShellSpec(%q) returned nil SVG", tc.shell)
		}
		if svg != tc.wantSVG || fullColor != tc.wantColor {
			t.Errorf("ShellSpec(%q) = (%p, %v), want (%p, %v)", tc.shell, svg, fullColor, tc.wantSVG, tc.wantColor)
		}
	}
}

func TestInferAgentFromTitle(t *testing.T) {
	positive := []struct {
		title string
		want  string
	}{
		{"\u2733 Implement tab icons", "claude"},
		{"\u273b Working on layout", "claude"},
		{"Claude Code - gorca", "claude"},
		{"claude working", "claude"},
		{"π Refactor splittree", "pi"},
		{"[ ! ] π Approval needed", "pi"},
		{"OMP > \U000f0b79 ZCODE", "omp"},
		{"oh-my-pi — nakube", "omp"},
		{"⠋ Codex working", "codex"},
		{"Codex: fix tests", "codex"},
		{"Gemini CLI - nakube", "gemini"},
		{"OpenCode · main", "opencode"},
		{"Antigravity — update-ui", "antigravity"},
		{"agy working", "antigravity"},
		{"Cursor Agent - gorca", "cursor"},
		{"GitHub Copilot: ready", "copilot"},
	}
	for _, tc := range positive {
		if got := InferAgentFromTitle(tc.title); got != tc.want {
			t.Errorf("InferAgentFromTitle(%q) = %q, want %q", tc.title, got, tc.want)
		}
	}

	negative := []string{
		"",
		"zsh",
		"~/Documents/Code/nakube/gorca",
		"claude.md",
		"CLAUDE.md",
		"claude agents",
		"fix cursor offset in editor",
		"pi-hole configuration",
		"ampere benchmark results",
		"vim internal/ui/icons/icons.go",
	}
	for _, title := range negative {
		if got := InferAgentFromTitle(title); got != "" {
			t.Errorf("InferAgentFromTitle(%q) = %q, want empty", title, got)
		}
	}
}

func TestOrcaFileIconPrecedence(t *testing.T) {
	for name, want := range map[string]*ui.SVG{
		"": File, "unknown.bin-xyz": File, ".go": File, "src/MAIN.GO": fileCode,
		"logs/build.tar.gz": fileArchive, "types.d.ts": fileCode,
		"config/.env.json": fileLock, "Dockerfile.dev": fileCog, "Makefile.local": fileTerminal,
		"settings.json": fileJson, "package.json": fileBox, `C:\src\tsconfig.json`: fileSliders,
	} {
		for _, dark := range []bool{true, false} {
			if got := FileSVG(name, dark); got != want {
				t.Errorf("FileSVG(%q, %v) = %p, want %p", name, dark, got, want)
			}
		}
	}
	if FolderSVG("src", true, false) == FolderSVG("src", false, false) {
		t.Fatal("open and closed folder should be distinct")
	}
}

func TestBundledAgentMarks(t *testing.T) {
	assets := agentBitmaps()
	for _, key := range []string{"gemini", "cursor", "amp", "kiro", "cline", "antigravity", "qoder", "qoder-cn"} {
		if assets[key] == nil {
			t.Errorf("missing offline agent icon for %s", key)
		}
	}
	if assets["qoder-cn"] != assets["qoder"] {
		t.Error("Qoder variants should share the bundled mark")
	}
}
