package terminalpane

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Render draws the live libghostty-vt terminal view with a Herdr-style inline scrollback find bar.
func Render(c *ui.Context, sess *PaneSession, pal theme.Palette) {
	RenderWithStatus(c, sess, "", pal, nil, nil, nil, nil)
}

// RenderWithStatus renders the terminal or an actionable error/connecting placeholder.
func RenderWithStatus(c *ui.Context, sess *PaneSession, errMsg string, pal theme.Palette, onRetry, onNewTerm func(), onAction func(string), takeFocus func() bool) {
	if sess == nil || sess.Term == nil {
		ui.Column(c).Fill().Padding(24).Gap(10).Background(pal.BgPanel).Children(func() {
			if errMsg != "" {
				ui.Text(c, "Could not attach terminal").FontSize(13).FontWeight(600).TextColor(pal.Danger)
				ui.Text(c, errMsg).FontSize(11.5).TextColor(pal.TextSecondary)
				ui.Row(c).Gap(8).Children(func() {
					if onRetry != nil && ui.Button(c, "Retry Attach").Clicked() {
						onRetry()
					}
					if onNewTerm != nil && ui.PrimaryButton(c, "New Terminal").Clicked() {
						onNewTerm()
					}
				})
			} else {
				ui.Text(c, "Connecting to terminal stream…").FontSize(12).TextColor(pal.TextMuted)
			}
		})
		return
	}

	if c.Shortcut(ui.Cmd, ui.KeyF) {
		sess.SearchOpen = !sess.SearchOpen
		if !sess.SearchOpen {
			sess.SearchText = ""
			sess.Term.Search("")
		}
	}

	ui.Column(c).Fill().Background(pal.BgPanel).Children(func() {
		if sess.SearchOpen {
			ui.Column(c).FillWidth().Background(pal.BgSurface).Children(func() {
				ui.Row(c).FillWidth().Height(36).PaddingX(10).Gap(6).Children(func() {
					inp := ui.TextInput(c, &sess.SearchText).Placeholder("Find in terminal…").Width(240)
					if inp.Changed() {
						sess.Term.Search(sess.SearchText)
					}
					if sess.SearchInfo.Total > 0 {
						ui.Text(c, fmt.Sprintf("%d / %d", sess.SearchInfo.Selected+1, sess.SearchInfo.Total)).
							FontSize(11).TextColor(pal.TextSecondary)
					}
					ui.Box(c).FillWidth()
					if findActionBtn(c, "↑", pal) {
						sess.Term.SearchPrevious()
					}
					if findActionBtn(c, "↓", pal) {
						sess.Term.SearchNext()
					}
					if findActionBtn(c, "×", pal) {
						sess.SearchOpen = false
						sess.SearchText = ""
						sess.Term.Search("")
					}
				})
				theme.HDivider(c, pal.BorderSubtle)
			})
		}

		ui.Box(c).Fill().Children(func() {
			term := terminal.View(c, sess.Term).Fill()
			if takeFocus != nil && takeFocus() && !term.Focused() {
				term.Focus(ui.FocusOptions{PreventScroll: true})
			}
			term.ObserveInput(func(ev ui.InputEvent) {
				if ev.Kind == ui.InputPointerDown && ev.Button == 1 && onAction != nil {
					sess.menuX, sess.menuY, sess.menuOpen = ev.X, ev.Y, true
				}
			})
			if sess.menuOpen {
				anchor := ui.Box(c.Key("terminal-menu-anchor")).Absolute().Left(sess.menuX).Top(sess.menuY).Size(1, 1)
				menu := ui.ContextMenuBase(c, anchor, &sess.menuOpen)
				menu.Popup(func(panel ui.Element) {
					panel.Width(164).Padding(4).Background(pal.BgPanel).Radius(8).Border(1, pal.BorderSubtle)
					for _, item := range []struct {
						label string
						icon  *ui.SVG
					}{
						{"Rename", icons.Rename}, {"Split Right", icons.SplitRight},
						{"Split Down", icons.SplitDown}, {"Close", icons.Close},
					} {
						button := menu.Item().Label(item.label).Height(30).PaddingX(8).Radius(5).Gap(8).AlignItems(ui.Center)
						if button.Hovered() || button.Focused() {
							button.Background(pal.BgHover)
						}
						button.Children(func() {
							ui.Icon(c, item.icon).Size(14, 14).TextColor(pal.TextSecondary)
							ui.Text(c, item.label).FontSize(12).TextColor(pal.TextPrimary)
						})
						if button.Clicked() {
							onAction(item.label)
						}
					}
				})
			}
			renderMobileDriverOverlay(c, sess, pal)
		})
	})
}

func renderMobileDriverOverlay(c *ui.Context, sess *PaneSession, pal theme.Palette) {
	if sess == nil {
		return
	}
	st := sess.MobileState()
	if !st.MobileDriving && !st.MobileFit {
		return
	}
	// Reset collapse state when driver changes or when transitioning from live driving to held-at-phone-fit.
	if !st.MobileDriving && sess.OverlayCollapsedForDriver != "" {
		sess.OverlayCollapsedForDriver = ""
	} else if st.MobileDriving && sess.OverlayCollapsedForDriver != "" && sess.OverlayCollapsedForDriver != st.DriverClientID {
		sess.OverlayCollapsedForDriver = ""
	}

	if st.MobileDriving && sess.OverlayCollapsedForDriver == st.DriverClientID {
		// Compact top-right LockChip while phone is actively driving and user minimized the card.
		ui.Row(c).Absolute().Top(10).Right(12).ZIndex(50).
			PaddingX(10).PaddingY(5).Gap(8).Radius(999).
			Background(pal.BgSurface).Border(1, pal.BorderStrong).Children(func() {
			ui.Box(c).Size(7, 7).Radius(999).Background(pal.Accent)
			expandBtn := ui.ButtonBase(c).PaddingX(4).PaddingY(2).Radius(4)
			if expandBtn.Hovered() {
				expandBtn.Background(pal.BgHover)
			}
			expandBtn.Children(func() {
				ui.Text(c, "Phone driving").FontSize(11.5).FontWeight(500).TextColor(pal.TextPrimary)
			})
			if expandBtn.Clicked() {
				sess.OverlayCollapsedForDriver = ""
			}
			if !sess.RestorePending && overlayPrimarySmallBtn(c, "Take back", pal) {
				sess.TriggerRestore()
			}
		})
		return
	}

	title := "Still sized for your phone"
	body := "Your phone session ended. Restore to fit this window."
	primaryLabel := "Restore"
	allLabel := "Restore all"
	if st.MobileDriving {
		title = "Your phone is in control"
		body = "Desktop typing is paused. Output keeps streaming."
		primaryLabel = "Take back"
		allLabel = "Take back all"
	}
	showAll := sess.MobileHoldCount() > 1

	ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().Padding(24).PassThrough().ZIndex(50).Children(func() {
		ui.Column(c).Width(368).Padding(16).Gap(10).Radius(10).
			Background(pal.BgSurface).Border(1, pal.BorderStrong).Children(func() {
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				dotColor := pal.Warning
				if st.MobileDriving {
					dotColor = pal.Accent
				}
				ui.Box(c).Size(8, 8).Radius(999).Background(dotColor)
				ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(pal.TextPrimary)
				if st.MobileCols > 0 && st.MobileRows > 0 {
					ui.Box(c).PaddingX(6).PaddingY(2).Radius(4).Background(pal.BgBadge).Children(func() {
						ui.Text(c, fmt.Sprintf("%d×%d", st.MobileCols, st.MobileRows)).FontSize(10.5).TextColor(pal.TextSecondary)
					})
				}
				ui.Box(c).FillWidth()
				if st.MobileDriving {
					if findActionBtn(c, "—", pal) {
						sess.OverlayCollapsedForDriver = st.DriverClientID
					}
				}
			})

			ui.Text(c, body).FontSize(12).TextColor(pal.TextSecondary)

			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Box(c).FillWidth()
				if showAll {
					if !sess.RestorePending && ui.Button(c, allLabel).Clicked() {
						sess.TriggerRestoreAll()
					}
				}
				if !sess.RestorePending && ui.PrimaryButton(c, primaryLabel).Clicked() {
					sess.TriggerRestore()
				}
			})
		})
	})
}

func overlayPrimarySmallBtn(c *ui.Context, label string, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(8).PaddingY(3).Radius(5).Background(p.Solid)
	b.Children(func() {
		ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(p.SolidText)
	})
	return b.Clicked()
}

func findActionBtn(c *ui.Context, label string, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(7).PaddingY(3).Radius(5)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(p.TextSecondary)
	})
	return b.Clicked()
}
