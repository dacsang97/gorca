package watcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestInotifyRefusesTreesWithTooManyDirectories(t *testing.T) {
	root := t.TempDir()
	for i := range maxInotifyDirs {
		must(t, os.Mkdir(filepath.Join(root, fmt.Sprint(i)), 0o700))
	}
	cf := compileFilter(root, Filter{})
	if _, err := watchTree(cf, newChangeQueue(cf)); !errors.Is(err, errTooManyDirs) {
		t.Fatalf("watchTree = %v, want %v", err, errTooManyDirs)
	}
}
