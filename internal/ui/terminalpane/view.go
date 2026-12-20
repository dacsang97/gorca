package terminalpane

import (
	"fmt"
	"runtime"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// Render draws the live libghostty-vt terminal view with a Herdr-style inline scrollback find bar.
func Render(c *ui.Context, sess *PaneSession, pal theme.Palette) {
	RenderWithStatus(c, sess, "", pal, nil, nil, nil, false, nil)
}

// RenderWithStatus renders the terminal or an actionable error/connecting placeholder.
// continueInChat adds the row that hands the terminal's agent conversation to a chat.
func RenderWithStatus(c *ui.Context, sess *PaneSession, errMsg string, pal theme.Palette, onRetry, onNewTerm func(), onAction func(string), continueInChat bool, takeFocus func() bool) {
	if sess == nil || sess.Term == nil {
		ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Justify(ui.Center).Background(pal.BgPanel).Children(func() {
			if errMsg != "" {
				ui.Column(c).MaxWidth(360).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Size(36, 36).Radius(theme.RadiusMD+2).
						Background(pal.DangerSoft).Border(1, pal.DangerBorder).
						AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Icon(c, icons.TriangleAlert).Size(17, 17).TextColor(pal.Danger)
					})
					ui.Text(c, "Could not attach terminal").FontSize(theme.FontBase + 0.5).FontWeight(theme.WeightSemibold).
						TextColor(pal.TextPrimary).TextAlign(ui.Center)
					ui.Text(c, errMsg).FontSize(theme.FontSM).TextColor(pal.TextSecondary).TextAlign(ui.Center).Wrap()
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if onRetry != nil && uikit.Button(c, "Retry Attach", pal, uikit.ButtonProps{
							Variant: uikit.BtnDefault,
							Icon:    icons.Refresh,
						}).Clicked() {
							onRetry()
						}
						if onNewTerm != nil && uikit.Button(c, "New Terminal", pal, uikit.ButtonProps{
							Variant: uikit.BtnPrimary,
							Icon:    icons.Plus,
						}).Clicked() {
							onNewTerm()
						}
					})
				})
			} else {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					uikit.Spinner(c, 14, pal.TextMuted)
					ui.Text(c, "Connecting to terminal stream…").FontSize(theme.FontSM).TextColor(pal.TextMuted)
				})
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
			uikit.Toolbar(c, pal, func() {
				inp := uikit.Input(c, &sess.SearchText, pal, uikit.InputProps{
					Size:        theme.SizeSM,
					Prefix:      icons.Search,
					Placeholder: "Find in terminal…",
					Label:       "Find in terminal",
					Width:       240,
					Clearable:   true,
				})
				if inp.Changed() {
					sess.Term.Search(sess.SearchText)
				}
				if inp.Submitted() {
					sess.Term.SearchNext()
				}
				if sess.SearchInfo.Total > 0 {
					ui.Text(c, fmt.Sprintf("%d / %d", sess.SearchInfo.Selected+1, sess.SearchInfo.Total)).
						FontSize(theme.FontXS + 0.5).FontFeatures("tnum").TextColor(pal.TextSecondary).SingleLine()
				} else if sess.SearchText != "" {
					ui.Text(c, "0 / 0").FontSize(theme.FontXS + 0.5).FontFeatures("tnum").TextColor(pal.TextMuted).SingleLine()
				}
				ui.Box(c).FillWidth()
				if uikit.ActionIcon(c, icons.ArrowUp, pal, uikit.ActionIconProps{
					BoxSize:   24,
					GlyphSize: 13,
					Title:     "Previous match",
					Disabled:  sess.SearchInfo.Total == 0,
				}).Clicked() {
					sess.Term.SearchPrevious()
				}
				if uikit.ActionIcon(c, icons.ArrowDown, pal, uikit.ActionIconProps{
					BoxSize:   24,
					GlyphSize: 13,
					Title:     "Next match",
					Disabled:  sess.SearchInfo.Total == 0,
				}).Clicked() {
					sess.Term.SearchNext()
				}
				if uikit.ActionIcon(c, icons.Close, pal, uikit.ActionIconProps{
					BoxSize:   24,
					GlyphSize: 13,
					Title:     "Close search",
				}).Clicked() {
					sess.SearchOpen = false
					sess.SearchText = ""
					sess.Term.Search("")
				}
			})
		}

		ui.Box(c).Fill().Children(func() {
			// A different terminal in this pane must unmount the old
			// viewport owner instead of overwriting its OnUnmount callback.
			term := terminal.View(c.Key(sess.Term), sess.Term).Fill()
			wantsFocus := sess.dropFocus
			sess.dropFocus = false
			if takeFocus != nil && takeFocus() || wantsFocus {
				if !term.Focused() {
					term.Focus(ui.FocusOptions{PreventScroll: true})
				}
			}
			if sess.Conn != nil {
				sess.Conn.setDesktopActive(c.WindowActive(), term.Focused())
			}
			term.OnUnmount(func() {
				sess.linkPreview.clear()
				sess.linkPreview.pointerKnown = false
				if sess.Conn != nil {
					sess.Conn.setDesktopActive(false, false)
				}
			})
			sess.clipboard = c.Services()
			if drop, ok := ui.DropData(term, transfer.DropOptions{Formats: attachmentFormats}); ok {
				term.Focus(ui.FocusOptions{PreventScroll: true})
				if sess.Conn != nil {
					sess.Conn.noteDesktopActivity()
				}
				sess.attachments.paste(drop.Data, false, sess.Term.Paste)
			}
			term.ObserveInput(func(ev ui.InputEvent) {
				sess.linkPreview.observe(ev)
				if sess.Conn != nil && (ev.Kind == ui.InputText || ev.Kind == ui.InputKeyDown) {
					sess.Conn.noteDesktopActivity()
				}
				if ev.Kind == ui.InputPointerDown && ev.Button == 1 && onAction != nil {
					sess.menuX, sess.menuY, sess.menuOpen = ev.X, ev.Y, true
				}
			})
			if !sess.menuOpen {
				sess.renderLinkPreview(c, term, pal)
			}
			if sess.menuOpen {
				anchor := ui.Box(c.Key("terminal-menu-anchor")).Absolute().Left(sess.menuX).Top(sess.menuY).Size(1, 1)
				menu := ui.ContextMenuBase(c, anchor, &sess.menuOpen)
				menu.Popup(func(panel ui.Element) {
					// Text keycaps (Ctrl + Shift + D) need more room than Mac symbols.
					width := float32(216)
					if runtime.GOOS == "darwin" {
						width = 176
					}
					uikit.StyleMenuPopup(panel, width, pal)
					for _, item := range []struct {
						label  string
						icon   *ui.SVG
						hotkey string
						danger bool
					}{
						{"Rename", icons.Rename, "", false},
						{"Split Right", icons.SplitRight, "mod+d", false},
						{"Split Down", icons.SplitDown, "mod+shift+d", false},
						{"Continue in chat", icons.MessageSquare, "", false},
						{"Copy ID", icons.Copy, "", false},
						{"Close", icons.Close, "mod+w", true},
					} {
						if item.icon == icons.MessageSquare && !continueInChat {
							continue
						}
						if item.danger {
							ui.Box(c).FillWidth().Height(1).MarginY(3).Background(pal.BorderSubtle)
						}
						if uikit.MenuRow(c, menu, item.icon, item.label, item.hotkey, item.danger, false, pal).Clicked() {
							onAction(item.label)
						}
					}
				})
			}
			if renderViewportOverlay(c, sess, pal) {
				term.Focus(ui.FocusOptions{PreventScroll: true})
			}
		})
	})
}

func renderViewportOverlay(c *ui.Context, sess *PaneSession, pal theme.Palette) bool {
	restore := false
	st := sess.MobileState()
	pending := sess.restorePending.Load()
	if !st.MobileDriving && !st.MobileFit {
		sess.OverlayCollapsedForDriver = ""
		gridDiffers := st.DesktopCols > 0 && st.DesktopRows > 0 &&
			st.LastCols > 0 && st.LastRows > 0 &&
			(st.DesktopCols != st.LastCols || st.DesktopRows != st.LastRows)
		showFitChip := (st.RemoteDesktopFit && (gridDiffers || st.DesktopCols == 0 || st.LastCols == 0)) ||
			(st.RemoteViewport && gridDiffers)
		if showFitChip {
			chip := ui.Row(c).Absolute().Top(10).Right(12).ZIndex(50).
				PaddingLeft(10).PaddingRight(6).PaddingY(4).Gap(7).Radius(theme.RadiusPill).
				AlignItems(ui.Center).Background(pal.BgElevated)
			pal.Elevate(chip, theme.ElevationOverlay)
			chip.Children(func() {
				ui.Icon(c, icons.Terminal).Size(13, 13).TextColor(pal.TextMuted).Shrink(0)
				ui.Text(c, "Sized for another window").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(pal.TextPrimary).SingleLine()
				if uikit.Button(c, "Fit this window", pal, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Size:     theme.SizeSM,
					Disabled: pending,
					Loading:  pending,
				}).Clicked() {
					restore = true
				}
			})
		}
		if restore {
			sess.TriggerRestore()
		}
		return restore
	}
	if !st.MobileDriving && sess.OverlayCollapsedForDriver != "" {
		sess.OverlayCollapsedForDriver = ""
	} else if st.MobileDriving && sess.OverlayCollapsedForDriver != "" && sess.OverlayCollapsedForDriver != st.DriverClientID {
		sess.OverlayCollapsedForDriver = ""
	}

	if st.MobileDriving && sess.OverlayCollapsedForDriver == st.DriverClientID {
		chip := ui.Row(c).Absolute().Top(10).Right(12).ZIndex(50).
			PaddingLeft(10).PaddingRight(6).PaddingY(4).Gap(7).Radius(theme.RadiusPill).
			AlignItems(ui.Center).Background(pal.BgElevated)
		pal.Elevate(chip, theme.ElevationOverlay)
		chip.Children(func() {
			ui.Icon(c, icons.Smartphone).Size(13, 13).TextColor(pal.Accent).Shrink(0)
			expandBtn := ui.ButtonBase(c).PaddingX(4).PaddingY(2).Radius(theme.RadiusXS).
				Label("Phone driving").Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
			if expandBtn.Hovered() || expandBtn.Focused() {
				expandBtn.Background(pal.FillTertiary)
			}
			expandBtn.Children(func() {
				ui.Text(c, "Phone driving").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(pal.TextPrimary).SingleLine()
			})
			if expandBtn.Clicked() {
				sess.OverlayCollapsedForDriver = ""
			}
			if !pending && uikit.Button(c, "Take back", pal, uikit.ButtonProps{
				Variant: uikit.BtnPrimary,
				Size:    theme.SizeSM,
			}).Clicked() {
				restore = true
			}
		})
		if restore {
			sess.TriggerRestore()
		}
		return restore
	}

	title := "Still sized for your phone"
	body := "Your phone session ended. Restore to fit this window."
	primaryLabel := "Restore"
	allLabel := "Restore all"
	if st.MobileDriving {
		title = "Your phone is in control"
		body = "Desktop typing is paused while output keeps streaming."
		primaryLabel = "Take back"
		allLabel = "Take back all"
	}
	showAll := sess.MobileHoldCount() > 1

	ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().Padding(24).PassThrough().ZIndex(50).Children(func() {
		card := ui.Column(c).Width(376).Padding(16).Gap(10).Radius(theme.RadiusLG).Background(pal.BgElevated)
		pal.Elevate(card, theme.ElevationDialog)
		card.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				dotColor := pal.Warning
				if st.MobileDriving {
					dotColor = pal.Accent
				}
				ui.Box(c).Size(8, 8).Radius(theme.RadiusPill).Background(dotColor).Shrink(0)
				ui.Text(c, title).FontSize(theme.FontBase + 0.5).FontWeight(theme.WeightSemibold).TextColor(pal.TextPrimary).SingleLine()
				if st.MobileCols > 0 && st.MobileRows > 0 {
					uikit.Tag(c, fmt.Sprintf("%d×%d", st.MobileCols, st.MobileRows), pal, uikit.TagProps{
						Tone:    uikit.ToneNeutral,
						Tabular: true,
					})
				}
				ui.Box(c).FillWidth()
				if st.MobileDriving {
					if uikit.ActionIcon(c, icons.Minus, pal, uikit.ActionIconProps{
						BoxSize:   24,
						GlyphSize: 13,
						Title:     "Minimize handoff banner",
					}).Clicked() {
						sess.OverlayCollapsedForDriver = st.DriverClientID
					}
				}
			})

			ui.Text(c, body).FontSize(theme.FontSM).TextColor(pal.TextSecondary).Wrap()

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).FillWidth()
				if showAll && uikit.Button(c, allLabel, pal, uikit.ButtonProps{
					Variant:  uikit.BtnDefault,
					Size:     theme.SizeSM,
					Disabled: pending,
				}).Clicked() {
					sess.TriggerRestoreAll()
				}
				if uikit.Button(c, primaryLabel, pal, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Size:     theme.SizeSM,
					Loading:  pending,
					Disabled: pending,
				}).Clicked() {
					restore = true
				}
			})
		})
	})
	if restore {
		sess.TriggerRestore()
	}
	return restore
}
