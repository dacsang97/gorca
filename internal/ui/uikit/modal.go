package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ModalProps configures a single-shell elevated GOrca Modal dialog.
type ModalProps struct {
	Title string
	// The Func fields replace their texts with ones the dialog follows.
	TitleFunc, SubtitleFunc, OkTextFunc func() string
	Subtitle                            string
	Width                               float32     // Default 460 DIPs
	Height                              float32     // Optional fixed height (e.g. Quick Open list)
	OkText                              string      // Primary button text ("OK" when empty unless NoFooter)
	CancelText                          string      // Secondary cancel text ("Cancel" when empty)
	DangerOk                            bool        // Styles primary button with BtnDanger
	OkDisabled                          func() bool // Disables primary button
	NoFooter                            bool        // Hides default Cancel/OK footer
	// FooterStart renders secondary actions (such as a reset) at the footer's
	// leading edge, apart from Cancel and the primary action.
	FooterStart func()
	// OnOk runs when the primary button is chosen. The dialog stays open until open is set false.
	OnOk func()
	// OnClose runs whenever the dialog closes: by the backdrop, Esc, X, Cancel or by setting open false.
	OnClose func()
}

// Modal renders a clean single-shell dialog directly on ui.DialogBase (zero double-boxing!)
// with BgElevated, multi-layer ElevationDialog + 1px dark ring, top-right Close ActionIcon, and optional footer.
// It shows while open is true; content is made each time it opens. Call it once, in the view that owns open.
func Modal(open *ui.Signal[bool], p theme.Palette, props ModalProps, content func()) {
	width := props.Width
	if width <= 0 {
		width = 460
	}
	if props.OnClose != nil {
		ui.Watch(open.Get, func(now, was bool) {
			if was && !now {
				props.OnClose()
			}
		})
	}
	dismiss := func() { open.Set(false) }

	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(28, 16), s.Background(p.BgMask))
		panel.Style(s.Direction(s.Vertical), s.Width(width), s.MaxWidth(s.Percent(100)), s.MaxHeight(s.Percent(92)),
			s.Radius(theme.RadiusLG), s.Overflow(s.Clip), s.Background(p.BgElevated.Alpha(.96)), s.TextColor(p.TextPrimary),
			theme.DialogTransition, p.Elevate(theme.ElevationDialog))
		if props.Height > 0 {
			panel.Style(s.Height(props.Height))
		}

		title := textOf(props.Title, props.TitleFunc)
		if title != nil {
			panel.Label(title)
			ui.Row().Style(s.Width(s.Fill), s.Padding(14, 14, 10, 18), s.Gap(10), s.Align(s.Start), s.NoShrink(true)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Text(title).Style(s.FontSize(theme.FontLG), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary), s.Balance(true))
					if subtitle := textOf(props.Subtitle, props.SubtitleFunc); subtitle != nil {
						ui.Show(func() bool { return subtitle() != "" }, func() {
							ui.Text(subtitle).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.Pretty(true))
						})
					}
				})
				// Esc already closes every dialog; a key badge beside the
				// close button only repeats what the X says.
				ActionIcon(icons.Close, p, ActionIconProps{BoxSize: 26, GlyphSize: 14, Title: "Close"}).OnClick(dismiss)
			})
			theme.HDivider(p.BorderSubtle)
		}

		if props.Height > 0 {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Padding(14, 18), s.Gap(10)).Children(content)
		} else {
			ui.ScrollView().Style(s.Shrink(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(16, 18), s.Gap(12)).Children(content)
			})
		}

		if props.NoFooter {
			return
		}
		theme.HDivider(p.BorderSubtle)
		ui.Row().Style(s.Width(s.Fill), s.Padding(12, 18), s.Gap(8), s.Align(s.Center), s.Justify(s.End), s.NoShrink(true)).Children(func() {
			if props.FooterStart != nil {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(props.FooterStart)
			}
			cancel := props.CancelText
			if cancel == "" {
				cancel = "Cancel"
			}
			Button(cancel, p, ButtonProps{Variant: BtnDefault}).OnClick(dismiss)
			ok := textOf(props.OkText, props.OkTextFunc)
			if ok == nil {
				ok = func() string { return "Confirm" }
			}
			variant := BtnPrimary
			if props.DangerOk {
				variant = BtnDanger
			}
			Button(ok, p, ButtonProps{Variant: variant, Disabled: props.OkDisabled}).OnClick(func() {
				if props.OnOk != nil {
					props.OnOk()
				}
			})
		})
	})
}

// textOf returns the text a prop and its Func form give, nil for none.
func textOf(text string, fn func() string) func() string {
	if fn == nil && text != "" {
		return func() string { return text }
	}
	return fn
}
