//go:build !windows && !darwin && !linux

package watcher

import (
	"errors"
	"os"
)

const (
	treeBackend     = "scan"
	createdIsSticky = false
)

func respelled(string, os.FileInfo) bool { return false }

func watchTree(compiledFilter, *changeQueue) (stop func(), err error) {
	return nil, errors.New("no system file events on this platform")
}
