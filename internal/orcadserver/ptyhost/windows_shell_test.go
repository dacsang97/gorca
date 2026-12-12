package ptyhost

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcad"
)

func TestResolveShellCommandWindowsOverrides(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific shell resolution")
	}

	t.Run("cmd.exe interactive enables UTF-8 codepage", func(t *testing.T) {
		file, args := resolveShellCommand(CreateRequest{ShellOverride: "cmd.exe"})
		if !strings.EqualFold(filepath.Base(file), "cmd.exe") {
			t.Fatalf("file = %q, want cmd.exe", file)
		}
		if !slices.Equal(args, []string{"/K", "chcp 65001 > nul"}) {
			t.Fatalf("args = %v, want [/K chcp 65001 > nul]", args)
		}
	})

	t.Run("cmd.exe with command uses /C", func(t *testing.T) {
		file, args := resolveShellCommand(CreateRequest{ShellOverride: "cmd", Command: "echo hi"})
		if !strings.EqualFold(filepath.Base(file), "cmd.exe") {
			t.Fatalf("file = %q, want cmd.exe", file)
		}
		if !slices.Equal(args, []string{"/C", "echo hi"}) {
			t.Fatalf("args = %v, want [/C echo hi]", args)
		}
	})

	t.Run("powershell.exe respects implementation setting", func(t *testing.T) {
		file, args := resolveShellCommand(CreateRequest{
			ShellOverride:                           "powershell.exe",
			TerminalWindowsPowerShellImplementation: "powershell.exe",
		})
		if !strings.EqualFold(filepath.Base(file), "powershell.exe") {
			t.Fatalf("file = %q, want powershell.exe", file)
		}
		if !slices.Equal(args, []string{"-NoLogo"}) {
			t.Fatalf("args = %v, want [-NoLogo]", args)
		}
	})

	t.Run("git-bash resolves to Git for Windows bash.exe or falls back to PowerShell", func(t *testing.T) {
		file, args := resolveShellCommand(CreateRequest{ShellOverride: "git-bash"})
		if gb := orcad.ResolveGitBashPath(); gb != "" {
			if !strings.EqualFold(file, gb) {
				t.Fatalf("file = %q, want %q", file, gb)
			}
			if !slices.Equal(args, []string{"--login", "-i"}) {
				t.Fatalf("args = %v, want [--login -i]", args)
			}
		} else {
			base := strings.ToLower(filepath.Base(file))
			if !strings.Contains(base, "powershell") && !strings.Contains(base, "pwsh") {
				t.Fatalf("missing git-bash should fall back to PowerShell, got %q", file)
			}
		}
	})

	t.Run("wsl.exe passes distro and command", func(t *testing.T) {
		file, args := resolveShellCommand(CreateRequest{
			ShellOverride:            "wsl.exe",
			TerminalWindowsWSLDistro: "Ubuntu",
			Command:                  "pwd",
		})
		if !strings.EqualFold(filepath.Base(file), "wsl.exe") {
			t.Fatalf("file = %q, want wsl.exe", file)
		}
		if !slices.Equal(args, []string{"-d", "Ubuntu", "--", "sh", "-lc", "pwd"}) {
			t.Fatalf("args = %v", args)
		}
	})
}
