//go:build !windows

package orcad

import "os"

func replacePrivateFile(source, target string) error {
	return os.Rename(source, target)
}
