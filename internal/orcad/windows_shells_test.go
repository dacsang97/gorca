package orcad

import (
	"slices"
	"strings"
	"testing"
)

func TestCanonicalizeWindowsShellOverride(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"powershell", WindowsShellPowerShell, true},
		{"PowerShell.exe", WindowsShellPowerShell, true},
		{"pwsh", WindowsShellPwsh, true},
		{"PWSH.EXE", WindowsShellPwsh, true},
		{"cmd", WindowsShellCmd, true},
		{"CMD.exe", WindowsShellCmd, true},
		{"wsl", WindowsShellWSL, true},
		{"wsl.exe", WindowsShellWSL, true},
		{"bash", "bash.exe", true},
		{"BASH.EXE", "bash.exe", true},
		{"Git-Bash", WindowsShellGitBash, true},
		{"git-bash", WindowsShellGitBash, true},
		{"/bin/zsh", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := CanonicalizeWindowsShellOverride(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("CanonicalizeWindowsShellOverride(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestGitBashDetectionCoversStandardScoopPortableAndRejectsNonGit(t *testing.T) {
	envMap := map[string]string{
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
		"LOCALAPPDATA":      `C:\Users\dev\AppData\Local`,
		"GIT_INSTALL_ROOT":  `D:\Tools\Git`,
		"Path":              `C:\Windows\System32;D:\PortableGit\cmd;C:\Users\dev\scoop\shims`,
	}
	getenv := func(k string) string { return envMap[k] }
	cands := GitBashCandidatePaths(getenv)

	wantPresent := []string{
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Users\dev\AppData\Local\Programs\Git\bin\bash.exe`,
		`D:\Tools\Git\bin\bash.exe`,
		`D:\PortableGit\bin\bash.exe`,
		`C:\Users\dev\scoop\apps\git\current\bin\bash.exe`,
	}
	for _, want := range wantPresent {
		if !slices.Contains(cands, want) {
			t.Errorf("GitBashCandidatePaths missing %q; got %v", want, cands)
		}
	}

	// Reject WSL's System32\bash.exe and unrelated Cygwin bash.
	if IsGitForWindowsBashPath(`C:\Windows\System32\bash.exe`) {
		t.Fatal("System32 bash.exe must not be treated as Git Bash")
	}
	if IsGitForWindowsBashPath(`C:\cygwin64\bin\bash.exe`) {
		t.Fatal("Cygwin bash.exe must not be treated as Git Bash")
	}

	got := ResolveGitBashPathWith(getenv, func(p string) bool {
		return strings.EqualFold(p, `C:\Users\dev\scoop\apps\git\current\bin\bash.exe`)
	})
	if got != `C:\Users\dev\scoop\apps\git\current\bin\bash.exe` {
		t.Fatalf("ResolveGitBashPathWith = %q, want scoop git-bash", got)
	}
}

func TestResolvePwshPathPrefersHighestStableAndSkipsWindowsAppsStub(t *testing.T) {
	envMap := map[string]string{
		"ProgramW6432": `C:\Program Files`,
		"LOCALAPPDATA": `C:\Users\dev\AppData\Local`,
		"USERPROFILE":  `C:\Users\dev`,
		"Path":         `C:\Users\dev\AppData\Local\Microsoft\WindowsApps;C:\Tools\pwsh`,
	}
	getenv := func(k string) string { return envMap[k] }
	listDir := func(dir string) []string {
		if strings.EqualFold(dir, `C:\Program Files\PowerShell`) {
			return []string{"7-preview", "7", "8"}
		}
		return nil
	}
	realFiles := map[string]bool{
		strings.ToLower(`C:\Program Files\PowerShell\7-preview\pwsh.exe`): true,
		strings.ToLower(`C:\Program Files\PowerShell\7\pwsh.exe`):         true,
		strings.ToLower(`C:\Program Files\PowerShell\8\pwsh.exe`):         true,
	}
	got := ResolvePwshPathWith(getenv, listDir, func(p string) bool {
		if windowsAppsAliasRE.MatchString(p) {
			return false
		}
		return realFiles[strings.ToLower(p)]
	})
	if got != `C:\Program Files\PowerShell\8\pwsh.exe` {
		t.Fatalf("got %q, want PowerShell 8 stable", got)
	}

	// Only preview installed -> falls back to preview when no stable candidate exists.
	delete(realFiles, strings.ToLower(`C:\Program Files\PowerShell\7\pwsh.exe`))
	delete(realFiles, strings.ToLower(`C:\Program Files\PowerShell\8\pwsh.exe`))
	gotPreview := ResolvePwshPathWith(getenv, listDir, func(p string) bool {
		return realFiles[strings.ToLower(p)]
	})
	if gotPreview != `C:\Program Files\PowerShell\7-preview\pwsh.exe` {
		t.Fatalf("got %q, want preview fallback", gotPreview)
	}
}

func TestParseWSLDistrosDecodesUTF16AndFiltersDockerDesktop(t *testing.T) {
	// Simulate UTF-16LE output from `wsl.exe --list --quiet`.
	text := "* Ubuntu-24.04\r\ndocker-desktop\r\ndocker-desktop-data\r\nDebian\r\nubuntu-24.04\r\n"
	utf16 := make([]byte, 0, len(text)*2+2)
	utf16 = append(utf16, 0xff, 0xfe)
	for i := range len(text) {
		utf16 = append(utf16, text[i], 0)
	}
	got := ParseWSLDistros(utf16)
	want := []string{"Ubuntu-24.04", "Debian"}
	if !slices.Equal(got, want) {
		t.Fatalf("ParseWSLDistros = %v, want %v", got, want)
	}
}

func TestParseWSLUNCPath(t *testing.T) {
	d, lp, ok := ParseWSLUNCPath(`\\wsl$\Ubuntu\home\dev\repo`)
	if !ok || d != "Ubuntu" || lp != "/home/dev/repo" {
		t.Fatalf("wsl$ parse = (%q, %q, %v)", d, lp, ok)
	}
	d, lp, ok = ParseWSLUNCPath(`\\wsl.localhost\Debian\srv`)
	if !ok || d != "Debian" || lp != "/srv" {
		t.Fatalf("wsl.localhost parse = (%q, %q, %v)", d, lp, ok)
	}
	if _, _, ok := ParseWSLUNCPath(`C:\Users\dev\repo`); ok {
		t.Fatal("Windows drive path must not match WSL UNC")
	}
}

func TestBuildWindowsTerminalShellChoicesMatchesOrcaContractAndPreferences(t *testing.T) {
	t.Run("all shells detected with pwsh7 and default preference", func(t *testing.T) {
		shells, choices, def := BuildWindowsTerminalShellChoices(WindowsShellChoicesInput{
			DefaultShell:      WindowsShellGitBash,
			PowerShellImpl:    "auto",
			PwshPath:          `C:\Program Files\PowerShell\7\pwsh.exe`,
			PowerShellPath:    `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
			CmdPath:           `C:\Windows\System32\cmd.exe`,
			GitBashPath:       `C:\Program Files\Git\bin\bash.exe`,
			WSLPath:           `C:\Windows\System32\wsl.exe`,
			WSLAvailable:      true,
			IncludeHostShells: true,
			IncludeWSLShell:   true,
		})
		wantShells := []string{WindowsShellGitBash, WindowsShellPowerShell, WindowsShellCmd, WindowsShellWSL}
		if !slices.Equal(shells, wantShells) {
			t.Fatalf("shells = %v, want %v", shells, wantShells)
		}
		if def != WindowsShellGitBash {
			t.Fatalf("defaultShell = %q, want %q", def, WindowsShellGitBash)
		}
		if len(choices) != 4 || !choices[0].IsDefault || choices[0].ID != WindowsShellGitBash {
			t.Fatalf("choices[0] = %+v", choices)
		}
		if choices[1].ID != WindowsShellPowerShell || choices[1].Shell != WindowsShellPwsh || choices[1].Label != "PowerShell 7" {
			t.Fatalf("expected PowerShell 7 launch choice, got %+v", choices[1])
		}
	})

	t.Run("missing git bash and wsl omitted and inbox powershell fallback", func(t *testing.T) {
		shells, choices, def := BuildWindowsTerminalShellChoices(WindowsShellChoicesInput{
			DefaultShell:      WindowsShellGitBash, // unavailable -> falls back to powershell.exe
			PowerShellImpl:    "auto",
			PowerShellPath:    `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
			CmdPath:           `C:\Windows\System32\cmd.exe`,
			IncludeHostShells: true,
			IncludeWSLShell:   true,
		})
		wantShells := []string{WindowsShellPowerShell, WindowsShellCmd}
		if !slices.Equal(shells, wantShells) {
			t.Fatalf("shells = %v, want %v", shells, wantShells)
		}
		if def != WindowsShellPowerShell {
			t.Fatalf("defaultShell = %q, want %q", def, WindowsShellPowerShell)
		}
		if choices[0].Shell != WindowsShellPowerShell || choices[0].Label != "PowerShell" {
			t.Fatalf("choices[0] = %+v", choices[0])
		}
	})

	t.Run("wsl-only workspace offers only wsl.exe", func(t *testing.T) {
		shells, choices, def := BuildWindowsTerminalShellChoices(WindowsShellChoicesInput{
			PowerShellPath:    `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
			CmdPath:           `C:\Windows\System32\cmd.exe`,
			GitBashPath:       `C:\Program Files\Git\bin\bash.exe`,
			WSLPath:           `C:\Windows\System32\wsl.exe`,
			WSLAvailable:      true,
			IncludeHostShells: false,
			IncludeWSLShell:   true,
		})
		if !slices.Equal(shells, []string{WindowsShellWSL}) || def != WindowsShellWSL || len(choices) != 1 {
			t.Fatalf("got shells=%v choices=%+v def=%q", shells, choices, def)
		}
	})
}
