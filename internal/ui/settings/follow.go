package settings

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// view is one mount of Settings: its model, and what its pages follow.
type view struct {
	s  *State
	p  theme.Palette
	cb Callbacks
	rt *ui.Memo[state.RuntimeStatus]
}

func newView(s *State, rt func() state.RuntimeStatus, p theme.Palette, cb Callbacks) *view {
	return &view{s: s, p: p, cb: cb, rt: rx.Derive(rt, &s.Rev)}
}

// follow returns get, whose readers follow the model's plain fields.
func follow[T any](v *view, get func() T) func() T {
	return func() T { v.s.Rev.Track(); return get() }
}

// do returns a handler that runs edit and tells the views of the model.
func (v *view) do(edit func()) func() {
	return func() {
		edit()
		v.s.Rev.Touch()
	}
}

func (v *view) connected() bool { return v.rt.Get().Connected }

// choice returns a signal for a widget choosing a value the model owns, and
// the widget's change handler. pick asks for the new value; until the model
// takes it, the widget goes on showing the model's.
func choice[T comparable](v *view, get func() T, pick func(T)) (*ui.Signal[T], func(T)) {
	get = follow(v, get)
	shown := rx.Mirror(get)
	return shown, func(picked T) {
		pick(picked)
		v.s.Rev.Touch()
		shown.Set(ui.Untrack(get))
	}
}

// uniqueKeys returns the key of each item, numbering the ones that repeat.
func uniqueKeys[T any](items []T, key func(T) string) []string {
	keys := make([]string, len(items))
	seen := make(map[string]int, len(items))
	for i, item := range items {
		k := key(item)
		keys[i] = k
		if n := seen[k]; n > 0 {
			keys[i] = fmt.Sprintf("%s\x00%d", k, n)
		}
		seen[k]++
	}
	return keys
}

// eachRow makes a row for each item, with a divider before all but the first
// unless lead asks for that one too. A row stays while its key does and
// follows its item, so one that changes leaves the others alone.
func eachRow[T any](items *ui.Memo[[]T], key func(T) string, divider style.Color, lead bool, row func(item func() T)) {
	keys := rx.DeriveDeep(func() []string { return uniqueKeys(items.Get(), key) })
	ui.For(keys, func(k string) string { return k }, func(k string) {
		var last T
		item := rx.DeriveDeep(func() T {
			list := items.Get()
			for i, other := range uniqueKeys(list, key) {
				if other == k {
					last = list[i]
				}
			}
			return last
		})
		if lead {
			theme.HDivider(divider)
		} else {
			ui.Show(func() bool { list := keys.Get(); return len(list) > 0 && list[0] != k }, func() { theme.HDivider(divider) })
		}
		row(item.Get)
	})
}

// settingRow is uikit.SettingRow with a title it follows and a detail that
// takes no room while it is "".
func settingRow(p theme.Palette, title, detail func() string, control func()) ui.Element {
	row := ui.Row().Style(style.Width(style.Fill), style.MinHeight(52), style.Padding(12, 16), style.Gap(12), style.Align(style.Center))
	row.Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(title).Style(style.FontSize(theme.FontMD), style.TextColor(p.TextPrimary))
			ui.Show(func() bool { return detail() != "" }, func() {
				ui.Text(detail).Style(style.FontSize(theme.FontSettingsDetail), style.TextColor(p.TextMuted), style.Pretty(true))
			})
		})
		if control != nil {
			ui.Row().Style(style.NoShrink(true), style.Gap(8), style.Align(style.Center)).Children(control)
		}
	})
	return row
}

// optionalRow is a divider and a row naming a value, while there is one.
func optionalRow(p theme.Palette, divider style.Color, title string, value func() string, control func()) {
	ui.Show(func() bool { return value() != "" }, func() {
		theme.HDivider(divider)
		uikit.SettingRow(title, value, nil, p, control)
	})
}

// badge is a status pill; an empty label shows none.
type badge struct {
	label string
	tone  uikit.Tone
}

func statusBadge(p theme.Palette, get func() badge) {
	ui.DynamicOn(get, func(b badge) {
		if b.label != "" {
			uikit.StatusBadge(b.label, b.tone, p)
		}
	})
}

// unset is a disabled condition: it holds when a button has nothing to call.
func unset(isNil bool) func() bool {
	if isNil {
		return uikit.Yes
	}
	return nil
}

// swapIconButton is a button of props whose icon it follows. props has no Icon.
func swapIconButton(text string, icon func() *ui.SVG, p theme.Palette, props uikit.ButtonProps) ui.Element {
	size, pad, gap := float32(16), theme.Space3, theme.Space2
	if props.Size == theme.SizeSM {
		size, pad, gap = 12, 6, theme.Space1
	}
	b := uikit.Button(text, p, props).Style(style.PaddingX(pad), style.Gap(gap))
	return b.Children(func() {
		// The spinner takes the icon's place while loading.
		ui.Show(rx.Not(props.Loading), func() {
			ui.Icon(icon).Style(style.Width(size), style.Height(size), style.NoShrink(true), style.Order(-1))
		})
	})
}

func copyIcon(copied func() bool) func() *ui.SVG {
	return func() *ui.SVG {
		if copied() {
			return icons.Check
		}
		return icons.Copy
	}
}

// status returns a memo of a status the app reads later, and whether it was read.
func status[T any](v *view, get func() *T) (*ui.Memo[T], func() bool) {
	value := rx.DeriveDeep(func() (out T) {
		if st := get(); st != nil {
			out = *st
		}
		return out
	}, &v.s.Rev)
	known := rx.Derive(func() bool { return get() != nil }, &v.s.Rev)
	return value, known.Get
}

// variantButton is a button whose emphasis follows primary. Another emphasis
// is another button: it must not animate the old background under the new text.
func variantButton(text func() string, primary func() bool, p theme.Palette, props uikit.ButtonProps, click func()) {
	ui.DynamicOn(primary, func(primary bool) {
		props.Variant = uikit.BtnDefault
		if primary {
			props.Variant = uikit.BtnPrimary
		}
		uikit.Button(text, p, props).OnClick(click)
	})
}
