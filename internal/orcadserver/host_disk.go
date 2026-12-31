package orcadserver

import (
	"path/filepath"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// hostDiskWait bounds a look at the disks: a network volume that went away can block one for long.
const hostDiskWait = 3 * time.Second

// hostDisk is the first disk, of those GOrca and its workspaces are on, that is almost full, or
// else GOrca's own. It is nil when they cannot be read in time.
func (s *runtimeServer) hostDisk() *orcarpc.DiskSpace {
	if !s.hostDiskReading.CompareAndSwap(false, true) {
		return nil // an earlier look still hangs
	}
	found := make(chan *orcarpc.DiskSpace, 1)
	paths := s.hostDiskPaths()
	go func() {
		defer s.hostDiskReading.Store(false)
		found <- fullestDisk(paths, orcad.DiskSpace)
	}()
	select {
	case d := <-found:
		return d
	case <-time.After(hostDiskWait):
		return nil
	}
}

func fullestDisk(paths []string, read func(string) (free, total uint64, err error)) *orcarpc.DiskSpace {
	var first *orcarpc.DiskSpace
	for _, path := range paths {
		free, total, err := read(path)
		if err != nil {
			continue // not created yet, or on a volume that is not there
		}
		d := &orcarpc.DiskSpace{FreeBytes: free, TotalBytes: total}
		if d.AlmostFull() {
			return d
		}
		if first == nil {
			first = d
		}
	}
	return first
}

// hostDiskPaths are GOrca's data folder and the folders its workspaces are in, each once.
func (s *runtimeServer) hostDiskPaths() []string {
	paths := []string{s.root}
	seen := map[string]bool{s.root: true}
	add := func(path string) {
		if path != "" && !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	ws := s.catalog.currentWorkspace()
	for _, repo := range ws.Repos {
		add(repo.Path)
	}
	for id := range ws.WorktreeMeta {
		if _, path, _, ok := workspace.SplitWorktreeID(id); ok && path != "" {
			add(filepath.Dir(path))
		}
	}
	return paths
}
