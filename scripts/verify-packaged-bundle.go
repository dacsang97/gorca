//go:build ignore

package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/dacsang97/gorca/internal/orcad"
)

func main() {
	bundleDir := flag.String("bundle-dir", "", "Path to packaged Resources/orcad directory to verify fail-closed")
	printHash := flag.String("print-sig-hash", "", "Optional binary path whose signature-invariant SHA-256 to print")
	flag.Parse()

	if *printHash != "" {
		h, err := orcad.SignatureInvariantDigestHex(*printHash)
		if err != nil {
			fmt.Fprintf(os.Stderr, "verify-packaged-bundle: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(h)
		return
	}
	if *bundleDir == "" {
		fmt.Fprintln(os.Stderr, "verify-packaged-bundle: -bundle-dir is required")
		os.Exit(2)
	}
	b, err := orcad.VerifyNativeOrcadBundle(*bundleDir, true)
	if err != nil {
		fmt.Fprintf(os.Stderr, "verify-packaged-bundle: FAILED: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Verified packaged native bundle: %s (bundled=%v)\n", b.Dir, b.Bundled)
}
