//go:build ignore

package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
)

func main() {
	bundleDir := flag.String("bundle-dir", "", "Path to the packaged orcad directory to verify")
	target := flag.String("target", "", "Optional target platform in GOOS-GOARCH form (defaults to host)")
	flag.Parse()

	if *bundleDir == "" {
		fmt.Fprintln(os.Stderr, "verify-packaged-bundle: -bundle-dir is required")
		os.Exit(2)
	}
	targetOS, targetArch := runtime.GOOS, runtime.GOARCH
	if trimmed := strings.TrimSpace(*target); trimmed != "" {
		parts := strings.SplitN(trimmed, "-", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			fmt.Fprintf(os.Stderr, "verify-packaged-bundle: invalid -target %q (expected GOOS-GOARCH)\n", trimmed)
			os.Exit(2)
		}
		targetOS, targetArch = parts[0], parts[1]
	}
	b, err := orcad.VerifyPackagedOrcadForTarget(*bundleDir, targetOS, targetArch)
	if err != nil {
		fmt.Fprintf(os.Stderr, "verify-packaged-bundle: FAILED: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Verified packaged Go orcad (%s-%s) at %s\n", targetOS, targetArch, b.Dir)
}
