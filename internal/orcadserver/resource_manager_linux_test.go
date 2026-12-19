package orcadserver

import "testing"

func TestResourceManagerLinuxUsesOwnCPUAndResidentPages(t *testing.T) {
	const stat = "99 (fixture ) worker) R 77 77 77 0 -1 0 100 200 300 400 21 8 90 99 20 0 1 0 1200 4096 17 0\n"
	p, ok := parseResourceLinuxProcess(stat, 4)
	if !ok || p.parent != 77 || p.start != 1200 || p.cpuTicks != 29 || p.rssKiB != 68 {
		t.Fatalf("snapshot should use process time and resident pages, without child times: %+v", p)
	}
	const cpuStats = `cpu  21 22 23 24 25 26 27 28 1000 2000
cpu0 1 2 3 4 5 6 7 8 9 10
cpu1 1 2 3 4 5 6 7 8 9 10
intr 4
`
	if ticks, cores := parseResourceLinuxClock(cpuStats); ticks != 196 || cores != 2 {
		t.Errorf("system clock = %d ticks on %d cores, want 196 ticks on 2 cores without double-counted guest time", ticks, cores)
	}
}
