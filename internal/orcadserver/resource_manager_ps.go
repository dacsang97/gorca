//go:build !linux && !windows

package orcadserver

import (
	"context"
	"math"
	"os/exec"
	"strconv"
	"strings"
)

func readResourceProcesses(ctx context.Context) resourceProcessTable {
	// On macOS ps reports the kernel's recent, decaying CPU average, not an
	// average since process launch. RSS is already in KiB.
	cmd := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,ppid=,rss=,pcpu=")
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	data, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseResourcePS(string(data))
}

func parseResourcePS(data string) resourceProcessTable {
	processes := make(resourceProcessTable)
	for line := range strings.Lines(data) {
		fields := strings.Fields(line)
		if len(fields) < 3 || len(fields) > 4 {
			continue
		}
		pid, e1 := strconv.ParseUint(fields[0], 10, 32)
		parent, e2 := strconv.ParseUint(fields[1], 10, 32)
		rss, e3 := strconv.ParseUint(fields[2], 10, 64)
		if pid == 0 || e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		p := resourceProcessEntry{parent: uint32(parent), rssKiB: rss}
		if len(fields) == 4 {
			if cpu, err := strconv.ParseFloat(fields[3], 64); err == nil && cpu >= 0 && !math.IsInf(cpu, 0) {
				p.cpuPercent, p.cpuAvailable = cpu, true
			}
		}
		processes[uint32(pid)] = p
	}
	return processes
}
