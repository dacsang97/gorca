package orcadserver

import (
	"context"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func readResourceProcesses(ctx context.Context) resourceProcessTable {
	return sampleResourceCounters(ctx, func() resourceCounterSample {
		dir, err := os.Open("/proc")
		if err != nil {
			return resourceCounterSample{}
		}
		names, _ := dir.Readdirnames(-1)
		_ = dir.Close()
		processes := make(resourceProcessTable, len(names))
		pageKiB := uint64(os.Getpagesize() / 1024)
		for _, name := range names {
			if ctx.Err() != nil {
				return resourceCounterSample{}
			}
			pid, err := strconv.ParseUint(name, 10, 32)
			if err != nil || pid == 0 {
				continue
			}
			data, err := os.ReadFile("/proc/" + name + "/stat")
			if err == nil {
				if p, ok := parseResourceLinuxProcess(string(data), pageKiB); ok {
					processes[uint32(pid)] = p
				}
			}
		}
		data, _ := os.ReadFile("/proc/stat")
		clock, cores := parseResourceLinuxClock(string(data))
		return resourceCounterSample{processes: processes, clock: clock, cores: cores}
	})
}

func parseResourceLinuxProcess(stat string, pageKiB uint64) (resourceProcessEntry, bool) {
	// The parenthesized command can contain whitespace, parentheses, and
	// newlines. Use the final ')' to locate the numbered stat fields.
	closeParen := strings.LastIndexByte(stat, ')')
	if closeParen < 0 {
		return resourceProcessEntry{}, false
	}
	var p resourceProcessEntry
	i := -1
	for field := range strings.FieldsSeq(stat[closeParen+1:]) {
		i++
		var err error
		switch i {
		case 0: // state, field 3
			if field == "Z" || field == "X" || field == "x" {
				return resourceProcessEntry{}, false
			}
		case 1: // parent PID, field 4
			var parent uint64
			parent, err = strconv.ParseUint(field, 10, 32)
			p.parent = uint32(parent)
		case 11: // user time, field 14
			p.cpuTicks, err = strconv.ParseUint(field, 10, 64)
		case 12: // system time, field 15 (not reaped child times)
			var system uint64
			system, err = strconv.ParseUint(field, 10, 64)
			p.cpuTicks += system
		case 19: // start time, field 22
			p.start, err = strconv.ParseUint(field, 10, 64)
		case 21: // RSS pages, field 24
			var pages uint64
			pages, err = strconv.ParseUint(field, 10, 64)
			p.rssKiB = pages * pageKiB
			return p, err == nil
		}
		if err != nil {
			return resourceProcessEntry{}, false
		}
	}
	return resourceProcessEntry{}, false
}

func parseResourceLinuxClock(stat string) (ticks uint64, cores int) {
	for line := range strings.Lines(stat) {
		if total, ok := strings.CutPrefix(line, "cpu "); ok {
			i := 0
			for field := range strings.FieldsSeq(total) {
				if i == 8 {
					break // guest and guest_nice are already included in user/nice
				}
				i++
				count, err := strconv.ParseUint(field, 10, 64)
				if err != nil {
					return 0, 0
				}
				ticks += count
			}
		} else if strings.HasPrefix(line, "cpu") {
			cores++
		} else {
			break
		}
	}
	return ticks, cores
}

func resourceTotalMemoryKiB() uint64 {
	var info unix.Sysinfo_t
	if unix.Sysinfo(&info) != nil {
		return 0
	}
	return resourceSysinfoKiB(info.Totalram, info.Unit)
}

// sysinfo's RAM counter is 32 or 64 bits depending on the Linux architecture.
// Widen before multiplying to preserve values above 4 GiB on 32-bit builds.
func resourceSysinfoKiB[T uint32 | uint64](ram T, unit uint32) uint64 {
	return uint64(ram) * uint64(unit) / 1024
}
