package bots

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
)

func chatTabsState() (*State, Bot) {
	b := Bot{ID: "b", Name: "Scout", Agent: "claude", ChatSessionID: "home"}
	s := NewState()
	s.SetBots([]Bot{b})
	s.SelectedID = b.ID
	s.Details[b.ID] = &Detail{Chats: []Chat{
		{ID: "home", Home: true, Title: "Home"},
		{ID: "newer", Title: "Plan the release", CreatedAt: 20, UpdatedAt: 90},
		{ID: "older", Title: "Fix the build", CreatedAt: 10, UpdatedAt: 50},
		{ID: "gone", Title: "Closed chat", CreatedAt: 5, Closed: true},
		{ID: "room", Title: "Room member", CreatedAt: 6, GroupID: "g"},
	}}
	return s, b
}

// Every chat of the bot has its tab whichever one shows, in an order activity does not change;
// closing a tab keeps it closed until the chat is opened again.
func TestBotChatTabsListEveryChatAndStayClosed(t *testing.T) {
	s, b := chatTabsState()
	tt := mountBot(t, s, Callbacks{Palette: theme.Dark}, b.ID, (*view).tabs, 900, 60)
	click := clicker(t, tt)
	ids := func() []string {
		var out []string
		for _, ch := range newView(s, Callbacks{}).aboutID(b.ID).chatTabs() {
			out = append(out, ch.ID)
		}
		return out
	}
	shown := func(want ...string) {
		t.Helper()
		if got := ids(); !slices.Equal(got, want) {
			t.Fatalf("chat tabs %v, want %v: %v", got, want, tt.Texts())
		}
		for _, title := range []string{"Fix the build", "Plan the release"} {
			id := map[string]string{"Fix the build": "older", "Plan the release": "newer"}[title]
			if tt.HasText(title) != slices.Contains(want, id) {
				t.Fatalf("tab %q shown=%v: %v", title, tt.HasText(title), tt.Texts())
			}
		}
	}
	shown("older", "newer")
	if tt.HasText("Closed chat") || tt.HasText("Room member") {
		t.Fatalf("a closed or a room chat has a tab: %v", tt.Texts())
	}
	// Opening one chat, or one getting newer activity, leaves the others where they were.
	click("Plan the release")
	s.Details[b.ID].Chats[2].UpdatedAt = 500
	s.Rev.Touch()
	settle(tt)
	if s.ChatID != "newer" {
		t.Fatalf("the tab opened chat %q", s.ChatID)
	}
	shown("older", "newer")

	click("Close Plan the release")
	if s.ChatID != "" {
		t.Fatalf("closing the shown chat left %q showing", s.ChatID)
	}
	shown("older")
	// A poll that lists the chat again does not bring its tab back; opening it does.
	s.Details[b.ID] = &Detail{Chats: slices.Clone(s.Details[b.ID].Chats)}
	s.Rev.Touch()
	settle(tt)
	shown("older")
	s.ChatID = "newer"
	s.Rev.Touch()
	settle(tt)
	shown("older", "newer")

	s.ForgetChat(b.ID, "newer")
	settle(tt)
	shown("older")
	if s.ChatID != "" {
		t.Fatalf("a deleted chat still shows: %q", s.ChatID)
	}
}

// A chat's ··· button shows on the row under the pointer and opens its menu, which deletes the
// chat after a confirmation; the Home Chat offers no delete.
func TestPanelChatsDeleteAChatAfterConfirming(t *testing.T) {
	s, b := chatTabsState()
	var deleted []string
	tt := mountBot(t, s, Callbacks{Palette: theme.Dark, OnDeleteChat: func(_ Bot, id string) { deleted = append(deleted, id) }}, b.ID, (*view).panelChats, 380, 700)
	click := clicker(t, tt)
	hover := func(label string) {
		t.Helper()
		if err := tt.Hover(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		settle(tt)
	}
	const actions = "Chat actions for Fix the build"
	if _, shown := tt.Find(actions); shown {
		t.Fatal("a row the pointer is not on shows its actions")
	}
	hover("Home chat")
	if _, shown := tt.Find("Chat actions for Home chat"); shown {
		t.Fatal("the Home Chat offers Delete")
	}
	remove := func() {
		t.Helper()
		hover("Fix the build")
		click(actions)
		if !tt.HasExactText("Open") {
			t.Fatalf("chat actions: %v", tt.Texts())
		}
		click("Delete chat")
	}
	remove()
	if !tt.HasText("Delete this chat?") || len(deleted) != 0 {
		t.Fatalf("delete ran without a confirmation: %v %v", deleted, tt.Texts())
	}
	click("Cancel")
	if tt.HasText("Delete this chat?") || len(deleted) != 0 {
		t.Fatalf("cancel: %v %v", deleted, tt.Texts())
	}
	remove()
	click("Delete")
	if !slices.Equal(deleted, []string{"older"}) || tt.HasText("Delete this chat?") {
		t.Fatalf("deleted %v: %v", deleted, tt.Texts())
	}
}
