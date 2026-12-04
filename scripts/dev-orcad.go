//go:build ignore

// dev-orcad runs native Go `orcad` under `naspeed` (`ns.toml`), creating a private default
// `.gorca/dev-orcad-profile` when `GORCA_GO_ORCAD_PROFILE` is unset so `ns dev` works out-of-the-box.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/dacsang97/gorca/internal/orcad"
)

func main() {
	prof := strings.TrimSpace(os.Getenv("GORCA_GO_ORCAD_PROFILE"))
	if prof == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "dev-orcad: resolve home: %v\n", err)
			os.Exit(1)
		}
		baseDir := filepath.Join(home, ".gorca")
		if err := orcad.EnsurePrivateDir(baseDir); err != nil {
			fmt.Fprintf(os.Stderr, "dev-orcad: create %s: %v\n", baseDir, err)
			os.Exit(1)
		}
		prof = filepath.Join(baseDir, "dev-orcad-profile")
	} else {
		_ = orcad.EnsurePrivateDir(filepath.Dir(prof))
	}

	args := append([]string{"run", "./cmd/orcad", "-data-dir", prof, "-allow-deferred-import"}, os.Args[1:]...)
	cmd := exec.Command("go", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GORCA_GO_ORCAD_PROFILE="+prof)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "dev-orcad: %v\n", err)
		os.Exit(1)
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		for sig := range sigCh {
			if cmd.Process != nil {
				_ = cmd.Process.Signal(sig)
			}
		}
	}()
	if err := cmd.Wait(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			os.Exit(exitErr.ExitCode())
		}
		os.Exit(1)
	}
}
