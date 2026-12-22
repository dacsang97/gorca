package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func statusTone(st string) uikit.Tone {
	switch st {
	case "needs_you":
		return uikit.ToneWarning
	case "done":
		return uikit.ToneSuccess
	case "waiting":
		return uikit.ToneInfo
	case "canceled":
		return uikit.ToneNeutral
	}
	return uikit.ToneAccent
}

// items is the page of the bot's suggestions, workers and items.
func (v *view) items() {
	empty := func() bool {
		d := v.detail()
		return len(d.Items) == 0 && len(d.Suggestions) == 0 && len(d.Work) == 0
	}
	ui.Show(empty, func() {
		uikit.EmptyState(icons.CircleCheck, "No open items", func() string {
			return "What " + v.bot().Name + " is doing for you, and what it needs from you, shows here."
		}, "", v.p, nil)
	}, func() { scrollPage(v.itemRows) })
}

func (v *view) itemRows() {
	suggestions := rx.DeriveDeep(func() []Suggestion { return slices.Clone(v.detail().Suggestions) })
	ui.For(suggestions, func(x Suggestion) string { return x.ID }, func(x Suggestion) {
		uikit.SettingRow(x.Title, x.Why, nil, v.p, func() { v.suggestionActions(x.ID, nil) })
	})
	work := rx.DeriveDeep(func() []Work { return slices.Clone(v.detail().Work) })
	ui.For(work, func(w Work) string { return w.DispatchID }, func(w Work) {
		title := w.TaskID
		if title == "" {
			title = w.DispatchID
		}
		uikit.SettingRow(title, w.WorkerStatus+" "+w.PR, nil, v.p, func() {
			v.action("work-"+w.DispatchID, "Open chat", rx.Const(w.ChatID == ""), func() { v.s.ChatID, v.s.Tab = w.ChatID, TabChat })
		})
	})
	items := rx.DeriveDeep(func() []Item { return slices.Clone(v.detail().Items) })
	ui.ForStore(items, func(it Item) int { return it.Number }, func(it *ui.Store[Item]) { v.itemCard(it.Get) })
}

// suggestionActions starts or dismisses a suggestion. noStart may be nil.
func (v *view) suggestionActions(id string, noStart func() bool) {
	busy := v.busy(id)
	for _, act := range []string{"Start", "Dismiss"} {
		v.action(act+id, act, func() bool { return busy() || act == "Start" && rx.On(noStart) }, func() {
			if v.cb.OnSuggestion != nil {
				v.cb.OnSuggestion(v.bot(), id, strings.ToLower(act))
			}
		})
	}
}

// itemCard shows one item, which it follows, with the owner's reply and answers.
func (v *view) itemCard(item func() Item) {
	s, p := v.s, v.p
	number := ui.Untrack(item).Number
	line := func(get func(Item) string, attrs ...style.Attr) {
		text := func() string { return get(item()) }
		ui.Show(func() bool { return text() != "" }, func() { ui.Text(text).Style(attrs...) })
	}
	after := func(prefix, text string) string { return choose(text == "", "", prefix+text) }
	ui.Column().Style(fill, style.Padding(12, 10), style.Gap(8), style.Radius(theme.RadiusMD), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
		ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Textf("#%d", number).Style(v.small(p.TextMuted), style.NoShrink(true))
			ui.Text(func() string { return item().Title }).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), grow)
			ui.DynamicOn(func() string { return item().Status }, func(status string) {
				uikit.StatusBadge(strings.ReplaceAll(status, "_", " "), statusTone(status), p)
			})
		})
		ui.Show(func() bool { return item().Description != "" }, func() {
			ui.Text(func() string { return item().Description }).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary)).Selectable()
		})
		line(func(it Item) string { return after("Waiting on ", it.WaitingOn) }, v.small(p.TextSecondary))
		ui.Show(func() bool { return item().Stale }, func() { uikit.Tag("Stale", p, uikit.TagProps{Tone: uikit.ToneWarning}) })
		line(func(it Item) string { return after("Done means: ", it.DoneMeans) }, v.small(p.TextMuted))

		key := fmt.Sprintf("item-%s-%d", v.botID, number)
		draft := v.read(func() string { return s.Drafts[key] })
		busy := v.busy(key)
		unready := func() bool { return busy() || strings.TrimSpace(draft()) == "" }
		reply := func() {
			if !unready() {
				v.cb.OnItemChange(v.bot(), item(), key, draft())
			}
		}
		v.input(draft, func(text string) { s.Drafts[key] = text }, uikit.InputProps{Label: "Reply to item", Placeholder: "Leave a comment"}).
			OnSubmit(func() { v.change(reply) }).Key(key)
		ui.Row().Style(fill, style.Gap(theme.Space2), style.Wrap(true)).Children(func() {
			v.action(key+"-comment", "Reply", unready, reply)
			ui.Show(func() bool { st := item().Status; return st != "done" && st != "canceled" }, func() {
				v.action(key+"-done", "Mark done", busy, func() { v.cb.OnItemChange(v.bot(), item(), key, "") })
			})
		})
		v.questions(item, number)
	})
}

// questions are what a waiting item asks the owner, with a button for each answer.
func (v *view) questions(item func() Item, number int) {
	type ask struct {
		index int
		Question
	}
	asks := rx.DeriveDeep(func() []ask {
		it := item()
		if it.Status != "needs_you" {
			return nil
		}
		asks := make([]ask, len(it.Questions))
		for i, q := range it.Questions {
			q.Options = slices.Clone(q.Options)
			asks[i] = ask{i, q}
		}
		return asks
	})
	ui.For(asks, func(q ask) int { return q.index }, func(q ask) {
		key := fmt.Sprintf("answer-%s-%d-%d", v.botID, number, q.index)
		busy := v.busy(key)
		ui.Text(q.Text).Style(style.FontSize(theme.FontBase), style.TextColor(v.p.TextPrimary))
		ui.Row().Style(fill, style.Gap(8), style.Wrap(true)).Children(func() {
			for i, option := range q.Options {
				label, variant := option, uikit.BtnDefault
				if q.Recommended == i+1 {
					label, variant = label+" (recommended)", uikit.BtnPrimary
				}
				uikit.Button(label, v.p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Disabled: busy}).
					Key(fmt.Sprintf("%s-%d", key, i)).OnClick(func() {
					if v.cb.OnAnswer != nil {
						v.change(func() {
							v.s.Busy[key] = true
							v.cb.OnAnswer(v.bot(), item(), q.index, option, key)
						})
					}
				})
			}
		})
	})
}
