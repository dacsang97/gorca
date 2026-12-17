//go:build ignore

// desktop-digest prints the signature-independent digest of a built GOrca desktop executable: what
// scripts/stage-native-orcad.go embeds in orcad (-desktop-digest) so a release orcad knows its own
// desktop. The digest survives code signing and notarization.
package main

import (
	"fmt"
	"os"

	"github.com/dacsang97/gorca/internal/orcad"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./scripts/desktop-digest.go <desktop executable>")
		os.Exit(2)
	}
	d, err := orcad.SignatureInvariantDigestHex(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "desktop-digest: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(d)
}
