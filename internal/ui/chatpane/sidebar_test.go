package chatpane

import (
	"testing"
	"time"
)

func TestSidebarActivityFollowsLiveTurn(t *testing.T) {
	now := time.Now()
	s := newChat(t, snapshot(t, true, nil, row("u", 1, userMsg("Review this"), observedAt(now))))
	if ask, at, working, ok := s.SidebarActivity(); !ok || !working || ask != "Review this" || at != now.UnixMilli() {
		t.Fatal(ask, at, working, ok)
	}
	s.feed(batch(t, testEpoch, false, row("a", 2, assistantMsg("Done", false), observedAt(now.Add(time.Minute)))))
	if ask, at, working, ok := s.SidebarActivity(); !ok || working || ask != "Review this" || at != now.Add(time.Minute).UnixMilli() {
		t.Fatal(ask, at, working, ok)
	}
}
