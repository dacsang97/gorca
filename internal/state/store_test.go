package state

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

func TestSortAgentsIgnoresActivityWithinAStatus(t *testing.T) {
	base := time.UnixMilli(1_700_000_000_000)
	first := &AgentItem{ID: "b", RolledUrgency: UrgencyWorking, StateSince: base.Add(time.Minute), UpdatedAt: base}
	second := &AgentItem{ID: "a", RolledUrgency: UrgencyWorking, StateSince: base, UpdatedAt: base}
	items := []*AgentItem{second, first}
	SortAgents(items)
	if items[0] != first {
		t.Fatalf("most recently started agent should lead, got %s", items[0].ID)
	}
	// The older agent keeps streaming output; its place must not change.
	second.UpdatedAt = base.Add(time.Hour)
	SortAgents(items)
	if items[0] != first || items[1] != second {
		t.Fatalf("activity reshuffled the list: %s, %s", items[0].ID, items[1].ID)
	}
}

func TestStoreKeepsStateSinceUntilStatusChanges(t *testing.T) {
	s := NewStore(nil)
	start := time.UnixMilli(1_700_000_000_000)
	upsert := func(status string, at time.Time) AgentItem {
		s.Enqueue(Event{Kind: EventAgentUpserted, Agent: &AgentItem{ID: "a", Status: status, UpdatedAt: at}})
		s.Drain()
		s.snapMu.RLock()
		defer s.snapMu.RUnlock()
		return s.agentsByID["a"]
	}
	if got := upsert("working", start); !got.StateSince.Equal(start) {
		t.Fatalf("first status should start at its update, got %v", got.StateSince)
	}
	if got := upsert("working", start.Add(time.Minute)); !got.StateSince.Equal(start) {
		t.Fatalf("output within a status moved StateSince to %v", got.StateSince)
	}
	if got := upsert("done", start.Add(2*time.Minute)); !got.StateSince.Equal(start.Add(2 * time.Minute)) {
		t.Fatalf("status change should restart StateSince, got %v", got.StateSince)
	}
}

func TestStoreTrustsHostStateSince(t *testing.T) {
	s := NewStore(nil)
	began := time.UnixMilli(1_700_000_000_000)
	upsert := func(status string, since time.Time) AgentItem {
		s.Enqueue(Event{Kind: EventAgentUpserted, Agent: &AgentItem{ID: "a", Status: status, UpdatedAt: began.Add(time.Hour), StateSince: since}})
		s.Drain()
		s.snapMu.RLock()
		defer s.snapMu.RUnlock()
		return s.agentsByID["a"]
	}
	if got := upsert("working", began); !got.StateSince.Equal(began) {
		t.Fatalf("host status start replaced by %v", got.StateSince)
	}
	// A new status of the same urgency still restarts at the host's time.
	if got := upsert("working", began.Add(time.Minute)); !got.StateSince.Equal(began.Add(time.Minute)) {
		t.Fatalf("host status restart ignored, got %v", got.StateSince)
	}
}
