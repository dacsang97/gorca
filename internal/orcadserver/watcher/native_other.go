//go:build !windows && !darwin && !linux

package watcher

import (
	"errors"
	"os"
	"time"
)

const (
	treeBackend     = "scan"
	createdIsSticky = false
)

func bornBefore(os.FileInfo, time.Time) bool { return false }

func watchTree(compiledFilter, *changeQueue) (stop func(), err error) {
	return nil, errors.New("no system file events on this platform")
}
