package orcadserver

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// browseServerDirLimit bounds one listing. Folders come first, so files never crowd them out.
const browseServerDirLimit = 500

// browseServerDir lists a folder of this host for a client picking where a project is. An empty
// path or "~" is the home folder; on Windows "/" lists the drives.
func browseServerDir(raw json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Path         string `json:"path"`
		MarkGitRepos bool   `json:"markGitRepos"`
	}
	_ = json.Unmarshal(raw, &p)
	target := strings.TrimSpace(p.Path)
	if runtime.GOOS == "windows" && target == "/" {
		return orcarpc.HostDir{Path: "/", Entries: windowsDrives()}, nil
	}
	target, err := filepath.Abs(expandHome(target))
	if err != nil {
		return nil, rpcError("invalid_argument", "Invalid directory path")
	}
	found, err := os.ReadDir(target)
	if err != nil {
		return nil, fileFailure(err)
	}
	entries := make([]orcarpc.HostDirEntry, 0, len(found))
	for _, e := range found {
		entry := orcarpc.HostDirEntry{Name: e.Name(), Path: filepath.Join(target, e.Name()), IsDirectory: e.IsDir()}
		if e.Type()&fs.ModeSymlink != 0 {
			st, err := os.Stat(entry.Path)
			entry.IsDirectory = err == nil && st.IsDir()
		}
		entries = append(entries, entry)
	}
	slices.SortStableFunc(entries, func(a, b orcarpc.HostDirEntry) int {
		switch {
		case a.IsDirectory == b.IsDirectory:
			return 0
		case a.IsDirectory:
			return -1
		}
		return 1
	})
	truncated := len(entries) > browseServerDirLimit
	if truncated {
		entries = entries[:browseServerDirLimit]
	}
	if p.MarkGitRepos {
		for i := range entries {
			if entries[i].IsDirectory {
				_, err := os.Stat(filepath.Join(entries[i].Path, ".git"))
				entries[i].IsGitRepo = err == nil
			}
		}
	}
	return orcarpc.HostDir{Path: target, Entries: entries, Truncated: truncated}, nil
}

// expandHome puts the home folder in place of an empty path or a leading "~".
func expandHome(path string) string {
	rest, inHome := strings.CutPrefix(path, "~")
	if path != "" && (!inHome || rest != "" && !os.IsPathSeparator(rest[0])) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, rest)
}

func windowsDrives() []orcarpc.HostDirEntry {
	drives := []orcarpc.HostDirEntry{}
	for letter := 'A'; letter <= 'Z'; letter++ {
		root := string(letter) + `:\`
		if _, err := os.Stat(root); err == nil {
			drives = append(drives, orcarpc.HostDirEntry{Name: root, Path: root, IsDirectory: true})
		}
	}
	return drives
}
