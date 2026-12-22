package browserpane

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	fill     = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	barStyle = s.Of(s.Width(s.Fill), s.Height(theme.ToolbarH), s.Padding(0, 10, 0, 10), s.Gap(5), s.Align(s.Center), s.Background(theme.Colors.BgPanel))
)

// liveView is Live, and whether the page has a WebView that reports it.
type liveView struct {
	Live
	has bool
}

// paneView is a mounted pane.
type paneView struct {
	st   *State
	cb   Callbacks
	p    theme.Palette
	key  *ui.Memo[string]
	url  *ui.Memo[string]
	doc  *ui.Memo[documentView]
	live *ui.Memo[liveView]
	// find is the find bar's field while it shows; focusFind has the next one
	// take the focus.
	find      *ui.TextInputElement
	focusFind bool
	// asked counts the navigations asked for here, each another try at a page
	// that could not show.
	asked *ui.Signal[int]
}

// Render shows a Browser tab, or that it loads for a nil st.
func Render(st *State, cb Callbacks) {
	p := cb.Palette
	if st == nil {
		ui.Column().Style(fill, s.Align(s.Center), s.Justify(s.Center), s.Background(p.BgPanel)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				uikit.Spinner(14, p.TextMuted)
				ui.Text("Loading browser tab…").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted))
			})
		})
		return
	}

	v := &paneView{
		st: st, cb: cb, p: p, asked: ui.NewSignal(0),
		key: rx.Derive(st.PageKey, &st.Rev),
		url: rx.Derive(func() string { return st.CurrentURL }, &st.Rev),
		doc: rx.Derive(st.documentView, &st.Rev),
	}
	v.live = rx.DeriveDeep(func() liveView {
		if cb.Live == nil || v.url.Get() == "" || v.doc.Get().path != "" {
			return liveView{}
		}
		live, ok := cb.Live(v.key.Get())
		if !ok {
			return liveView{}
		}
		return liveView{Live: live, has: true}
	}, &st.Rev)

	var address *ui.TextInputElement
	ui.Column().Style(fill, s.Background(p.BgPanel)).Children(func() {
		ui.Show(func() bool { st.Rev.Track(); return len(st.Pages) > 1 }, v.pageStrip)
		address = v.toolbar()
		ui.Show(v.loading, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(2), s.Background(p.Accent))
		}, func() { theme.HDivider(p.BorderSubtle) })
		ui.Show(func() bool { return v.doc.Get().path != "" }, v.document, v.page)
	}).OnKey(func(ev ui.KeyEvent) bool { return v.shortcut(ev, address) })
}

func (v *paneView) has() bool     { return v.live.Get().has }
func (v *paneView) loading() bool { return v.live.Get().Loading }

// command asks the page to act, if it has a WebView.
func (v *paneView) command(cmd Command) {
	if v.live.Peek().has && v.cb.OnCommand != nil {
		v.cb.OnCommand(v.key.Peek(), cmd)
		v.st.Rev.Touch()
	}
}

func (v *paneView) navigate(url string) {
	v.st.Rev.Touch()
	if v.cb.OnNavigate != nil {
		v.cb.OnNavigate(url)
		v.st.Rev.Touch()
	}
	v.asked.Set(v.asked.Peek() + 1)
}

// shortcut takes the keys the page leaves to the pane when it does not use them.
func (v *paneView) shortcut(ev ui.KeyEvent, address *ui.TextInputElement) bool {
	type chord struct {
		mods ui.Modifiers
		key  ui.Key
	}
	pressed := chord{ev.Mods, ev.Key}
	if pressed == (chord{ui.Cmd, ui.KeyL}) {
		address.Focus()
		return true
	}
	if !v.live.Peek().has {
		return false
	}
	var kind CommandKind
	switch pressed {
	case chord{ui.Cmd, ui.KeyF}:
		if v.find != nil {
			v.find.Focus()
		} else {
			v.focusFind = true
			v.st.findOpen.Set(true)
		}
		return true
	case chord{ui.Cmd, ui.KeyR}, chord{0, ui.KeyF5}:
		kind = CmdReload
	case chord{ui.Cmd, ui.KeyEqual}, chord{ui.Cmd | ui.Shift, ui.KeyEqual}:
		kind = CmdZoomIn
	case chord{ui.Cmd, ui.KeyMinus}:
		kind = CmdZoomOut
	case chord{ui.Cmd, ui.Key0}:
		kind = CmdZoomReset
	case chord{0, ui.KeyF12}:
		kind = CmdDevTools
	case chord{ui.Alt, ui.KeyLeft}, chord{0, ui.KeyBack}:
		kind = CmdBack
	case chord{ui.Alt, ui.KeyRight}, chord{0, ui.KeyForward}:
		kind = CmdForward
	default:
		return false
	}
	v.command(Command{Kind: kind})
	return true
}

func (v *paneView) icon(icon *ui.SVG, title string, disabled func() bool, onClick func()) {
	uikit.ActionIcon(icon, v.p, uikit.ActionIconProps{
		BoxSize: theme.ControlXS, GlyphSize: 13.5, Title: title, Disabled: disabled,
	}).OnClick(onClick)
}

func (v *paneView) toolbar() (address *ui.TextInputElement) {
	st, cb, p := v.st, v.cb, v.p
	send := func(kind CommandKind) func() { return func() { v.command(Command{Kind: kind}) } }
	ui.Row().Style(barStyle).Children(func() {
		v.icon(icons.ArrowLeft, "Back", func() bool { return !v.live.Get().CanGoBack }, send(CmdBack))
		v.icon(icons.ArrowRight, "Forward", func() bool { return !v.live.Get().CanGoForward }, send(CmdForward))
		ui.Show(v.loading, func() { v.icon(icons.Close, "Stop", nil, send(CmdStop)) }, func() {
			v.icon(icons.Refresh, "Reload", func() bool { return v.url.Get() == "" || v.doc.Get().path != "" }, func() {
				if v.live.Peek().has {
					v.command(Command{Kind: CmdReload})
				} else {
					v.navigate(st.CurrentURL)
				}
			})
		})

		text := rx.Mirror(func() string { st.Rev.Track(); return st.AddressInput })
		address = uikit.Input(text, p, uikit.InputProps{
			Variant:     uikit.FieldFilled,
			Size:        theme.SizeSM,
			Prefix:      icons.Globe,
			Placeholder: "Enter http:// or https:// URL…",
			Label:       "Browser address",
			Clearable:   true,
			Grow:        true,
		})
		address.OnChange(func() {
			st.AddressInput = text.Peek()
			st.Rev.Touch()
		})
		goTo := func() {
			if next := st.Navigate(st.AddressInput); next != "" {
				v.navigate(next)
			}
		}
		address.OnSubmit(goTo)
		uikit.Button("Go", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(goTo)

		zoom := func() float64 { return v.live.Get().Zoom }
		ui.Show(func() bool { return zoom() > 0 && (zoom() < 0.999 || zoom() > 1.001) }, func() {
			uikit.Button(func() string { return zoomLabel(zoom()) }, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).OnClick(send(CmdZoomReset))
		})
		ui.Show(v.has, func() { v.icon(icons.Hammer, "Developer Tools", nil, send(CmdDevTools)) })
		if cb.OnOpenExternal != nil {
			ui.Show(func() bool { return v.url.Get() != "" }, func() {
				v.icon(icons.ExternalLink, "Open in system browser", nil, func() { cb.OnOpenExternal(st.CurrentURL) })
			})
		}
	})
	return address
}

// page shows the active page under the toolbar, with what it asks and found.
func (v *paneView) page() {
	st := v.st
	ui.Show(func() bool { return v.has() && st.findOpen.Get() }, v.findBar)

	type question struct {
		key string
		id  uint64
		has bool
	}
	ui.DynamicOn(func() question {
		if pr := v.live.Get().Prompt; pr != nil {
			return question{v.key.Get(), pr.ID, true}
		}
		return question{}
	}, func(q question) {
		if pr := v.live.Peek().Prompt; q.has && pr != nil {
			v.prompt(q.key, *pr)
		}
	})
	// What was typed for one question is no answer to another.
	ui.Watch(func() uint64 {
		if pr := v.live.Get().Prompt; pr != nil {
			return pr.ID
		}
		return 0
	}, func(id, _ uint64) {
		if id != 0 && id != st.promptID {
			st.promptID = id
			st.authUser.Set("")
			st.authPass.Set("")
		}
	})

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		type page struct {
			key   string
			shown bool
		}
		ui.DynamicOn(func() page { return page{v.key.Get(), v.url.Get() != ""} }, func(pg page) {
			if pg.shown {
				v.webView(pg.key)
				return
			}
			uikit.EmptyState(icons.Globe, "Browser ready", "Enter an http:// or https:// URL above to preview inside this workspace.", "", v.p, nil)
		})
	})

	ui.Show(func() bool { return len(v.live.Get().Downloads) > 0 }, v.downloads)
}

// webView hosts the page of key. The host stays as the page loads, fails and
// moves; a failure hides it.
func (v *paneView) webView(key string) {
	st, cb, p := v.st, v.cb, v.p
	last := ""
	url := func() string {
		// Another page's URL is not for this one, about to go.
		if v.key.Get() == key && v.url.Get() != "" {
			last = v.url.Get()
		}
		return last
	}
	failed := func() bool { return v.live.Get().LoadError != nil }
	type try struct {
		url   string
		asked int
	}
	mounted, tried := false, try{}
	ui.Column().Style(fill).Hidden(failed).Children(func() {
		ui.DynamicOn(func() try {
			if !mounted {
				tried = try{url(), v.asked.Get()}
			}
			return tried
		}, func(try) {
			if cb.RenderWebView != nil && cb.RenderWebView(key, url) {
				mounted = true
				return
			}
			title := func() string { st.Rev.Track(); return firstNonEmptyStr(st.Title, "Restored Browser Tab") }
			if cb.OnOpenExternal == nil {
				uikit.EmptyState(icons.Globe, title, url, "", p, nil)
				return
			}
			uikit.EmptyState(icons.Globe, title, url, "Open in System Browser", p, func() { cb.OnOpenExternal(st.CurrentURL) })
		})
	})
	ui.Show(failed, func() {
		uikit.EmptyState(icons.TriangleAlert, "This page couldn't load", func() string {
			if f := v.live.Get().LoadError; f != nil {
				return firstNonEmptyStr(f.Description, f.URL)
			}
			return ""
		}, "Retry", p, func() { v.command(Command{Kind: CmdReload}) })
	})
}

// activePage is a filled button's look over a ghost one, for the active page.
var activePage = s.Of(s.Background(theme.Colors.BgSurfaceAlt), s.TextColor(theme.Colors.SecondaryText),
	s.Hover(s.Background(theme.Colors.BgSurfaceAlt.Alpha(.8))), s.Pressed(s.Background(theme.Colors.BgAccent)))

func (v *paneView) pageStrip() {
	st, cb, p := v.st, v.cb, v.p
	ids := rx.DeriveDeep(func() []string {
		ids := make([]string, len(st.Pages))
		for i, page := range st.Pages {
			ids[i] = page.ID
		}
		return ids
	}, &st.Rev)
	active := ui.NewSelector(rx.Derive(func() string { return st.ActivePageID }, &st.Rev))
	ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 10, 0, 10), s.Gap(5), s.Align(s.Center), s.Background(p.BgPanel)).Children(func() {
		ui.For(ids, func(id string) string { return id }, func(id string) {
			label := ""
			ui.Row().Style(s.Gap(1), s.Align(s.Center), s.MaxWidth(220)).Children(func() {
				uikit.Button(rx.Derive(func() string {
					if page, ok := st.page(id); ok {
						label = firstNonEmptyStr(page.Title, page.URL, page.DocFilePath)
					}
					return label
				}, &st.Rev), p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).
					Style(s.When(func() bool { return active.Is(id) }, activePage)).
					OnClick(func() {
						page, ok := st.page(id)
						if !ok || id == st.ActivePageID {
							return
						}
						page = st.selectPage(page)
						st.Rev.Touch()
						if cb.OnSelectPage != nil {
							cb.OnSelectPage(page)
							st.Rev.Touch()
						}
					})
				if cb.OnClosePage != nil {
					uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 18, GlyphSize: 11, Title: "Close Page"}).OnClick(func() {
						if page, ok := st.page(id); ok {
							cb.OnClosePage(page)
							st.Rev.Touch()
						}
					})
				}
			})
		})
	})
	theme.HDivider(p.BorderSubtle)
}

func (s *State) page(id string) (splittree.BrowserPage, bool) {
	i := slices.IndexFunc(s.Pages, func(p splittree.BrowserPage) bool { return p.ID == id })
	if i < 0 {
		return splittree.BrowserPage{}, false
	}
	return s.Pages[i], true
}

// documentView is what the pane shows of a document.
type documentView struct {
	path, content, err string
	phase              documentPhase
}

func (s *State) documentView() documentView {
	doc := s.selectedDocument()
	v := documentView{path: doc.path, content: doc.content, phase: doc.phase}
	if doc.err != nil {
		v.err = doc.err.Error()
	}
	return v
}

func (v *paneView) document() {
	cb, p := v.cb, v.p
	note := func(text string) {
		ui.Text(text).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
	}
	ui.ScrollView().Style(fill, s.Padding(20)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Icon(func() *ui.SVG { return icons.FileSVG(v.doc.Get().path, false) }).Style(s.TextColor(p.TextMuted), s.Width(14), s.Height(14), s.NoShrink(true))
				ui.Text(func() string { return "Workspace Document · " + v.doc.Get().path }).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextSecondary))
			})
			type shown struct {
				phase documentPhase
				empty bool
			}
			ui.DynamicOn(func() shown { doc := v.doc.Get(); return shown{doc.phase, doc.content == ""} }, func(is shown) {
				switch is.phase {
				case documentPending:
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						uikit.Spinner(12, p.TextMuted)
						note("Loading workspace document…")
					})
				case documentReady:
					if is.empty {
						note("This document is empty.")
					} else {
						ui.Text(func() string { return v.doc.Get().content }).Style(s.FontSize(theme.FontBase), s.TextColor(p.TextPrimary))
					}
				case documentFailed:
					ui.Text(func() string { return "Could not load document: " + v.doc.Get().err }).Style(s.FontSize(theme.FontSM), s.TextColor(p.Danger))
					if cb.OnRetryDocument != nil {
						ui.Row().Children(func() {
							uikit.Button("Retry", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeMD}).OnClick(func() {
								cb.OnRetryDocument()
								v.st.Rev.Touch()
							})
						})
					}
				case documentIdle:
					note("Workspace document is unavailable.")
				}
			})
		})
	})
}
