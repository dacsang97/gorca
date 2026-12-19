//go:build linux || windows

package orcadserver

import (
	"context"
	"time"
)

func sampleResourceCounters(ctx context.Context, read func() resourceCounterSample) resourceProcessTable {
	first := read()
	if first.cores <= 0 || len(first.processes) == 0 {
		return first.processes
	}
	// CPU display is based on an interval, not averaged since launch. Leave
	// enough time between reads for OS counters with coarse tick resolution.
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return first.processes
	case <-timer.C:
	}
	last := read()
	if last.processes == nil {
		return first.processes
	}
	return resourceCounterDelta(first, last)
}
