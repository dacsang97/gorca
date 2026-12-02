package state

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestStoreUrgencyRollupParentChild(t *testing.T) {
	var invalidations atomic.Int64
	st := NewStore(func() { invalidations.Add(1) })

	st.Enqueue(Event{
		Kind: EventProjectsReplaced,
		Projects: []Project{
			{ID: "repo-a", Name: "alpha"},
			{ID: "repo-b", Name: "beta"},
		},
	})
	st.Enqueue(Event{
		Kind: EventWorktreesReplaced,
		Worktrees: []Worktree{
			{ID: "wt-a", RepoID: "repo-a", Name: "feat-a"},
			{ID: "wt-b", RepoID: "repo-b", Name: "feat-b"},
		},
	})
	st.Enqueue(Event{
		Kind: EventAgentsReplaced,
		Agents: []AgentItem{
			{ID: "coord-1", Name: "Coordinator", WorktreeID: "wt-b", Status: "working"},
			{ID: "worker-1", Name: "Worker 1", WorktreeID: "wt-b", ParentID: "coord-1", Status: "blocked"},
			{ID: "solo-1", Name: "Solo", WorktreeID: "wt-a", Status: "done"},
		},
	})

	snap := st.Drain()
	if invalidations.Load() != 3 {
		t.Fatalf("expected 3 direct Invalidate calls, got %d", invalidations.Load())
	}
	if len(snap.Agents) != 2 {
		t.Fatalf("expected 2 root agents (worker nested under coord), got %d", len(snap.Agents))
	}
	// coord-1 must float above solo-1 because its child worker-1 is blocked!
	if snap.Agents[0].ID != "coord-1" || snap.Agents[0].RolledUrgency != UrgencyBlocked {
		t.Fatalf("expected coord-1 with rolled blocked urgency first, got %+v", snap.Agents[0])
	}
	if len(snap.Agents[0].Children) != 1 || snap.Agents[0].Children[0].ID != "worker-1" {
		t.Fatalf("expected worker-1 nested under coord-1")
	}
	// repo-b must float above repo-a because wt-b has a blocked agent!
	if snap.Projects[0].ID != "repo-b" || snap.Projects[0].RolledUrgency != UrgencyBlocked {
		t.Fatalf("expected repo-b rolled urgency blocked first, got %+v", snap.Projects[0])
	}
}

func TestStoreConcurrentBurst10kEvents(t *testing.T) {
	st := NewStore(nil)
	var wg sync.WaitGroup
	const producers = 8
	const perProducer = 1250 // 10,000 events total

	for p := range producers {
		wg.Add(1)
		go func(pid int) {
			defer wg.Done()
			for i := range perProducer {
				st.Enqueue(Event{
					Kind: EventAgentUpserted,
					Agent: &AgentItem{
						ID:     fmt.Sprintf("a-%d-%d", pid, i%10),
						Status: "working",
					},
				})
			}
		}(p)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	for {
		select {
		case <-done:
			snap := st.Drain()
			if len(snap.Agents) != producers*10 {
				t.Fatalf("expected %d unique agents, got %d", producers*10, len(snap.Agents))
			}
			return
		default:
			st.Drain()
		}
	}
}
