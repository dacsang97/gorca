//go:build ignore

package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/dacsang97/gorca/internal/orcad"
)

func main() {
	bundleDir := flag.String("bundle-dir", "", "Path to the packaged orcad directory to verify")
	flag.Parse()

	if *bundleDir == "" {
		fmt.Fprintln(os.Stderr, "verify-packaged-bundle: -bundle-dir is required")
		os.Exit(2)
	}
	b, err := orcad.VerifyPackagedOrcad(*bundleDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "verify-packaged-bundle: FAILED: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Verified packaged Go orcad at %s\n", b.Dir)
}
