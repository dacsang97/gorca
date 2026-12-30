package bots

import (
	"slices"
	"strings"
)

func chatLabel(b Bot, ch Chat) string {
	if ch.Home {
		return "Home chat"
	}
	if ch.Title != "" && ch.Title != b.Name && ch.Title != "New chat" {
		return ch.Title
	}
	if ask := strings.Join(strings.Fields(ch.LastAsk), " "); ask != "" {
		return ask
	}
	return "New chat"
}

func chatMatches(b Bot, ch Chat, q string) bool {
	return strings.Contains(strings.ToLower(chatLabel(b, ch)+" "+ch.LastAsk), q)
}

// standing is what a bot is at, over all its chats.
type standing int

const (
	botIdle standing = iota
	botWorking
	botAsking // waits for the owner
)

// standing tells what b is at; a group's work often runs in its members' own chats.
func (s *State) standing(b Bot, cb Callbacks) standing {
	d := s.Detail(b.ID)
	chats := liveChats(d.Chats, cb)
	if s.NeedsYou(b.ID)+s.PendingTools(b.ID)+d.extraNeeds(chats, nil) > 0 {
		return botAsking
	}
	_, _, at := botActivity(b, chats)
	return at
}

// groupStanding counts g's members that wait for the owner and those at work.
func (s *State) groupStanding(g Group, cb Callbacks) (asking, working int) {
	for _, m := range g.Members {
		b := s.byID(m.BotID)
		if b == nil {
			continue
		}
		switch s.standing(*b, cb) {
		case botAsking:
			asking++
		case botWorking:
			working++
		}
	}
	return asking, working
}

func botActivity(b Bot, chats []Chat) (string, int64, standing) {
	agent := b.Agent
	if i := slices.Index(agents, b.Agent); i >= 0 {
		agent = agentNames[i]
	}
	switch {
	case b.Status == "home_missing":
		return "Home folder missing", 0, botIdle
	case b.Status == "imported":
		return "Ready to import", 0, botIdle
	case b.Paused:
		return agent + " · Paused", 0, botIdle
	}
	var last Chat
	var working bool
	var runningAt int64
	for _, ch := range chats {
		if ch.Closed {
			continue
		}
		if ch.NeedsReply {
			return "Needs you", ch.UpdatedAt, botAsking
		}
		if ch.Status == "running" {
			working = true
			runningAt = max(runningAt, ch.UpdatedAt)
		}
		if ch.GroupID == "" && ch.UpdatedAt > last.UpdatedAt && (ch.LastAnswer != "" || ch.LastAsk != "") {
			last = ch
		}
	}
	if working {
		return "Working…", runningAt, botWorking
	}
	// The bot's latest words say more than what it was asked.
	said := last.LastAnswer
	if said == "" {
		said = last.LastAsk
	}
	if said = strings.Join(strings.Fields(said), " "); said != "" && (last.Home || chatLabel(b, last) != said) {
		return said, last.UpdatedAt, botIdle
	}
	if b.Specialty != "" {
		return b.Specialty, last.UpdatedAt, botIdle
	}
	return agent, last.UpdatedAt, botIdle
}

// homeFirst puts the bot's open Home Chat at the head of its chats and keeps the others' order: it
// is the one chat that always shows, never folded under "Show older".
func homeFirst(chats []Chat) []Chat {
	i := slices.IndexFunc(chats, func(ch Chat) bool { return ch.Home && !ch.Closed })
	if i <= 0 {
		return chats
	}
	return slices.Concat([]Chat{chats[i]}, chats[:i], chats[i+1:])
}

func liveChats(chats []Chat, cb Callbacks) []Chat {
	if cb.LiveChat != nil && len(chats) > 0 {
		cloned := false
		for i, ch := range chats {
			if live := cb.LiveChat(ch); live != ch {
				if !cloned {
					chats = slices.Clone(chats)
					cloned = true
				}
				chats[i] = live
			}
		}
	}
	return chats
}

func firstAnswerLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSpace(line)
}
