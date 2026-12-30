package bots

import (
	"slices"
	"strconv"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// view is one mount of a part of the Bots area: the model it follows, what it
// asks of the app, and the bot it is about, if any.
type view struct {
	s            *State
	p            theme.Palette
	cb           Callbacks
	botID        string
	bot          func() Bot
	answerInBox  func(string)
	toggleAnswer func(int)
	itemTextKey  func(ui.TextKey) bool
	waitOn       func(Item)
	rowFocus     *itemRowFocus
}

func newView(s *State, cb Callbacks) *view { return &view{s: s, p: cb.Palette, cb: cb} }

// about returns the view of one bot, which get reads as it is now.
func (v *view) about(get func() Bot) *view {
	of := *v
	of.bot = rx.DeriveDeep(get, &v.s.Rev).Get
	of.botID = ui.Untrack(get).ID
	return &of
}

// change runs a handler's edit of the model and tells the views.
func (v *view) change(edit func()) {
	edit()
	v.s.Rev.Touch()
}

// read follows what get takes from the model's plain fields.
func (v *view) read[T any](get func() T) func() T {
	return func() T { v.s.Rev.Track(); return get() }
}

func (v *view) busy(key string) func() bool {
	return v.read(func() bool { return v.s.Busy[key] })
}

// detail is what the bot's page shows. It is the model's own: copy what a memo keeps.
func (v *view) detail() *Detail { v.s.Rev.Track(); return v.s.Detail(v.botID) }

// control returns the signal of a control showing a value of the model, and
// what the control's change runs. The model decides: a value set does not take
// goes back.
func control[T comparable](v *view, get func() T, set func(T)) (*ui.Signal[T], func(T)) {
	shown := rx.Mirror(v.read(get))
	return shown, func(x T) {
		v.change(func() { set(x) })
		shown.Set(ui.Untrack(get))
	}
}

func (v *view) input(get func() string, set func(string), props uikit.InputProps) *ui.TextInputElement {
	value, changed := control(v, get, set)
	return uikit.Input(value, v.p, props).OnChange(func() { changed(value.Peek()) })
}

func (v *view) toggle(get func() bool, set func(bool), props uikit.SwitchProps) ui.Element {
	on, changed := control(v, get, set)
	props.OnChange = changed
	return uikit.Switch(on, v.p, props)
}

// remade makes body anew whenever what key says changes. What body reads, it reads once.
func (v *view) remade(key func() string, body func()) {
	ui.DynamicOn(v.read(key), func(string) { body() })
}

// action is a small ghost button. disabled may be nil.
func (v *view) action[S ui.StringValue](key string, label S, disabled func() bool, run func()) ui.Element {
	return uikit.Button(label, v.p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: disabled}).
		Key(key).OnClick(func() { v.change(run) })
}

func (v *view) panelIcon(label string, icon *ui.SVG, run func()) ui.Element {
	return uikit.ActionIcon(icon, v.p, uikit.ActionIconProps{Title: label, Tooltip: label, BoxSize: theme.ControlSM, GlyphSize: 15}).
		Key(label).OnClick(func() { v.change(run) })
}

// ghost is what a small ghost button shows when its icons or text change
// while it stays, so the keyboard stays on it too.
type ghost struct {
	icon, trailing   func() *ui.SVG
	text             func() string // "" shows none; nil never has any
	active, disabled func() bool
	block            bool
}

func (v *view) styleGhost(b ui.Element, g ghost) ui.Element {
	uikit.StyleButton(b, "", v.p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Active: g.active, Disabled: g.disabled})
	if g.block {
		b.Style(style.Width(style.Fill), style.PaddingX(6))
	} else if g.text != nil {
		b.Style(style.Width(style.Auto), style.PaddingX(6))
	}
	return b.Children(func() {
		row := ui.Row().Style(style.Gap(theme.Space1), style.Align(style.Center))
		text := style.Of(style.FontSize(theme.FontSM), medium, style.SingleLine(true))
		if g.block {
			row.Style(grow)
			text = style.Of(text, grow, style.Shrink(1), style.Ellipsis("…"))
		}
		row.Children(func() {
			ui.Icon(g.icon).Style(square(12))
			if g.text != nil {
				ui.Show(func() bool { return g.text() != "" }, func() { ui.Text(g.text).Style(text) })
			}
			if g.trailing != nil {
				ui.Icon(g.trailing).Style(square(12))
			}
		})
	})
}

var (
	semibold = style.FontWeight(style.Weight(theme.WeightSemibold))
	medium   = style.FontWeight(style.Weight(theme.WeightMedium))
	oneLine  = style.Of(style.SingleLine(true), style.Ellipsis("…"))
	fill     = style.Width(style.Fill)
	grow     = style.Of(style.Grow(1), style.MinWidth(0))
	centered = style.Of(style.Align(style.Center), style.Justify(style.Center))

	// Mixes of the adaptive colors, made once.
	insetFill = theme.Colors.TextPrimary.Alpha(.04)
	markFill  = theme.Colors.TextPrimary.Alpha(.065)
	faceFills = func() map[string]style.Color {
		fills := make(map[string]style.Color, len(botTints))
		for _, tint := range botTints {
			fills[tint] = theme.Mix(theme.Colors.BgSidebar, style.Hex(tint), .28)
		}
		return fills
	}()
)

func square(size float32) style.Attr {
	return style.Of(style.Width(size), style.Height(size), style.NoShrink(true))
}

func choose[T any](on bool, yes, no T) T {
	if on {
		return yes
	}
	return no
}

// setFlag sets m[key], making the map on first use.
func setFlag(m *map[string]bool, key string, on bool) {
	if *m == nil {
		*m = map[string]bool{}
	}
	(*m)[key] = on
}

// chevron points right while closed and down while open.
func chevron(open func() bool) func() *ui.SVG {
	return func() *ui.SVG { return choose(open(), icons.ChevronDown, icons.ChevronRight) }
}

func (v *view) hoverFill() style.Attr { return style.Hover(style.Background(v.p.FillTertiary)) }

func (v *view) small(col style.Color) style.Attr {
	return style.Of(style.FontSize(theme.FontSM), style.TextColor(col))
}

func (v *view) panelNote[S ui.StringValue](text S) {
	ui.Column().Style(fill, style.Padding(4, 8, 4, 30)).Children(func() {
		ui.Text(text).Style(v.small(v.p.TextMuted))
	})
}

func (v *view) panelRow(id string, title, detail func() string, icon *ui.SVG, run func()) ui.Element {
	p := v.p
	return ui.ButtonBase().Key(id).Label(title).
		Style(fill, style.Padding(7, 8), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer), v.hoverFill()).
		OnClick(func() { v.change(run) }).
		Children(func() {
			ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(icon).Style(square(14), style.TextColor(p.TextSecondary))
				ui.Column().Style(grow, style.Gap(3)).Children(func() {
					ui.Text(title).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), oneLine)
					if detail != nil {
						ui.Show(func() bool { return detail() != "" }, func() {
							ui.Text(detail).Style(v.small(p.TextMuted), oneLine)
						})
					}
				})
				ui.Icon(icons.ChevronRight).Style(square(12), style.TextColor(p.TextMuted))
			})
		})
}

// face is what a bot's avatar is drawn from.
type face struct{ avatar, tint, outfit, agent, name string }

func faceOf(b Bot) face { return face{b.Avatar, b.AvatarColor, b.AvatarOutfit, b.Agent, b.Name} }

// Explicit images and styled mascots take precedence over name tiles.
func (v *view) picture(get func() face, size, mark float32, ink style.Color) {
	type shown struct {
		pic                 *ui.Bitmap
		agent, name         string
		look, color, outfit string
	}
	ui.DynamicOn(v.read(func() shown {
		f := get()
		if id, ok := botLookOf(Bot{Avatar: f.avatar, AvatarColor: f.tint, AvatarOutfit: f.outfit}); ok {
			return shown{look: id, color: f.tint, outfit: f.outfit}
		}
		if pic := Picture(f.avatar); pic != nil {
			return shown{pic: pic}
		}
		return shown{agent: f.agent, name: f.name, color: f.tint}
	}), func(at shown) {
		if at.look != "" {
			RenderMascotLook(at.look, at.color, at.outfit, size, 0)
		} else if at.pic != nil {
			ui.Image(at.pic).Style(style.Width(size), style.Height(size))
		} else if initials := botInitials(at.name); initials != "" {
			bg, fg := nameTileColors(at.name, at.color)
			ui.Row().Style(square(size), centered, style.Radius(size/4), style.Background(bg)).Children(func() {
				ui.Text(initials).Style(style.FontSize(size*0.43), semibold, style.SingleLine(true), style.TextColor(fg))
			})
		} else {
			icons.RenderAgent(at.agent, mark, ink)
		}
	})
}

// botFace supplies the backdrop for transparent pictures and unnamed bots.
func (v *view) botFace(get func() face, size float32) ui.Element {
	return ui.Row().Style(square(size), centered, style.Background(func() style.Color {
		f := get()
		if f.avatar == "" && f.name != "" {
			return style.Hex("#000000").Alpha(0)
		}
		if tinted, ok := faceFills[f.tint]; ok {
			return tinted
		}
		return v.p.FillTertiary
	})).Children(func() { v.picture(get, size, size*0.53, v.p.TextSecondary) })
}

// RenderFace draws a bot's round face outside the Bots area, such as on its Activity row.
func RenderFace(s *State, b Bot, size float32, p theme.Palette) {
	v := newView(s, Callbacks{Palette: p})
	v.botFace(func() face { return faceOf(b) }, size).Style(style.Radius(size / 2))
}

// clock moves the ages a list shows, for as long as the list does.
type clock struct{ passed *ui.Signal[int] }

func newClock() clock {
	c, k := ui.Current(), clock{ui.NewSignal(0)}
	var cancel func()
	var wait func()
	wait = func() {
		cancel = c.After(30*time.Second, func() {
			k.passed.Set(k.passed.Peek() + 1)
			wait()
		})
	}
	wait()
	ui.OnCleanup(func() { cancel() })
	return k
}

func (k clock) track() { k.passed.Get() }

func (v *view) age(k clock, at func() int64) {
	text := func() string {
		ms := at()
		if ms <= 0 {
			return ""
		}
		k.track()
		return uikit.FormatElapsed(time.UnixMilli(ms))
	}
	ui.Show(func() bool { return text() != "" }, func() {
		ui.Text(text).Style(style.FontSize(10), style.FontFeatures("tnum"), style.TextColor(v.p.TextMuted), style.NoShrink(true))
	})
}

func countText(n func() int) func() string {
	return func() string {
		if n := n(); n > 0 {
			return strconv.Itoa(n)
		}
		return ""
	}
}

func indexOf(list []string, v string) int { return max(0, slices.Index(list, v)) }
