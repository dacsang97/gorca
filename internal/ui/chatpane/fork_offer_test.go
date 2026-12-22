package chatpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestForkOfferFollowsTheHost(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil, turnDone("turn-1", 1)))
	s.journal.Agent = "claude"
	s.SetAgents(nil)
	s.Rev.Touch()
	if got := s.ForkSupport(); got != ForkUnknown {
		t.Fatalf("before the host listed its agents: %v", got)
	}
	var plain, forking orcarpc.RegisteredAgent
	plain.ID, forking.ID = "claude", "claude"
	forking.Capabilities.Fork = "portable"
	s.SetAgents([]orcarpc.RegisteredAgent{plain})
	s.Rev.Touch()
	if got := s.ForkSupport(); got != ForkNone {
		t.Fatalf("an older host: %v", got)
	}
	s.SetAgents([]orcarpc.RegisteredAgent{forking})
	s.Rev.Touch()
	if got := s.ForkSupport(); got != ForkKnown {
		t.Fatalf("a host that forks: %v", got)
	}

	reply := func(edit func(*orcarpc.ChatItem)) *orcarpc.ChatItem {
		it := &orcarpc.ChatItem{
			ItemID: "a1", TurnScope: &orcarpc.ChatTurnScope{Kind: "turn", TurnItemID: "turn-1"},
			Body: orcarpc.ChatBody{Kind: "message", Role: "assistant", State: "completed", Blocks: []orcarpc.ChatBlock{{Type: "text", Text: "Done."}}},
		}
		if edit != nil {
			edit(it)
		}
		return it
	}
	if !ForkableReply(reply(nil)) {
		t.Fatal("a finished reply")
	}
	for name, edit := range map[string]func(*orcarpc.ChatItem){
		"posted with a tool": func(it *orcarpc.ChatItem) { it.Body.BotReply = true },
		"a sub-agent's":      func(it *orcarpc.ChatItem) { it.ParentItemID = "tool-1" },
		"still running":      func(it *orcarpc.ChatItem) { it.Body.State = "running" },
		"outside a turn":     func(it *orcarpc.ChatItem) { it.TurnScope = nil },
		"the owner's":        func(it *orcarpc.ChatItem) { it.Body.Role = "user" },
		"no words":           func(it *orcarpc.ChatItem) { it.Body.Blocks = nil },
	} {
		if ForkableReply(reply(edit)) {
			t.Errorf("%s offered Fork", name)
		}
	}
}
