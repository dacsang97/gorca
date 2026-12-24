package orcadserver

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// stubLoginShell points the resolver at a fake account shell and a fake /etc/shells.
func stubLoginShell(t *testing.T, shell string, lookupErr error, listed ...string) {
	t.Helper()
	etc := filepath.Join(t.TempDir(), "shells")
	content := "# List of acceptable shells\n\n"
	for _, s := range listed {
		content += s + "\n"
	}
	if err := os.WriteFile(etc, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	prevLookup, prevEtc := loginShellLookup, etcShellsPath
	loginShellLookup = func() (string, error) { return shell, lookupErr }
	etcShellsPath = etc
	t.Cleanup(func() { loginShellLookup, etcShellsPath = prevLookup, prevEtc })
}

func fakeShell(t *testing.T, name string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolveTerminalShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell resolution")
	}
	t.Run("explicit override wins", func(t *testing.T) {
		login := fakeShell(t, "zsh", 0o755)
		stubLoginShell(t, login, nil, login)
		t.Setenv("SHELL", "/bin/sh")
		if got := resolveTerminalShell(" /usr/local/bin/fish "); got != "/usr/local/bin/fish" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("account login shell beats inherited SHELL", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows picks its shell by itself")
		}
		login := fakeShell(t, "zsh", 0o755)
		stubLoginShell(t, login, nil, login)
		t.Setenv("SHELL", "/bin/sh")
		if got := resolveTerminalShell(""); got != login {
			t.Fatalf("got %q, want %q", got, login)
		}
	})

	fallbacks := []struct {
		name   string
		listed bool
		mode   os.FileMode
		err    error
		rel    bool
	}{
		{name: "login shell not in /etc/shells", mode: 0o755},
		{name: "login shell not executable", listed: true, mode: 0o644},
		{name: "lookup error", listed: true, mode: 0o755, err: errors.New("dscl failed")},
		{name: "relative login shell", listed: true, mode: 0o755, rel: true},
	}
	for _, tc := range fallbacks {
		t.Run(tc.name+" falls back to SHELL", func(t *testing.T) {
			login := fakeShell(t, "zsh", tc.mode)
			if tc.rel {
				login = "zsh"
			}
			var listed []string
			if tc.listed {
				listed = append(listed, login)
			}
			stubLoginShell(t, login, tc.err, listed...)
			t.Setenv("SHELL", "/bin/inherited-sh")
			if got := resolveTerminalShell(""); got != "/bin/inherited-sh" {
				t.Fatalf("got %q", got)
			}
		})
	}

	t.Run("no login shell and no SHELL uses system candidates", func(t *testing.T) {
		stubLoginShell(t, "", errors.New("unavailable"))
		t.Setenv("SHELL", "")
		got := resolveTerminalShell("")
		if !slices.Contains([]string{"/bin/zsh", "/bin/bash", "/bin/sh"}, got) {
			t.Fatalf("got %q", got)
		}
		if runtime.GOOS == "darwin" && got != "/bin/zsh" {
			t.Fatalf("darwin fallback = %q, want /bin/zsh", got)
		}
	})
}

func TestBuildChildProcessEnvZshWrapperUsesResolvedShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("zsh wrapper is POSIX-only")
	}
	root := t.TempDir()
	wrap := filepath.Join(root, "cli", "zsh-wrapper")
	if err := os.MkdirAll(wrap, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ZDOTDIR", "")
	env, _ := BuildChildProcessEnv(ChildEnvParams{UserDataRoot: root, TerminalHandle: "term_x", ShellOverride: "/bin/zsh"})
	if env["ZDOTDIR"] != wrap {
		t.Fatalf("ZDOTDIR = %q, want %q", env["ZDOTDIR"], wrap)
	}
	t.Setenv("SHELL", "/bin/zsh")
	env, _ = BuildChildProcessEnv(ChildEnvParams{UserDataRoot: root, TerminalHandle: "term_y", ShellOverride: "/bin/bash"})
	if _, ok := env["ZDOTDIR"]; ok {
		t.Fatalf("bash terminal got zsh wrapper: %q", env["ZDOTDIR"])
	}
}

func TestZshWrapperDarwinCharacterLocale(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("uses the macOS UTF-8 locale")
	}
	root := t.TempDir()
	if err := preparePosixZshStartupWrapper(root); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, rc, want string }{
		{"no locale", "", "UTF-8:2"},
		{"user language", "export LANG=en_US.UTF-8", ":2"},
		{"user character locale", "export LC_CTYPE=C", "C:4"},
		{"user global locale", "export LC_ALL=C", ":4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(tc.rc), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "/bin/zsh", "-di", "-c", `
for hook in "${precmd_functions[@]}"; do "$hook"; done
word=đù
print -r -- "${LC_CTYPE:-}:${#word}"
`)
			cmd.Env = []string{"HOME=" + home, "ZDOTDIR=" + filepath.Join(root, "cli", "zsh-wrapper")}
			out, err := cmd.Output()
			if err != nil || !strings.HasSuffix(string(out), tc.want+"\n") {
				t.Fatalf("zsh character locale and length: %q, %v; want %q", out, err, tc.want)
			}
		})
	}
}

func TestZshWrapperBindsUnmappedAltArrowsAfterUserConfig(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("requires zsh")
	}

	root, home := t.TempDir(), t.TempDir()
	if err := preparePosixZshStartupWrapper(root); err != nil {
		t.Fatal(err)
	}
	const zshrc = `bindkey -v
bindkey -M viins $'\e[1;3C' end-of-line
bindkey -s -M vicmd $'\e[1;3D' 'custom'
`
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(zshrc), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, zsh, "-di", "-c", `
for hook in "${precmd_functions[@]}"; do "$hook"; done
for keymap in emacs main vicmd; do bindkey -M "$keymap" $'\e[1;3C'; done
for keymap in emacs viins vicmd; do bindkey -M "$keymap" $'\e[1;3D'; done
`)
	cmd.Env = append(os.Environ(), "HOME="+home,
		"ORCA_ORIGINAL_ZDOTDIR="+home, "ZDOTDIR="+filepath.Join(root, "cli", "zsh-wrapper"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("zsh startup: %v\n%s", err, out)
	}
	const want = `"^[[1;3C" emacs-forward-word
"^[[1;3C" end-of-line
"^[[1;3C" emacs-forward-word
"^[[1;3D" backward-word
"^[[1;3D" backward-word
"^[[1;3D" "custom"
`
	if !bytes.HasSuffix(out, []byte(want)) {
		t.Fatalf("zsh binding output = %q; want suffix %q", out, want)
	}
}

func TestGitBashEmptyBackspace(t *testing.T) {
	bash := orcad.ResolveGitBashPath()
	if bash == "" {
		t.Skip("requires Git for Windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("INPUTRC", "")
	env, _ := BuildChildProcessEnv(ChildEnvParams{
		UserDataRoot: filepath.Join(home, "test profile"), ShellOverride: "git-bash",
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-i")
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "HISTFILE=/dev/null", "TERM="+env["TERM"], "INPUTRC="+env["INPUTRC"])
	// Two empty Backspaces, then correct "exxit" to "exit".
	cmd.Stdin = strings.NewReader("\x7f\x7fbind -v\nexx\x7fit 0\n")
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("set bell-style none")) || bytes.Contains(out, []byte("\x1b[?5h")) {
		t.Fatalf("Backspace flashed the screen or failed to edit the command: %v, %q", err, out)
	}
}

func TestGitBashReadlineOverrides(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific Readline defaults")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("INPUTRC", "")
	const bash = `C:\Program Files\Git\bin\bash.exe`
	for _, p := range []ChildEnvParams{
		{ShellOverride: "powershell.exe"},
		{ShellOverride: "wsl.exe"},
		{ShellOverride: bash, Command: "echo hi"},
		{ShellOverride: bash, StructuredSession: true},
		{ShellOverride: bash, ExtraEnv: map[string]string{"Inputrc": "custom"}},
	} {
		p.UserDataRoot = root
		env, _ := BuildChildProcessEnv(p)
		if _, ok := env["INPUTRC"]; ok {
			t.Fatalf("unexpected Readline override for %+v", p)
		}
	}
	p := ChildEnvParams{UserDataRoot: root, ShellOverride: bash}
	t.Setenv("INPUTRC", "inherited")
	if env, _ := BuildChildProcessEnv(p); env["INPUTRC"] != "" {
		t.Fatal("overrode inherited INPUTRC")
	}
	t.Setenv("INPUTRC", "")
	if err := os.WriteFile(filepath.Join(root, ".inputrc"), []byte("set bell-style audible\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if env, _ := BuildChildProcessEnv(p); env["INPUTRC"] != "" {
		t.Fatal("bypassed ~/.inputrc")
	}
}

func TestChildEnvironmentKeepsHostCredentialsPrivate(t *testing.T) {
	t.Setenv("ORCA_GITEA_TOKEN", "host-gitea")
	t.Setenv("ORCA_BITBUCKET_API_TOKEN", "host-bitbucket")
	t.Setenv("USER_CUSTOM_VAR", "keep")

	overrides, toDelete := BuildChildProcessEnv(ChildEnvParams{
		ExtraEnv: map[string]string{"ORCA_GITEA_TOKEN": "explicit-gitea"},
	})
	env := buildMergedExecEnv(overrides, toDelete)
	if !slices.Contains(env, "ORCA_GITEA_TOKEN=explicit-gitea") || !slices.Contains(env, "USER_CUSTOM_VAR=keep") {
		t.Fatal("child environment lost an explicit override or an unrelated variable")
	}
	for _, entry := range env {
		if entry == "ORCA_GITEA_TOKEN=host-gitea" || strings.HasPrefix(entry, "ORCA_BITBUCKET_API_TOKEN=") {
			t.Fatal("child environment leaked an inherited host integration credential")
		}
	}
}

func TestFreshTerminalDoesNotInheritFigtermSession(t *testing.T) {
	t.Setenv("Q_TERM", "parent")
	t.Setenv("Q_TERM_TMUX", "parent")
	t.Setenv("QTERM_SESSION_ID", "parent")

	overrides, toDelete := BuildChildProcessEnv(ChildEnvParams{ExtraEnv: map[string]string{"Q_TERM": "explicit"}})
	env := buildMergedExecEnv(overrides, toDelete)
	if !slices.Contains(env, "Q_TERM=explicit") {
		t.Fatal("child environment lost the explicit Figterm override")
	}
	for _, entry := range env {
		if entry == "Q_TERM=parent" || strings.HasPrefix(entry, "Q_TERM_TMUX=") || strings.HasPrefix(entry, "QTERM_SESSION_ID=") {
			t.Fatalf("fresh terminal inherited Figterm session marker %q", entry)
		}
	}
}

func TestTerminalChildColorEnvironment(t *testing.T) {
	t.Setenv("COLORTERM", "24bit")
	t.Run("interactive PTY from a dumb launcher", func(t *testing.T) {
		t.Setenv("TERM", "dumb")
		t.Setenv("NO_COLOR", "1")
		env, toDelete := BuildChildProcessEnv(ChildEnvParams{})
		if env["TERM"] != "xterm-256color" || env["COLORTERM"] != "truecolor" {
			t.Fatalf("PTY capabilities = %q, %q; want xterm-256color, truecolor", env["TERM"], env["COLORTERM"])
		}
		if _, set := env["NO_COLOR"]; set || !slices.Contains(toDelete, "NO_COLOR") {
			t.Fatal("dumb launcher's NO_COLOR would leak into the PTY")
		}
	})

	t.Run("keep color preference from a capable launcher", func(t *testing.T) {
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("NO_COLOR", "1")
		env, _ := BuildChildProcessEnv(ChildEnvParams{})
		if env["NO_COLOR"] != "1" {
			t.Fatal("PTY ignored the launcher color preference")
		}
	})

	t.Run("explicit pane environment wins", func(t *testing.T) {
		t.Setenv("TERM", "dumb")
		term, colorTerm, noColor := "TERM", "COLORTERM", "NO_COLOR"
		if runtime.GOOS == "windows" {
			term, colorTerm, noColor = "term", "Colorterm", "No_Color"
		}
		env, _ := BuildChildProcessEnv(ChildEnvParams{
			ExtraEnv: map[string]string{term: "vt100", colorTerm: "24bit", noColor: "1"},
		})
		if env["TERM"] != "vt100" || env["COLORTERM"] != "24bit" || env["NO_COLOR"] != "1" {
			t.Fatalf("PTY ignored explicit overrides: %q, %q, %q", env["TERM"], env["COLORTERM"], env["NO_COLOR"])
		}
	})
}

func TestDetectHostShellChoicesDefaultFollowsLoginShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows picks its shell by itself")
	}
	t.Run("standard shell", func(t *testing.T) {
		stubLoginShell(t, "/bin/bash", nil, "/bin/bash")
		t.Setenv("SHELL", "/bin/sh")
		_, def := detectHostShellChoices()
		if def != "bash" {
			t.Fatalf("defaultShell = %q, want bash", def)
		}
	})
	t.Run("non-standard login shell is appended with a unique id", func(t *testing.T) {
		login := fakeShell(t, "zsh", 0o755)
		stubLoginShell(t, login, nil, login)
		shells, def := detectHostShellChoices()
		var hit map[string]any
		ids := map[string]int{}
		for _, s := range shells {
			ids[s["id"].(string)]++
			if s["id"] == def {
				hit = s
			}
		}
		if hit == nil || hit["path"] != login {
			t.Fatalf("defaultShell %q does not point at %q: %v", def, login, shells)
		}
		for id, n := range ids {
			if n > 1 {
				t.Fatalf("duplicate shell id %q: %v", id, shells)
			}
		}
	})
}

func TestProfileLauncherDoesNotExposeLegacyOrca(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell launcher")
	}
	for _, name := range []string{"gorca", "gorca-dev"} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "profile 'one'")
			legacy := filepath.Join(root, "cli", "bin", "orca")
			if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(legacy, []byte("old"), 0o700); err != nil {
				t.Fatal(err)
			}
			launcher, err := prepareProfileCLI(root, "/bin/sh", name == "gorca-dev")
			if err != nil {
				t.Fatal(err)
			}
			if filepath.Base(launcher) != name || filepath.Dir(launcher) == filepath.Dir(legacy) {
				t.Fatalf("unexpected launcher %q", launcher)
			}
			key := "GORCA_PROFILE"
			if name == "gorca-dev" {
				key = "GORCA_DEV_PROFILE"
			}
			cmd := exec.Command(launcher, "-c", `printf '%s' "$`+key+`"`)
			cmd.Env = []string{key + "=wrong"}
			if out, err := cmd.Output(); err != nil || string(out) != root {
				t.Fatalf("launcher selected %q, %v", out, err)
			}
			if data, err := os.ReadFile(legacy); err != nil || string(data) != "old" {
				t.Fatalf("legacy launcher modified: %v", err)
			}
		})
	}
}
