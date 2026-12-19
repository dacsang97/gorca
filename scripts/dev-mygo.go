//go:build ignore

// dev-mygo lets MyGo own UI hot reload while attaching to the daemon owned by ns dev.
package main

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/dacsang97/gorca/internal/orcad"
)

func main() {
	profile, err := orcad.DevRuntimeProfile()
	if err != nil {
		log.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		ensureMacHelpers()
	}
	cmd := exec.Command("go", "tool", "mygo", "dev")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(),
		"CGO_ENABLED=0",
		"GORCA_NS_DEV=1",
		"GORCA_GO_ORCAD_PROFILE="+profile,
		"GORCA_ORCAD_BIN=",
		"GORCA_REMOTE_ENVIRONMENT=",
	)
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		log.Fatal(err)
	}
}

// MyGo validates helper entitlements before launching the desktop, even
// when Naspeed runs the daemon separately.
func ensureMacHelpers() {
	target := "darwin-" + runtime.GOARCH
	for _, name := range []string{"orca", "orcad"} {
		path := filepath.Join("resources", target, "orcad", name)
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			continue
		}
		if err != nil && !os.IsNotExist(err) {
			log.Fatal(err)
		}
		log.Print("Preparing macOS helpers for MyGo signing")
		cmd := exec.Command("go", "run", "./scripts/stage-native-orcad.go", "-target", target)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			log.Fatalf("stage macOS helpers: %v", err)
		}
		return
	}
}
