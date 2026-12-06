//go:build !darwin

package orcadserver

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const procCacheTTL = 2500 * time.Millisecond

func readProcessSnapshot() (map[uint32][]procSnapshotEntry, error) {
	if runtime.GOOS == "windows" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-eo", "pid=,ppid=,comm=,args=")
	orcad.HideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	byPP := make(map[uint32][]procSnapshotEntry, 128)
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid64, err1 := strconv.ParseUint(fields[0], 10, 32)
		ppid64, err2 := strconv.ParseUint(fields[1], 10, 32)
		if err1 != nil || err2 != nil || pid64 == 0 {
			continue
		}
		comm := fields[2]
		args := ""
		if len(fields) > 3 {
			args = strings.Join(fields[3:], " ")
		}
		byPP[uint32(ppid64)] = append(byPP[uint32(ppid64)], procSnapshotEntry{
			pid:  uint32(pid64),
			ppid: uint32(ppid64),
			comm: comm,
			args: args,
		})
	}
	return byPP, nil
}

func readSingleProcess(_ int) (procSnapshotEntry, bool) {
	return procSnapshotEntry{}, false
}

func readProcessArgs(_ int) string {
	return ""
}
