package orcadserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestInstalledAgentRunsDetectedExecutableWithSpaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercise the POSIX desktop launcher")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	t.Setenv("GORCA_OPENCODE_BIN", "")
	fake := filepath.Join(dir, "OpenCode $CLI")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf 'selected opencode'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORCA_OPENCODE_BIN", fake)
	matches := func(entry map[string]any) bool { return entry["id"] == "opencode" && entry["path"] == fake }
	if slices.ContainsFunc(detectAgentExecutables(), matches) {
		t.Fatal("inventory offered a non-executable override")
	}
	if err := os.Chmod(fake, 0700); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(detectAgentExecutables(), matches) {
		t.Fatal("inventory did not offer the executable override")
	}
	command, _, env := detectedAgentCommand("opencode", "", nil)
	cmd := exec.Command("/bin/sh", "-c", command)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "selected opencode" {
		t.Fatalf("agent invocation: %q (%v)", out, err)
	}
}
