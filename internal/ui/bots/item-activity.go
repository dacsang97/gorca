package bots

import (
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

func renderItemActivity(c *ui.Context, s *State, b Bot, it Item, cb Callbacks) {
	p, d := cb.Palette, &s.Panel
	ui.Column(c).FillWidth().Padding(theme.Space2).Gap(theme.Space2).Children(func() {
		renderItem(c, s, b, it, cb)
		if it.ChatID != "" {
			for _, ch := range s.Detail(b.ID).Chats {
				if ch.ID != it.ChatID || ch.Closed {
					continue
				}
				if panelRow(c, "item-chat", "Open related chat", chatLabel(b, ch), icons.MessageSquare, p) {
					openBot(s, cb, b.ID)
					s.ChatID = ch.ID
					if ch.Home {
						s.ChatID = ""
					}
				}
				break
			}
		}
		if cb.LoadItemEvents == nil {
			return
		}
		if d.activity == nil || d.activity.number != it.Number || d.activity.version != it.Version {
			a := &itemActivity{number: it.Number, version: it.Version, loading: true}
			d.activity = a
			cb.LoadItemEvents(b, it, func(events []ItemEvent, more bool, err error) {
				a.loading, a.events, a.more, a.err = false, events, more, err
			})
		}
		a := d.activity
		uikit.SectionHeader(c, "Activity", len(a.events), p, func() {
			if !a.loading && panelIcon(c, "Refresh item activity", icons.Refresh, p) {
				d.activity = nil
			}
		})
		if a.loading {
			panelNote(c, "Loading activity…", p)
			return
		}
		if a.err != nil {
			panelNote(c, a.err.Error(), p)
			return
		}
		for _, event := range a.events {
			who := event.Actor.Kind
			switch who {
			case "owner":
				who = "You"
			case "bot":
				who = b.Name
			case "orca":
				who = "Orca"
			}
			text := event.Body.Text
			if event.Body.To != "" {
				text = "Status · " + strings.ReplaceAll(event.Body.To, "_", " ")
			}
			if event.Body.Note != "" {
				text = strings.TrimSpace(text + "\n" + event.Body.Note)
			}
			for _, ask := range event.Body.Asks {
				text = strings.TrimSpace(text + "\n" + ask.Text)
			}
			if text == "" {
				text = strings.ReplaceAll(event.Kind, "_", " ")
			}
			ui.Column(c).FillWidth().Padding(theme.Space2).Gap(theme.Space1).Children(func() {
				ui.Text(c, who+" · "+time.UnixMilli(event.At).Format("2 Jan, 15:04")).FontSize(theme.FontXS).TextColor(p.TextMuted)
				ui.Text(c, text).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap().Selectable()
			})
		}
		if a.more {
			panelNote(c, "Showing the first 100 events.", p)
		}
	})
}
