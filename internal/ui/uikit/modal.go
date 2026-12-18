package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// ModalProps configures a single-shell elevated GOrca Modal dialog.
type ModalProps struct {
	Title      string
	Subtitle   string
	Width      float32 // Default 460 DIPs
	Height     float32 // Optional fixed height (e.g. Quick Open list)
	OkText     string  // Primary button text ("OK" when empty unless NoFooter)
	CancelText string  // Secondary cancel text ("Cancel" when empty)
	DangerOk   bool    // Styles primary button with BtnDanger
	OkDisabled bool    // Disables primary button
	NoFooter   bool    // Hides default Cancel/OK footer
	// HeaderActions renders dialog-level actions before the close button (e.g. Bot templates).
	HeaderActions func()
	// Flush removes the default body padding so a dialog can draw full-bleed panes.
	Flush bool
	// FooterStart renders secondary actions (such as a reset) at the footer's
	// leading edge, apart from Cancel and the primary action.
	FooterStart func()
	OnClose     func() // Invoked whenever the dialog closes via backdrop, Esc, X, or Cancel
}

// Modal renders a clean single-shell dialog directly on ui.DialogBase (zero double-boxing!)
// with BgElevated, multi-layer ElevationDialog + 1px dark ring, top-right Close ActionIcon, and optional footer.
func Modal(c *ui.Context, open *bool, p theme.Palette, props ModalProps, content func()) (confirmed bool) {
	if open == nil || !*open {
		return false
	}
	wasOpen := *open
	width := props.Width
	if width <= 0 {
		width = 460
	}

	ui.DialogBase(c, open, func(backdrop, panel ui.Element) {
		backdrop.Padding(28, 16).Background(p.BgMask)

		panel.Column().Width(width).MaxWidthPercent(100).MaxHeightPercent(92).
			Radius(theme.RadiusLG).Clip().
			Background(p.BgElevated).TextColor(p.TextPrimary).
			Transition(ui.ElementTransition{
				Duration:     theme.DurMid,
				Ease:         theme.SoftEase,
				ExitDuration: theme.DurFast,
				ExitEase:     theme.ExitEase,
				Enter:        &ui.Motion{Scale: 0.97},
				Exit:         &ui.Motion{Scale: 0.98, Y: -4},
			})
		if props.Height > 0 {
			panel.Height(props.Height)
		}
		p.Elevate(panel, theme.ElevationDialog)

		panel.Children(func() {
			if props.Title != "" {
				ui.Row(c).FillWidth().Padding(14, 14, 10, 18).Gap(10).AlignItems(ui.Start).Shrink(0).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						ui.Text(c, props.Title).FontSize(theme.FontLG - 1).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap().Balance()
						if props.Subtitle != "" {
							ui.Text(c, props.Subtitle).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap().Pretty()
						}
					})
					if props.HeaderActions != nil {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(props.HeaderActions)
					}
					// Esc already closes every dialog; a key badge beside the
					// close button only repeats what the X says.
					if ActionIcon(c, icons.Close, p, ActionIconProps{
						BoxSize:   26,
						GlyphSize: 14,
						Title:     "Close",
					}).Clicked() {
						*open = false
					}
				})
				theme.HDivider(c, p.BorderSubtle)
			}

			if props.Height > 0 {
				body := ui.Column(c).Fill().MinHeight(0)
				if props.Flush {
					body.Children(content)
				} else {
					body.Padding(14, 18).Gap(10).Children(content)
				}
			} else {
				scroll := ui.Scroll(c).Shrink(1).MinHeight(0).FillWidth()
				scroll.Children(func() {
					col := ui.Column(c).FillWidth().Padding(16, 18).Gap(12)
					if props.Flush {
						col = ui.Column(c).FillWidth()
					}
					col.Children(content)
				})
			}

			if !props.NoFooter {
				theme.HDivider(c, p.BorderSubtle)
				ui.Row(c).FillWidth().Padding(12, 18).Gap(8).AlignItems(ui.Center).Justify(ui.End).Shrink(0).Children(func() {
					if props.FooterStart != nil {
						ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(props.FooterStart)
					}
					cancelLbl := props.CancelText
					if cancelLbl == "" {
						cancelLbl = "Cancel"
					}
					if Button(c, cancelLbl, p, ButtonProps{Variant: BtnDefault}).Clicked() {
						*open = false
					}
					okLbl := props.OkText
					if okLbl == "" {
						okLbl = "Confirm"
					}
					okVar := BtnPrimary
					if props.DangerOk {
						okVar = BtnDanger
					}
					if Button(c, okLbl, p, ButtonProps{
						Variant:  okVar,
						Disabled: props.OkDisabled,
					}).Clicked() && !props.OkDisabled {
						confirmed = true
					}
				})
			}
		})
	})

	if wasOpen && !*open && props.OnClose != nil {
		props.OnClose()
	}
	return confirmed
}
