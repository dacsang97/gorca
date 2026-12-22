package chatpane

import "github.com/dacsang97/gorca/internal/orcarpc"

// ForkSupport is what a chat can fork: nothing, not yet known (drawn disabled), or known.
type ForkSupport int

const (
	ForkNone ForkSupport = iota
	ForkUnknown
	ForkKnown
)

// ForkSupport says whether the host offers Fork for the chat's agent. Until the host has listed its
// agents it is unknown; a host whose list says nothing of Fork does not offer it, and is never sent
// a fork (an older host would open an empty chat instead).
func (s *SessionState) ForkSupport() ForkSupport {
	agent := s.Agent()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agents == nil || agent == "" {
		return ForkUnknown
	}
	for _, a := range s.agents {
		if a.ID == agent || a.Agent == agent {
			if a.Capabilities.Fork != "" {
				return ForkKnown
			}
			return ForkNone
		}
	}
	return ForkNone
}

// Epoch is the journal epoch the chat's rows were read in.
func (s *SessionState) Epoch() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.journal.Epoch
}

// ForkableReply says a row is a reply Fork can copy through: the agent's own finished words at
// the top level of a turn, not words it posted with a tool, a sub-agent's or ones the runtime wrote.
func ForkableReply(it *orcarpc.ChatItem) bool {
	if it == nil || it.ItemID == "" {
		return false
	}
	b := it.Body
	return b.Kind == "message" && b.Role == "assistant" && !b.BotReply && b.Origin == "" &&
		it.ParentItemID == "" && it.TurnItemID() != "" && b.State != "running" && b.MessageText() != ""
}
