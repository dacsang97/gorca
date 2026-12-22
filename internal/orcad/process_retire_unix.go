//go:build darwin || linux

package orcad

type childInfo struct {
	pid     int
	startMS int64
}

func collectDescendants(roots []VerifiedProcess, byParent map[int][]childInfo) []VerifiedProcess {
	visited := make(map[int]bool, len(roots))
	for _, root := range roots {
		visited[root.PID] = true
	}

	var out []VerifiedProcess
	appendChildren := func(parent VerifiedProcess) {
		for _, child := range byParent[parent.PID] {
			// A child predating its parent beyond tolerance indicates a recycled PID.
			if visited[child.pid] || child.startMS < parent.StartedAtMS-startTimeToleranceMS {
				continue
			}
			visited[child.pid] = true
			out = append(out, VerifiedProcess{PID: child.pid, StartedAtMS: child.startMS, Role: "helper"})
		}
	}
	for _, root := range roots {
		appendChildren(root)
	}
	// Use the result itself as the breadth-first queue.
	for i := 0; i < len(out); i++ {
		appendChildren(out[i])
	}
	return out
}
