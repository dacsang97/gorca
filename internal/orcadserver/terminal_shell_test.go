package orcadserver

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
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
		if runtime.GOOS != "darwin" {
			t.Skip("login shell lookup is darwin-only")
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

func TestDetectHostShellChoicesDefaultFollowsLoginShell(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("login shell lookup is darwin-only")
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
