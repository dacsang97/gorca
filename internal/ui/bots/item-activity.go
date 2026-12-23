package bots

import (
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type ItemEvent struct {
	Kind  string
	At    int64
	Actor struct{ Kind string }
	Body  struct {
		Text, Note, To string
		Asks           []Question
	}
}

type itemActivity struct {
	number        int
	version       int64
	events        []ItemEvent
	loading, more bool
	err           error
}

func findItem(d *Detail, number int) *Item {
	for i := range d.Items {
		if number != 0 && d.Items[i].Number == number {
			return &d.Items[i]
		}
	}
	return nil
}

// itemPage is one item of the bot's panel, with its related chat and activity.
func (v *view) itemPage(number int) {
	last := Item{Number: number}
	item := rx.DeriveDeep(func() Item {
		if it := findItem(v.detail(), number); it != nil {
			last = *it
		}
		return last
	}).Get
	v.panelBack(fmt.Sprintf("Item #%d", number))
	ui.ScrollView().Key("detail-item").Style(fill, style.Height(style.Fill)).Children(func() {
		ui.Column().Style(fill, style.Padding(0, 10, 0, 10)).Children(func() {
			ui.Column().Style(fill, style.Padding(theme.Space2), style.Gap(theme.Space2)).Children(func() {
				v.itemCard(item)
				v.relatedChat(item)
				if v.cb.LoadItemEvents != nil {
					v.itemActivity(item)
				}
			})
		})
	})
}

func (v *view) relatedChat(item func() Item) {
	related := ui.NewMemo(func() chatRow {
		if id := item().ChatID; id != "" {
			for _, ch := range v.detail().Chats {
				if ch.ID == id && !ch.Closed {
					return chatRow{id: id, label: chatLabel(v.bot(), ch), home: ch.Home}
				}
			}
		}
		return chatRow{}
	}).Get
	ui.Show(func() bool { return related().id != "" }, func() {
		v.panelRow("item-chat", rx.Const("Open related chat"), func() string { return related().label }, icons.MessageSquare, func() {
			v.openBot(v.botID)
			v.s.ChatID = choose(related().home, "", related().id)
		})
	})
}

// itemActivity shows what happened to the item, read again as its version changes.
func (v *view) itemActivity(item func() Item) {
	d := &v.s.Panel
	load := func() {
		it := item()
		a := &itemActivity{number: it.Number, version: it.Version, loading: true}
		v.change(func() { d.activity = a })
		v.cb.LoadItemEvents(v.bot(), it, func(events []ItemEvent, more bool, err error) {
			v.change(func() { a.loading, a.events, a.more, a.err = false, events, more, err })
		})
	}
	ui.Watch(func() bool {
		it := item()
		v.s.Rev.Track()
		return d.activity == nil || d.activity.number != it.Number || d.activity.version != it.Version
	}, func(stale, _ bool) {
		if stale {
			load()
		}
	})
	activity := v.read(func() itemActivity {
		if d.activity == nil {
			return itemActivity{loading: true}
		}
		return *d.activity
	})
	loading := func() bool { return activity().loading }
	uikit.SectionHeader("Activity", countText(func() int { return len(activity().events) }), v.p, func() {
		ui.Show(rx.Not(loading), func() { v.panelIcon("Refresh item activity", icons.Refresh, load) })
	})
	ui.Show(loading, func() { v.panelNote("Loading activity…") }, func() {
		problem := func() string {
			if err := activity().err; err != nil {
				return err.Error()
			}
			return ""
		}
		ui.Show(func() bool { return problem() != "" }, func() { v.panelNote(problem) }, func() { v.itemEvents(activity) })
	})
}

func (v *view) itemEvents(activity func() itemActivity) {
	type event struct {
		index      int
		head, text string
	}
	events := rx.DeriveDeep(func() []event {
		var rows []event
		for i, e := range activity().events {
			who := e.Actor.Kind
			switch who {
			case "owner":
				who = "You"
			case "bot":
				who = v.bot().Name
			case "orca":
				who = "Orca"
			}
			rows = append(rows, event{i, who + " · " + time.UnixMilli(e.At).Format("2 Jan, 15:04"), e.text()})
		}
		return rows
	})
	ui.For(events, func(e event) int { return e.index }, func(e event) {
		ui.Column().Style(fill, style.Padding(theme.Space2), style.Gap(theme.Space1)).Children(func() {
			ui.Text(e.head).Style(style.FontSize(theme.FontXS), style.TextColor(v.p.TextMuted))
			ui.Text(e.text).Style(style.FontSize(theme.FontBase), style.TextColor(v.p.TextPrimary)).Selectable()
		})
	})
	ui.Show(func() bool { return activity().more }, func() { v.panelNote("Showing the first 100 events.") })
}

func (e ItemEvent) text() string {
	text := e.Body.Text
	if e.Body.To != "" {
		text = "Status · " + strings.ReplaceAll(e.Body.To, "_", " ")
	}
	if e.Body.Note != "" {
		text = strings.TrimSpace(text + "\n" + e.Body.Note)
	}
	for _, ask := range e.Body.Asks {
		text = strings.TrimSpace(text + "\n" + ask.Text)
	}
	if text == "" {
		text = strings.ReplaceAll(e.Kind, "_", " ")
	}
	return orcarpc.PlainBotMentions(text)
}
