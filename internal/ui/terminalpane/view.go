package terminalpane

import (
	"fmt"
	"runtime"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// ViewProps configures a terminal pane. The pane follows the functions; all
// but Session may be nil.
type ViewProps struct {
	Palette theme.Palette
	// Session is the terminal to show, nil while it is not attached.
	Session func() *PaneSession
	// Error is why attaching failed; "" while it is under way.
	Error func() string
	// ContinueInChat adds the row that hands the terminal's agent conversation to a chat.
	ContinueInChat func() bool
	// WantsFocus asks for the keyboard focus; OnFocusTaken runs once the terminal has it.
	WantsFocus   func() bool
	OnFocusTaken func()
	OnRetry      func()
	OnNewTerm    func()
	OnAction     func(label string)
}

// Render draws the live terminal, or an actionable error or connecting
// placeholder. Output repaints the rows it changed and nothing else.
func Render(props ViewProps) {
	ui.DynamicOn(props.Session, func(sess *PaneSession) {
		if sess == nil || sess.Term == nil {
			renderPlaceholder(props)
			return
		}
		renderSession(sess, props)
	})
}

func renderPlaceholder(props ViewProps) {
	pal := props.Palette
	errMsg := func() string {
		if props.Error == nil {
			return ""
		}
		return props.Error()
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.BgPanel)).Children(func() {
		ui.Show(func() bool { return errMsg() != "" }, func() {
			ui.Column().Style(s.MaxWidth(360), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Width(36), s.Height(36), s.Radius(theme.RadiusMD+2), s.Background(pal.DangerSoft), s.BorderWidth(1), s.BorderColor(pal.DangerBorder), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Icon(icons.TriangleAlert).Style(s.Width(17), s.Height(17), s.TextColor(pal.Danger))
				})
				ui.Text("Could not attach terminal").Style(s.FontSize(theme.FontBase+0.5), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(pal.TextPrimary), s.TextAlign(s.Center))
				ui.Text(errMsg).Style(s.FontSize(theme.FontSM), s.TextColor(pal.TextSecondary), s.TextAlign(s.Center))
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					if props.OnRetry != nil {
						uikit.Button("Retry Attach", pal, uikit.ButtonProps{Variant: uikit.BtnDefault, Icon: icons.Refresh}).OnClick(props.OnRetry)
					}
					if props.OnNewTerm != nil {
						uikit.Button("New Terminal", pal, uikit.ButtonProps{Variant: uikit.BtnPrimary, Icon: icons.Plus}).OnClick(props.OnNewTerm)
					}
				})
			})
		}, func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				uikit.Spinner(14, pal.TextMuted)
				ui.Text("Connecting to terminal stream…").Style(s.FontSize(theme.FontSM), s.TextColor(pal.TextMuted))
			})
		})
	})
}

func renderSession(sess *PaneSession, props ViewProps) {
	c := ui.Current()
	pal := props.Palette
	menuOpen, menuAt := ui.NewSignal(false), ui.NewSignal(ui.Point{})

	ui.Shortcut(ui.Cmd, ui.KeyF, sess.toggleSearch)
	// With several terminals on screen the shortcut searches the focused one.
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.BgPanel)).OnShortcut(ui.Cmd, ui.KeyF, sess.toggleSearch).Children(func() {
		ui.Show(func() bool { sess.rev.Track(); return sess.SearchOpen }, func() { renderSearch(sess, pal) })

		host := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0))
		host.Children(func() {
			term := terminal.View(sess.Term).Style(s.Width(s.Fill), s.Height(s.Fill))
			focus := func() { term.Focus(ui.FocusOptions{PreventScroll: true}) }
			unmount := sess.mount(c, term)
			ui.OnCleanup(unmount)

			if props.WantsFocus != nil {
				ui.Watch(props.WantsFocus, func(wants, _ bool) {
					if !wants {
						return
					}
					if !term.Focused() {
						focus()
					}
					if props.OnFocusTaken != nil {
						props.OnFocusTaken()
					}
				})
			}
			if sess.Conn != nil && !sess.ReadOnly {
				type activity struct{ window, focused bool }
				ui.Watch(func() activity { return activity{c.WindowActive().Get(), term.Focused()} }, func(a, _ activity) {
					sess.Conn.setDesktopActive(a.window, a.focused)
				})
			}
			if !sess.ReadOnly {
				host.OnDataDrop(transfer.DropOptions{Formats: attachmentFormats}, func(drop transfer.Drop) {
					focus()
					if sess.Conn != nil {
						sess.Conn.noteDesktopActivity()
					}
					sess.attachments.paste(drop.Data, false, sess.Term.Paste)
				})
			}
			host.ObserveInput(func(ev ui.InputEvent) {
				if sess.linkPreview.card.keyboard {
					// The input is the card's, but for a press beside it.
					if ev.Kind != ui.InputPointerDown || sess.linkPreview.control.Bounds().Contains(ui.Point{X: host.Bounds().X + ev.X, Y: host.Bounds().Y + ev.Y}) {
						return
					}
				}
				sess.observePreviewInput(ev)
				if !sess.ReadOnly && sess.Conn != nil && (ev.Kind == ui.InputText || ev.Kind == ui.InputKeyDown) {
					sess.Conn.noteDesktopActivity()
				}
				if !sess.ReadOnly && ev.Kind == ui.InputPointerDown && ev.Button == 1 && props.OnAction != nil {
					sess.dismissLinkPreview()
					menuAt.Set(ui.Point{X: ev.X, Y: ev.Y})
					menuOpen.Set(true)
				}
			})

			sess.followLinkPreview(c, host, term)
			renderLinkPreview(sess, term, pal)
			if !sess.ReadOnly {
				renderMenu(menuOpen, menuAt, props)
				renderViewportOverlay(sess, pal, focus)
			}
		})
	})
}

func (s *PaneSession) toggleSearch() {
	if s.SearchOpen {
		s.closeSearch()
		return
	}
	s.SearchOpen = true
	s.rev.Touch()
}

func (s *PaneSession) closeSearch() {
	s.SearchOpen, s.SearchText = false, ""
	s.Term.Search("")
	s.rev.Touch()
}

func renderSearch(sess *PaneSession, pal theme.Palette) {
	text := ui.NewSignal(sess.SearchText)
	info := rx.Derive(func() terminal.SearchStatus { return sess.SearchInfo }, &sess.rev)
	none := func() bool { return info.Get().Total == 0 }
	uikit.Toolbar(pal, func() {
		inp := uikit.Input(text, pal, uikit.InputProps{
			Size:        theme.SizeSM,
			Prefix:      icons.Search,
			Placeholder: "Find in terminal…",
			Label:       "Find in terminal",
			Width:       240,
			Clearable:   true,
		})
		inp.OnChange(func() {
			sess.SearchText = text.Peek()
			sess.Term.Search(sess.SearchText)
		})
		inp.OnSubmit(sess.Term.SearchNext)
		ui.Text(func() string {
			switch st := info.Get(); {
			case st.Total > 0:
				return fmt.Sprintf("%d / %d", st.Selected+1, st.Total)
			case text.Get() != "":
				return "0 / 0"
			default:
				return ""
			}
		}).Style(s.FontSize(theme.FontXS+0.5), s.FontFeatures("tnum"), s.SingleLine(true), s.TextColor(func() s.Color {
			if none() {
				return pal.TextMuted
			}
			return pal.TextSecondary
		}))
		ui.Box().Style(s.Width(s.Fill))
		uikit.ActionIcon(icons.ArrowUp, pal, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 13, Title: "Previous match", Disabled: none}).OnClick(sess.Term.SearchPrevious)
		uikit.ActionIcon(icons.ArrowDown, pal, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 13, Title: "Next match", Disabled: none}).OnClick(sess.Term.SearchNext)
		uikit.ActionIcon(icons.Close, pal, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 13, Title: "Close search"}).OnClick(sess.closeSearch)
	})
}

func renderMenu(open *ui.Signal[bool], at *ui.Signal[ui.Point], props ViewProps) {
	pal := props.Palette
	anchor := ui.Box().Style(s.Position(s.Absolute), s.Width(1), s.Height(1),
		s.Left(func() float32 { return at.Get().X }), s.Top(func() float32 { return at.Get().Y }))
	menu := ui.ContextMenuBase(anchor, open)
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
			if item.icon == icons.MessageSquare && !ui.Untrack(func() bool { return rx.On(props.ContinueInChat) }) {
				continue
			}
			if item.danger {
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(3, 0, 3, 0), s.Background(pal.BorderSubtle))
			}
			uikit.MenuRow(menu, item.icon, item.label, item.hotkey, item.danger, nil, pal).OnClick(func() { props.OnAction(item.label) })
		}
	})
}

type overlayKind int

const (
	overlayNone      overlayKind = iota
	overlayFit                   // Another window's size: a chip
	overlayDriving               // A phone drives: a card
	overlayMinimized             // The card, minimized to a chip
	overlayHeld                  // Still at a phone's size after it left: a card
)

// overlayState is what the viewport overlay shows.
type overlayState struct {
	kind       overlayKind
	pending    bool
	all        bool
	cols, rows int
}

func (s *PaneSession) overlay() overlayState {
	st := s.MobileState()
	out := overlayState{pending: s.restorePending.Load(), all: s.MobileHoldCount() > 1, cols: st.MobileCols, rows: st.MobileRows}
	switch {
	case st.MobileDriving && s.OverlayCollapsedForDriver == st.DriverClientID:
		out.kind = overlayMinimized
	case st.MobileDriving:
		out.kind = overlayDriving
	case st.MobileFit:
		out.kind = overlayHeld
	default:
		gridDiffers := st.DesktopCols > 0 && st.DesktopRows > 0 &&
			st.LastCols > 0 && st.LastRows > 0 &&
			(st.DesktopCols != st.LastCols || st.DesktopRows != st.LastRows)
		if (st.RemoteDesktopFit && (gridDiffers || st.DesktopCols == 0 || st.LastCols == 0)) ||
			(st.RemoteViewport && gridDiffers) {
			out.kind = overlayFit
		}
	}
	return out
}

func renderViewportOverlay(sess *PaneSession, pal theme.Palette, focus func()) {
	// Minimizing lasts while that phone drives.
	ui.Watch(func() string { sess.rev.Track(); return sess.MobileState().DriverClientID }, func(driver, _ string) {
		if sess.OverlayCollapsedForDriver != "" && sess.OverlayCollapsedForDriver != driver {
			sess.OverlayCollapsedForDriver = ""
			sess.rev.Touch()
		}
	})
	state := rx.Derive(sess.overlay, &sess.rev)
	pending := func() bool { return state.Get().pending }
	restore := func() {
		sess.TriggerRestore()
		focus()
	}
	ui.DynamicOn(func() overlayKind { return state.Get().kind }, func(kind overlayKind) {
		switch kind {
		case overlayFit:
			overlayChip(pal, func() {
				ui.Icon(icons.Terminal).Style(s.Width(13), s.Height(13), s.TextColor(pal.TextMuted), s.NoShrink(true))
				ui.Text("Sized for another window").Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(pal.TextPrimary), s.SingleLine(true))
				uikit.Button("Fit this window", pal, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: pending, Loading: pending}).OnClick(restore)
			})
		case overlayMinimized:
			overlayChip(pal, func() {
				ui.Icon(icons.Smartphone).Style(s.Width(13), s.Height(13), s.TextColor(pal.Accent), s.NoShrink(true))
				tint := s.Background(pal.FillTertiary)
				ui.ButtonBase().Style(s.Padding(2, 4, 2, 4), s.Radius(theme.RadiusXS), s.Cursor(s.CursorPointer), theme.ButtonTransition, s.Hover(tint), s.Focused(tint)).
					Label("Phone driving").OnClick(func() {
					sess.OverlayCollapsedForDriver = ""
					sess.rev.Touch()
				}).Children(func() {
					ui.Text("Phone driving").Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(pal.TextPrimary), s.SingleLine(true))
				})
				ui.Show(func() bool { return !pending() }, func() {
					uikit.Button("Take back", pal, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).OnClick(restore)
				})
			})
		case overlayDriving, overlayHeld:
			renderHandoffCard(sess, state, kind == overlayDriving, pal, restore)
		}
	})
}

func overlayChip(pal theme.Palette, content func()) {
	ui.Row().Style(s.Position(s.Absolute), s.Top(10), s.Right(12), s.ZIndex(50), s.Padding(4, 6, 4, 10), s.Gap(7), s.Radius(theme.RadiusPill),
		s.Align(s.Center), s.Background(pal.BgElevated), pal.Elevate(theme.ElevationOverlay)).Children(content)
}

func renderHandoffCard(sess *PaneSession, state *ui.Memo[overlayState], driving bool, pal theme.Palette, restore func()) {
	pending := func() bool { return state.Get().pending }
	title, body, dot := "Still sized for your phone", "Your phone session ended. Restore to fit this window.", pal.Warning
	primaryLabel, allLabel := "Restore", "Restore all"
	if driving {
		title, body, dot = "Your phone is in control", "Desktop typing is paused while output keeps streaming.", pal.Accent
		primaryLabel, allLabel = "Take back", "Take back all"
	}
	size := func() string {
		if st := state.Get(); st.cols > 0 && st.rows > 0 {
			return fmt.Sprintf("%d×%d", st.cols, st.rows)
		}
		return ""
	}

	ui.Column().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.ZIndex(50)).PassThrough(true).Children(func() {
		ui.Column().Style(s.Width(376), s.Padding(16), s.Gap(10), s.Radius(theme.RadiusLG), s.Background(pal.BgElevated), pal.Elevate(theme.ElevationDialog)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(8), s.Height(8), s.Radius(theme.RadiusPill), s.Background(dot), s.NoShrink(true))
				ui.Text(title).Style(s.FontSize(theme.FontBase+0.5), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(pal.TextPrimary), s.SingleLine(true))
				ui.Show(func() bool { return size() != "" }, func() {
					uikit.Tag(size, pal, uikit.TagProps{Tone: uikit.ToneNeutral, Tabular: true})
				})
				ui.Box().Style(s.Width(s.Fill))
				if driving {
					uikit.ActionIcon(icons.Minus, pal, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 13, Title: "Minimize handoff banner"}).OnClick(func() {
						sess.OverlayCollapsedForDriver = sess.MobileState().DriverClientID
						sess.rev.Touch()
					})
				}
			})
			ui.Text(body).Style(s.FontSize(theme.FontSM), s.TextColor(pal.TextSecondary))
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(s.Fill))
				ui.Show(func() bool { return state.Get().all }, func() {
					uikit.Button(allLabel, pal, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: pending}).OnClick(sess.TriggerRestoreAll)
				})
				uikit.Button(primaryLabel, pal, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Loading: pending, Disabled: pending}).OnClick(restore)
			})
		})
	})
}
