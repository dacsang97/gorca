//go:build !windows

package orcadserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// In an agent session, a bare `orca` is this profile's CLI even with an installed Orca further
// down PATH; a terminal keeps the user's own.
func TestAgentSessionBareOrcaIsOwnCLI(t *testing.T) {
	root, installed := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(installed, "orca"), []byte("#!/bin/sh\necho installed\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(t.TempDir(), "gorca")
	if err := os.WriteFile(own, []byte("#!/bin/sh\necho \"own $GORCA_PROFILE $*\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	launcher, err := PrepareProfileCLILauncher(root, own)
	if err != nil {
		t.Fatal(err)
	}
	run := func(structured bool) string {
		env, del := BuildChildProcessEnv(ChildEnvParams{
			UserDataRoot: root, LauncherPath: launcher, StructuredSession: structured,
			ExtraEnv: map[string]string{"PATH": installed + ":/usr/bin:/bin"},
		})
		if env["ORCA_CLI_COMMAND"] != launcher {
			t.Fatalf("ORCA_CLI_COMMAND = %q", env["ORCA_CLI_COMMAND"])
		}
		cmd := exec.Command("/bin/sh", "-c", "orca status")
		cmd.Env = buildMergedExecEnv(env, del)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if got, want := run(true), "own "+root+" status"; got != want {
		t.Fatalf("agent session: %q, want %q", got, want)
	}
	if got := run(false); got != "installed" {
		t.Fatalf("terminal: %q", got)
	}
}
