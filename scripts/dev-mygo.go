//go:build ignore

// dev-mygo lets MyGo own UI hot reload while attaching to the daemon owned by ns dev.
package main

import (
	"log"
	"os"
	"os/exec"

	"github.com/dacsang97/gorca/internal/orcad"
)

func main() {
	profile, err := orcad.DevRuntimeProfile()
	if err != nil {
		log.Fatal(err)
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
