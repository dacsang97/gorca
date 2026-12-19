//go:build !linux && !windows

package orcadserver

import "testing"

func TestResourceManagerPSParsesRSSAndMeasuredCPU(t *testing.T) {
	table := parseResourcePS(`
 100   1  1024   0.0
 101 100  2048 125.5
 102 101   512     -
 103 101     4   NaN
 malformed
`)
	if p := table[101]; p.parent != 100 || p.rssKiB != 2048 || !p.cpuAvailable || p.cpuPercent != 125.5 {
		t.Errorf("cannot attribute multicore process reading: %+v", p)
	}
	if p := table[100]; !p.cpuAvailable || p.cpuPercent != 0 {
		t.Errorf("measured idle CPU must remain available: %+v", p)
	}
	if p := table[102]; p.rssKiB != 512 || p.cpuAvailable {
		t.Errorf("unavailable CPU should not discard RSS: %+v", p)
	}
	if p := table[103]; p.cpuAvailable {
		t.Errorf("non-finite CPU reading must not reach JSON: %+v", p)
	}
}
