package bots

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestBotItemKeysInPanelAndReply(t *testing.T) {
	b := Bot{ID: "scout", Name: "Scout"}
	keys := ItemKeys{
		ItemNext:     {Mods: ui.Cmd, Key: ui.KeyJ},
		ItemPrevious: {Mods: ui.Cmd, Key: ui.KeyU},
		ItemBack:     {Mods: ui.Cmd, Key: ui.KeyY},
	}
	s, tt, click := rightPanelTester(t, b, 400, Callbacks{ItemKeys: &keys})
	s.Details[b.ID].Items = []Item{
		{Number: 1, UID: "one", BotID: b.ID, Title: "First review", Status: "working", LastActivityAt: 100},
		{Number: 2, UID: "two", BotID: b.ID, Title: "Second review", Status: "working"},
	}
	s.Rev.Touch()
	settle(tt)
	click("First review")
	press := func(key ui.KeyShortcut, want int) {
		t.Helper()
		tt.Key(key.Mods, key.Key)
		settle(tt)
		if s.Panel.item != want {
			t.Fatalf("after %v got item %d, want %d", key, s.Panel.item, want)
		}
	}
	press(DefaultItemKeys()[ItemNext], 1)
	press(keys[ItemNext], 2)
	click("Reply to item")
	tt.Type("pending reply")
	press(ui.KeyShortcut{Key: ui.KeyEscape}, 2)
	press(DefaultItemKeys()[ItemBack], 2)
	press(keys[ItemPrevious], 1)
	press(keys[ItemBack], 0)
	keys = ItemKeys{}
	click("First review")
	press(DefaultItemKeys()[ItemNext], 1)
	press(ui.KeyShortcut{Key: ui.KeyEscape}, 0)
}
