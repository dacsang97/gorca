package orcadserver

import (
	"testing"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
)

func TestAgentHookPiFamilyResumeFencesPriorVisits(t *testing.T) {
	for _, provider := range []string{agenthooks.ProviderPi, agenthooks.ProviderOmp} {
		t.Run(provider, func(t *testing.T) {
			b := &paneHookBinding{persistedPaneHookBinding: persistedPaneHookBinding{IncarnationID: "inc", Generation: 1}}
			m := &agentHookManager{enabled: true, generation: 1, byHandle: map[string]*paneHookBinding{"term_pi": b}}
			session := ptyhost.Session{SessionID: "term_pi", IncarnationID: "inc", IsAlive: true}
			send := func(id string, epoch, seq uint64, kind, childState string, want bool) {
				t.Helper()
				ev := agenthooks.EventRequest{
					Provider: provider, SessionID: id, PiSessionEpoch: epoch, Seq: seq,
					Kind: kind, ChildState: childState, ChildID: "reviewer",
				}
				if got, _, _ := m.applyEventLocked(b, ev); got != want {
					t.Fatalf("%s %s visit %d accepted = %t, want %t", id, kind, epoch, got, want)
				}
			}
			send("source", 1, 1, agenthooks.KindSessionStart, "", true)
			send("source", 1, 0, agenthooks.KindChildUpdate, "working", true)
			send("other", 2, 1, agenthooks.KindSessionStart, "", true)
			if got := m.LookupStatus(session); got == nil || len(got.Children) != 0 {
				t.Fatalf("new session inherited children: %+v", got)
			}
			send("source", 3, 0, agenthooks.KindChildUpdate, "working", false) // no session-start proof yet
			send("source", 3, 1, agenthooks.KindSessionStart, "", true)
			send("source", 3, 0, agenthooks.KindChildUpdate, "working", true)
			send("source", 1, 0, agenthooks.KindChildUpdate, "done", false)
			send("source", 1, 100, agenthooks.KindTurnEnd, "", false)
			send("other", 2, 101, agenthooks.KindSessionStart, "", false)
			if got := m.LookupStatus(session); got == nil || got.State != "working" || len(got.Children) != 1 {
				t.Fatalf("resumed child did not hold the pane: %+v", got)
			}
			send("source", 3, 0, agenthooks.KindChildUpdate, "done", true)
			if got := m.LookupStatus(session); got == nil || got.State != "done" || len(got.Children) != 0 {
				t.Fatalf("resumed child did not clear on completion: %+v", got)
			}
		})
	}
}
