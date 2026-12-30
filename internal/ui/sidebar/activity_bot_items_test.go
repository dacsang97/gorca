package sidebar

import (
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestInboxReadsAndClearsBotItemsOnTheirOwnMachine(t *testing.T) {
	s := NewState()
	s.SetActivity(true)
	at := time.Now().UnixMilli()
	items := []BotItemActivity{
		{Bot: &BotMark{Name: "Sam"}, BotID: "shared", UID: "one", Number: 1, Title: "Choose a branch", OthersLast: 5, At: at - 1000, Unread: true},
		{Bot: &BotMark{Name: "Pat"}, MachineID: "remote", BotID: "shared", UID: "one", Number: 1, Title: "Ship today?", OthersLast: 9, At: at, Unread: true},
	}
	var opened BotItemActivity
	var actions []BotItemAction
	cb := Callbacks{
		Palette: theme.Dark, RailVisible: rx.Const(true),
		Machines:      rx.Const([]MachineCatalog{{Name: "Here", Active: true}, {ID: "remote", Name: "There"}}),
		BotItems:      func() []BotItemActivity { return items },
		OnOpenBotItem: func(row BotItemActivity) { opened = row },
		OnMarkBotItems: func(rows []BotItemActivity, action BotItemAction) {
			actions = append(actions, action)
			for _, row := range rows {
				i := slices.IndexFunc(items, func(it BotItemActivity) bool {
					return it.MachineID == row.MachineID && it.BotID == row.BotID && it.UID == row.UID
				})
				if i < 0 || row.OthersLast != items[i].OthersLast {
					t.Fatalf("wrong activity target: %+v", row)
				}
				if action == ClearBotItem {
					items = slices.Delete(items, i, i+1)
				} else {
					items[i].Unread = action == UnreadBotItem
				}
			}
			s.Rev.Touch()
		},
	}
	tester := newTester(t, func() { Render(s, nil, cb) }, 320, 600)
	tester.Frame()
	click := func(name string) {
		t.Helper()
		if err := tester.Click(name); err != nil {
			t.Fatal(err, tester.Texts())
		}
		tester.Frame()
	}
	click("Pat")
	if opened.MachineID != "remote" || opened.OthersLast != 9 || opened.Number != 1 {
		t.Fatalf("opened the wrong item: %+v", opened)
	}
	click("Mark all as read")
	if items[0].Unread || items[1].Unread {
		t.Fatalf("mark all skipped a real item: %v", items)
	}
	for _, action := range []string{"Mark as unread", "Clear"} {
		if err := tester.Hover("Pat"); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		click(action)
	}
	if !slices.Equal(actions, []BotItemAction{ReadBotItem, UnreadBotItem, ClearBotItem}) || tester.HasText("Ship today?") || !tester.HasText("Choose a branch") || len(s.ActivityCleared) != 0 {
		t.Fatalf("clearing a bot item touched another device or agent: %v, %v, %v", actions, tester.Texts(), s.ActivityCleared)
	}
}
