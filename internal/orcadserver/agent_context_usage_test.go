package orcadserver

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// A reading is shown only for the conversation and model it was measured on, numbered so readers
// keep the newest; a repeat is no change.
func TestContextUsageFollowsEpochAgentAndModel(t *testing.T) {
	rec := &persistedAgentSession{SessionID: "s", Agent: "omp", Epoch: "e1", Options: map[string]string{"model": "m1"}}
	if contextUsageWire(rec) != nil {
		t.Fatal("a reading before any was measured")
	}
	if noteContextUsageLocked(rec, agentwire.NewContextUsage(20518, 0), 1) || noteContextUsageLocked(rec, nil, 1) {
		t.Fatal("no measurement was stored")
	}
	if !noteContextUsageLocked(rec, agentwire.NewContextUsage(20518, 500000), 1) {
		t.Fatal("a reading was not stored")
	}
	w := contextUsageWire(rec)
	if w == nil || w["usedTokens"] != int64(20518) || w["windowTokens"] != int64(500000) || w["sequence"] != int64(1) {
		t.Fatalf("wire: %v", w)
	}
	if noteContextUsageLocked(rec, agentwire.NewContextUsage(20518, 500000), 2) {
		t.Fatal("a repeat changed the reading")
	}
	noteContextUsageLocked(rec, agentwire.NewContextUsage(30000, 500000), 3)
	if contextUsageWire(rec)["sequence"] != int64(2) {
		t.Fatal("readings are not numbered in order")
	}
	rec.Options["model"] = "m2"
	if contextUsageWire(rec) != nil {
		t.Fatal("a reading of another model was shown")
	}
	rec.Options["model"] = "m1"
	rec.Epoch = "e2"
	if contextUsageWire(rec) != nil {
		t.Fatal("a reading from before a reset was shown")
	}
	noteContextUsageLocked(rec, agentwire.NewContextUsage(100, 500000), 4)
	if w := contextUsageWire(rec); w == nil || w["sequence"] != int64(3) || w["epoch"] != "e2" {
		t.Fatalf("after reset: %v", w)
	}
	// A snapshot (and a reconnect's reset) carries the newest reading.
	if page := agentSessionHistoryPageLocked(rec, "tail", nil, 10); page["contextUsage"] == nil {
		t.Fatal("the snapshot page has no reading")
	}
}

// A provider's reading reaches the session through the reducer and is published.
func TestContextUsageEventIsReduced(t *testing.T) {
	m := &agentSessionManager{batches: map[string]*sessionBatch{}}
	rec := &persistedAgentSession{SessionID: "s", Agent: "codex", Epoch: "e1", Options: map[string]string{}}
	fx := m.reduceEventsLocked(rec, []agentwire.Event{{Kind: agentwire.ContextUsageChanged, Context: agentwire.NewContextUsage(1234, 258400)}}, true)
	if !fx.changed || m.batches["s"] == nil || rec.ContextUsage == nil || rec.ContextUsage.Used != 1234 {
		t.Fatalf("fx=%+v batch=%v rec=%+v", fx, m.batches["s"], rec.ContextUsage)
	}
}
