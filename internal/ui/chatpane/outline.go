package chatpane

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// promptOutline is the list that finds a prompt of the chat.
type promptOutline struct {
	open  *ui.Signal[bool]
	query *ui.Signal[string]
	// index is the match the arrow keys are on.
	index *ui.Signal[int]
	// focus asks the search field to take the focus; asks counts the requests.
	focus bool
	asks  *ui.Signal[int]
}

func newPromptOutline() promptOutline {
	return promptOutline{open: ui.NewSignal(false), query: ui.NewSignal(""), index: ui.NewSignal(0), asks: ui.NewSignal(0)}
}

// show opens the list with the focus in its search field.
func (o *promptOutline) show() {
	o.focus = true
	o.open.Set(true)
	o.asks.Set(o.asks.Peek() + 1)
}

func (s *SessionState) closeOutline() {
	s.outline.open.Set(false)
	s.FocusComposer()
}

func (v *view) renderOutline() {
	o, p := &v.s.outline, v.p
	ui.Show(o.open, v.renderOutlineCard, func() {
		ui.Show(func() bool { return len(v.prompts.Get()) > 1 }, func() {
			ui.Row().Style(style.Position(style.Absolute), style.Right(theme.Space1), style.Top(theme.Space2)).Children(func() {
				uikit.ActionIcon(icons.ListFilter, p, uikit.ActionIconProps{Title: "Find prompts", Tooltip: "Find prompts", BoxSize: theme.ControlXS, GlyphSize: 14}).
					Style(style.Radius(theme.RadiusPill), style.Background(p.BgElevated)).OnClick(o.show)
			})
		})
	})
}

// outlineMatches are the prompts whose words hold the query.
func (v *view) outlineMatches(query *ui.Memo[string]) *ui.Memo[[]string] {
	s := v.s
	return v.rowIDs(func() []string {
		q := query.Get()
		if q == "" {
			return s.tl.prompts
		}
		var out []string
		for _, id := range s.tl.prompts {
			_, words := splitReply(s.tl.byID[id].Body.MessageText())
			if strings.Contains(strings.ToLower(words), q) {
				out = append(out, id)
			}
		}
		return out
	})
}

func (v *view) renderOutlineCard() {
	s, p := v.s, v.p
	o := &s.outline
	query := ui.NewMemo(func() string { return strings.ToLower(strings.TrimSpace(o.query.Get())) })
	matches := v.outlineMatches(query)
	// at is the match the keys are on, among those there are.
	at := ui.NewMemo(func() int { return max(0, min(o.index.Get(), len(matches.Get())-1)) })
	var list *ui.ListElement[string, string]
	jump := func(id string) {
		s.scrollToRow(id, style.Start)
		s.closeOutline()
	}
	move := func(to int) {
		o.index.Set(to)
		if list != nil {
			list.ScrollTo(to, 0)
		}
	}
	ui.Column().Style(style.Position(style.Absolute), style.Top(theme.Space2), style.Right(theme.Space3), style.Left(theme.Space3), style.Align(style.End)).PassThrough(true).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MaxWidth(380), style.Padding(theme.Space2), style.Gap(theme.Space1), style.Radius(theme.RadiusLG), style.Background(p.BgElevated), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), p.Elevate(theme.ElevationCard)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Space1)).Children(func() {
				field := uikit.Input(o.query, p, uikit.InputProps{Prefix: icons.Search, Label: "Search prompts", Placeholder: "Search prompts", Clearable: true, Grow: true})
				field.OnChange(func() {
					o.index.Set(0)
					if list != nil {
						list.ScrollTo(0, style.Start)
					}
				})
				field.OnTextKey(func(k ui.TextKey) bool {
					found, on := ui.Untrack(matches.Get), ui.Untrack(at.Get)
					if k.Mods != 0 {
						return false
					}
					switch k.Key {
					case ui.KeyUp:
						move(max(0, on-1))
					case ui.KeyDown:
						move(max(0, min(len(found)-1, on+1)))
					case ui.KeyEnter:
						if len(found) > 0 {
							jump(found[on])
						}
					default:
						return false
					}
					return true
				})
				if o.focus {
					o.focus = false
					field.AutoFocus()
				}
				ui.Watch(o.asks.Get, func(_, _ int) {
					if o.focus {
						o.focus = false
						field.Focus()
					}
				})
				uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Close prompt list"}).OnClick(s.closeOutline)
			})
			ui.Show(func() bool { return len(matches.Get()) > 0 }, func() {
				size := v.root.Size()
				list = ui.List(matches, func(id string) string { return id }, func(id string, _ ui.ListRow) {
					v.renderOutlineRow(id, query, func() bool { return matches.Get()[at.Get()] == id }, jump)
				}).RowHeight(theme.ControlMD)
				list.Style(style.Width(style.Fill), style.Height(func() float32 {
					rows := float32(min(6, len(matches.Get()))) * theme.ControlMD
					return min(rows, max(theme.ControlMD, size.Get().Height/3))
				}))
				ui.OnCleanup(func() { list = nil })
			}, func() {
				ui.Text("No matching prompts").Style(style.Padding(theme.Space2), style.FontSize(theme.FontSM), style.TextColor(p.TextMuted))
			})
			ui.Row().Style(style.Width(style.Fill), style.Padding(0, theme.Space2, 0, theme.Space2), style.Align(style.Center)).Children(func() {
				ui.Text(func() string { return fmt.Sprintf("%d of %d prompts", len(matches.Get()), len(v.prompts.Get())) }).
					Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.Grow(1))
				if v.cb.OnLoadOlder == nil {
					return
				}
				loading := follow(s, func() bool { return s.f.loadingOlder })
				failed := follow(s, func() bool { return s.f.olderErr != "" })
				ui.Show(follow(s, func() bool { return s.f.hasOlder && s.f.reachable }), func() {
					uikit.Button(func() string {
						switch {
						case loading.Get():
							return "Loading…"
						case failed.Get():
							return "Retry"
						}
						return "Load earlier"
					}, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: loading.Get}).OnClick(func() { s.loadOlder(v.cb) })
				})
			})
		})
	})
}

func (v *view) renderOutlineRow(id string, query *ui.Memo[string], on func() bool, jump func(string)) {
	p := v.p
	r := v.row(id, false)
	label := ui.NewMemo(func() string {
		line, q := messageLine(r.body()), query.Get()
		if q == "" || strings.Contains(strings.ToLower(line), q) {
			return line
		}
		_, words := splitReply(r.body().MessageText())
		return strings.Join(strings.Fields(words), " ")
	})
	active, lit := style.Background(p.BgActive), style.Background(p.FillTertiary)
	ui.ButtonBase().Style(style.Width(style.Fill), style.Height(theme.ControlMD), style.Padding(0, theme.Space2, 0, theme.Space2), style.Gap(theme.Space2), style.Radius(theme.RadiusSM), style.Justify(style.Start), style.Cursor(style.CursorPointer),
		style.Hover(lit), style.Focused(lit), style.When(on, active, style.Hover(active), style.Focused(active))).
		Label(func() string { return "Jump to " + label.Get() }).Tooltip(label).
		Children(func() {
			ui.Icon(icons.MessageSquare).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.NoShrink(true), style.TextColor(p.TextMuted))
			ui.Text(label).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"), style.TextColor(p.TextPrimary), style.FontSize(theme.FontBase))
			came := ui.NewMemo(func() int64 { return r.it.Get().ObservedAt })
			ui.Show(func() bool { return came.Get() > 0 }, func() {
				ui.Text(func() string { return messageTime(v.localTime(came.Get()), v.now()) }).
					Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.NoShrink(true))
			})
		}).
		OnClick(func() { jump(id) })
}
