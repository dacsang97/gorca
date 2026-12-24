//go:build !linux

package orcadserver

import (
	"os"
	"path/filepath"

	"github.com/dacsang97/gorca/internal/orcad"
)

// clipboardAttachmentDir is the private folder for pasted images and dropped files, made on use.
// macOS and Windows keep each user's temporary folder apart, so a fixed name in it is safe.
func clipboardAttachmentDir() (string, error) {
	dir := filepath.Join(os.TempDir(), "gorca-clipboard-images")
	return dir, orcad.EnsurePrivateDir(dir)
}
