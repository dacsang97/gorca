package browserpane

import (
	"slices"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// State tracks one restored or newly opened Browser tab inside a Gorca pane.
type State struct {
	StateKey           string
	TabID              string
	WorktreeID         string
	BrowserWorkspaceID string
	ActivePageID       string
	Pages              []splittree.BrowserPage
	// CurrentURL is the active page's URL: what the user asked for, then
	// where the page went (Live).
	CurrentURL   string
	AddressInput string
	Title        string

	// liveURL is the page URL last followed, so a pane only follows a page
	// that moved, not one still on its way to what the user asked for.
	liveURL   string
	findOpen  bool
	findQuery string
	focusFind bool
	focusAddr bool
	promptID  uint64
	authUser  string
	authPass  string

	documentMu      sync.Mutex
	document        documentState
	documentRequest uint64
}

type documentPhase uint8

const (
	documentIdle documentPhase = iota
	documentPending
	documentReady
	documentFailed
)

type documentState struct {
	pageID  string
	path    string
	content string
	err     error
	phase   documentPhase
}

type Callbacks struct {
	Palette theme.Palette
	// OnNavigate loads a URL the user entered in the active page.
	OnNavigate      func(url string)
	OnSelectPage    func(page splittree.BrowserPage)
	OnClosePage     func(page splittree.BrowserPage)
	OnRetryDocument func()
	OnOpenExternal  func(url string)
	RenderWebView   func(c *ui.Context, key, url string) bool
	// Live reports what the active page shows; OnCommand and OnAnswer act
	// on it, by the key RenderWebView was given.
	Live      func(key string) (Live, bool)
	OnCommand func(key string, cmd Command)
	OnAnswer  func(key string, ans PromptAnswer)
}

// IsSafeBrowserURL reports whether raw is safe to load in an embedded Gorca WebView (`http://`, `https://`, or `about:blank`).
func IsSafeBrowserURL(raw string) bool {
	_, ok := SafeBrowserURL(raw)
	return ok
}

// IsSafeExternalURL reports whether raw is safe to pass to OS Shell.OpenExternal (`http://` or `https://` only).
func IsSafeExternalURL(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// SafeBrowserURL trims raw and permits only `http://`, `https://`, and `about:blank`.
func SafeBrowserURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return s, true
	}
	if lower == "about:blank" {
		return "about:blank", true
	}
	return "", false
}

func NewFromTab(tab splittree.Tab) *State {
	u, _ := SafeBrowserURL(tab.URL)
	pages := make([]splittree.BrowserPage, 0, len(tab.BrowserPages))
	activeMatched := false
	for _, pg := range tab.BrowserPages {
		cleanURL, _ := SafeBrowserURL(pg.URL)
		pg.URL = cleanURL
		if tab.ActivePageID != "" && pg.ID == tab.ActivePageID {
			activeMatched = true
		}
		pages = append(pages, pg)
	}
	activePageID := tab.ActivePageID
	docFP := tab.DocFilePath
	if len(pages) > 0 && !activeMatched {
		activePageID = pages[0].ID
		if u == "" && docFP == "" {
			u = pages[0].URL
			docFP = pages[0].DocFilePath
		}
	}
	return &State{
		StateKey:           firstNonEmptyStr(tab.BrowserWorkspaceID, tab.RemoteTabID, tab.ID),
		TabID:              tab.RemoteTabID,
		WorktreeID:         tab.WorktreeID,
		BrowserWorkspaceID: tab.BrowserWorkspaceID,
		ActivePageID:       activePageID,
		Pages:              pages,
		CurrentURL:         u,
		AddressInput:       u,
		Title:              tab.Title,
		document:           documentState{pageID: activePageID, path: docFP},
	}
}

// PageKey names the active page's WebView: its page ID, which the runtime
// streaming it to a phone also uses, or the tab's key for a tab without pages.
func (s *State) PageKey() string {
	return PageKey(s.StateKey, s.ActivePageID)
}

// PageKey names the WebView of a Browser tab's page.
func PageKey(stateKey, pageID string) string {
	if pageID != "" {
		return pageID
	}
	return stateKey
}

func (s *State) setDocumentPage(pageID, path string) {
	s.documentMu.Lock()
	defer s.documentMu.Unlock()
	if s.document.pageID != pageID || s.document.path != path {
		s.document = documentState{pageID: pageID, path: path}
	}
}

func (s *State) selectedDocument() documentState {
	s.documentMu.Lock()
	defer s.documentMu.Unlock()
	return s.document
}

// BeginDocumentLoad claims the selected document's next read. A failed read
// may only be restarted explicitly, not by another render.
func (s *State) BeginDocumentLoad(retry bool) (path string, request uint64) {
	s.documentMu.Lock()
	defer s.documentMu.Unlock()
	doc := &s.document
	if doc.path == "" || s.WorktreeID == "" {
		return "", 0
	}
	if doc.phase != documentIdle && !(retry && doc.phase == documentFailed) {
		return "", 0
	}
	doc.phase = documentPending
	doc.err = nil
	s.documentRequest++
	return doc.path, s.documentRequest
}

// CompleteDocumentLoad applies a result only to the read that still owns the
// selection, even if the user has since left and returned to the same page.
func (s *State) CompleteDocumentLoad(request uint64, content string, err error) bool {
	s.documentMu.Lock()
	defer s.documentMu.Unlock()
	doc := &s.document
	if doc.phase != documentPending || s.documentRequest != request {
		return false
	}
	if err != nil {
		doc.phase = documentFailed
		doc.err = err
	} else {
		doc.phase = documentReady
		doc.content = content
	}
	return true
}

func (s *State) selectPage(page splittree.BrowserPage) splittree.BrowserPage {
	page.URL, _ = SafeBrowserURL(page.URL)
	s.setDocumentPage(page.ID, page.DocFilePath)
	s.ActivePageID = page.ID
	s.CurrentURL = page.URL
	s.AddressInput = page.URL
	s.liveURL = ""
	s.findOpen = false
	return page
}

// Navigate points the active page at what the user entered, returning the
// URL to load, or "" for input that names none.
func (s *State) Navigate(rawURL string) string {
	u := normalizeInputURL(rawURL)
	if u == "" {
		return ""
	}
	s.setURL(u)
	s.setDocumentPage(s.ActivePageID, "")
	return u
}

func (s *State) setURL(u string) {
	if s.AddressInput == s.CurrentURL {
		s.AddressInput = u
	}
	s.CurrentURL = u
	for i := range s.Pages {
		if s.Pages[i].ID == s.ActivePageID || (s.ActivePageID == "" && i == 0) {
			s.Pages[i].URL = u
			break
		}
	}
}

// FollowLive moves the pane to where its page went by itself (a link, a
// redirect, history) and takes the page's title. It reports what changed,
// for the tab to save. displayURL is the page's URL as the user knows it.
func (s *State) FollowLive(displayURL, title string) (urlChanged, titleChanged bool) {
	if u, ok := SafeBrowserURL(displayURL); ok && u != s.liveURL {
		s.liveURL = u
		if u != s.CurrentURL && u != "about:blank" {
			s.setURL(u)
			urlChanged = true
		}
	}
	if title = strings.TrimSpace(title); title != "" && title != s.Title {
		s.Title = title
		for i := range s.Pages {
			if s.Pages[i].ID == s.ActivePageID || (s.ActivePageID == "" && i == 0) {
				s.Pages[i].Title = title
				break
			}
		}
		titleChanged = true
	}
	return urlChanged, titleChanged
}

// AddPage opens a page after the active one and makes it active.
func (s *State) AddPage(page splittree.BrowserPage) {
	if len(s.Pages) == 0 {
		// A tab without pages has one: the one it shows.
		s.Pages = append(s.Pages, splittree.BrowserPage{ID: s.ActivePageID, URL: s.CurrentURL, Title: s.Title})
	}
	at := len(s.Pages)
	if i := slices.IndexFunc(s.Pages, func(p splittree.BrowserPage) bool { return p.ID == s.ActivePageID }); i >= 0 {
		at = i + 1
	}
	s.Pages = slices.Insert(s.Pages, at, page)
	s.selectPage(page)
}

// RemovePage closes a page, the active one passing to its neighbour. It
// reports false for a tab's last page, which closes with its tab.
func (s *State) RemovePage(id string) (next splittree.BrowserPage, ok bool) {
	i := slices.IndexFunc(s.Pages, func(p splittree.BrowserPage) bool { return p.ID == id })
	if i < 0 || len(s.Pages) < 2 {
		return splittree.BrowserPage{}, false
	}
	s.Pages = slices.Delete(s.Pages, i, i+1)
	if s.ActivePageID != id {
		for _, p := range s.Pages {
			if p.ID == s.ActivePageID {
				return p, true
			}
		}
	}
	next = s.Pages[min(i, len(s.Pages)-1)]
	s.selectPage(next)
	return next, true
}

func normalizeInputURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if safe, ok := SafeBrowserURL(s); ok {
		return safe
	}
	lower := strings.ToLower(s)
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		hostPart := lower[:idx]
		portPart := s[idx+1:]
		if hostPart == "" || len(portPart) == 0 || portPart[0] < '0' || portPart[0] > '9' {
			return ""
		}
	}
	if strings.HasPrefix(lower, "localhost") || strings.HasPrefix(lower, "127.0.0.1") || strings.HasPrefix(lower, "100.") || strings.HasPrefix(lower, "10.") || strings.HasPrefix(lower, "192.168.") {
		return "http://" + s
	}
	return "https://" + s
}

func Render(c *ui.Context, st *State, cb Callbacks) {
	p := cb.Palette
	if st == nil {
		ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Background(p.BgPanel).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				uikit.Spinner(c, 14, p.TextMuted)
				ui.Text(c, "Loading browser tab…").FontSize(theme.FontSM).TextColor(p.TextMuted)
			})
		})
		return
	}

	doc := st.selectedDocument()
	key := st.PageKey()
	var live Live
	hasLive := false
	if doc.path == "" && st.CurrentURL != "" && cb.Live != nil {
		live, hasLive = cb.Live(key)
	}
	command := func(cmd Command) {
		if hasLive && cb.OnCommand != nil {
			cb.OnCommand(key, cmd)
		}
	}
	navigate := func(url string) {
		doc = documentState{}
		if cb.OnNavigate != nil {
			cb.OnNavigate(url)
		}
	}

	pane := ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		if len(st.Pages) > 1 {
			renderPageStrip(c, st, cb)
		}

		ui.Row(c).FillWidth().Height(theme.ToolbarH).PaddingX(10).Gap(5).AlignItems(ui.Center).Background(p.BgPanel).Children(func() {
			if uikit.ActionIcon(c, icons.ArrowLeft, p, uikit.ActionIconProps{
				BoxSize: theme.ControlXS, GlyphSize: 13.5, Title: "Back", Disabled: !live.CanGoBack,
			}).Clicked() {
				command(Command{Kind: CmdBack})
			}
			if uikit.ActionIcon(c, icons.ArrowRight, p, uikit.ActionIconProps{
				BoxSize: theme.ControlXS, GlyphSize: 13.5, Title: "Forward", Disabled: !live.CanGoForward,
			}).Clicked() {
				command(Command{Kind: CmdForward})
			}
			if live.Loading {
				if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{
					BoxSize: theme.ControlXS, GlyphSize: 13.5, Title: "Stop",
				}).Clicked() {
					command(Command{Kind: CmdStop})
				}
			} else if uikit.ActionIcon(c, icons.Refresh, p, uikit.ActionIconProps{
				BoxSize: theme.ControlXS, GlyphSize: 13.5, Title: "Reload", Disabled: st.CurrentURL == "" || doc.path != "",
			}).Clicked() {
				if hasLive {
					command(Command{Kind: CmdReload})
				} else {
					navigate(st.CurrentURL)
				}
			}

			inp := uikit.Input(c, &st.AddressInput, p, uikit.InputProps{
				Variant:     uikit.FieldFilled,
				Size:        theme.SizeSM,
				Prefix:      icons.Globe,
				Placeholder: "Enter http:// or https:// URL…",
				Label:       "Browser address",
				Clearable:   true,
				Grow:        true,
			})
			if st.focusAddr {
				st.focusAddr = false
				inp.Focus()
			}
			goClicked := uikit.Button(c, "Go", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault,
				Size:    theme.SizeSM,
			}).Clicked()
			if inp.Submitted() || goClicked {
				if next := st.Navigate(st.AddressInput); next != "" {
					navigate(next)
				}
			}

			if hasLive && live.Zoom > 0 && (live.Zoom < 0.999 || live.Zoom > 1.001) {
				if uikit.Button(c, zoomLabel(live.Zoom), p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
					command(Command{Kind: CmdZoomReset})
				}
			}
			if hasLive && uikit.ActionIcon(c, icons.Hammer, p, uikit.ActionIconProps{
				BoxSize: theme.ControlXS, GlyphSize: 13.5, Title: "Developer Tools",
			}).Clicked() {
				command(Command{Kind: CmdDevTools})
			}
			if st.CurrentURL != "" && cb.OnOpenExternal != nil {
				if uikit.ActionIcon(c, icons.ExternalLink, p, uikit.ActionIconProps{
					BoxSize: theme.ControlXS, GlyphSize: 13.5, Title: "Open in system browser",
				}).Clicked() {
					cb.OnOpenExternal(st.CurrentURL)
				}
			}
		})
		if live.Loading {
			ui.Box(c).FillWidth().Height(2).Background(p.Accent)
		} else {
			theme.HDivider(c, p.BorderSubtle)
		}

		if doc.path != "" {
			renderDocument(c, doc, cb)
			return
		}
		if hasLive && st.findOpen {
			renderFindBar(c, st, live, command, p)
		}
		if hasLive && live.Prompt != nil {
			renderPrompt(c, st, key, *live.Prompt, cb)
		}

		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			switch {
			case hasLive && live.LoadError != nil:
				f := live.LoadError
				uikit.EmptyState(c, icons.TriangleAlert, "This page couldn't load", firstNonEmptyStr(f.Description, f.URL), "Retry", p, func() {
					command(Command{Kind: CmdReload})
				})
			case st.CurrentURL != "" && cb.RenderWebView != nil && cb.RenderWebView(c, key, st.CurrentURL):
			case st.CurrentURL != "":
				var openFn func()
				actionLbl := ""
				if cb.OnOpenExternal != nil {
					actionLbl = "Open in System Browser"
					u := st.CurrentURL
					openFn = func() { cb.OnOpenExternal(u) }
				}
				uikit.EmptyState(c, icons.Globe, firstNonEmptyStr(st.Title, "Restored Browser Tab"), st.CurrentURL, actionLbl, p, openFn)
			default:
				uikit.EmptyState(c, icons.Globe, "Browser ready", "Enter an http:// or https:// URL above to preview inside this workspace.", "", p, nil)
			}
		})

		if hasLive && len(live.Downloads) > 0 {
			renderDownloads(c, live.Downloads, command, p)
		}
	})

	// The page leaves these keys to the pane when it does not use them.
	if pane.Shortcut(ui.Cmd, ui.KeyL) {
		st.focusAddr = true
		c.Invalidate()
	}
	if !hasLive {
		return
	}
	if pane.Shortcut(ui.Cmd, ui.KeyR) || pane.Shortcut(0, ui.KeyF5) {
		command(Command{Kind: CmdReload})
	}
	if pane.Shortcut(ui.Cmd, ui.KeyF) {
		st.findOpen, st.focusFind = true, true
		c.Invalidate()
	}
	if pane.Shortcut(ui.Cmd, ui.KeyEqual) || pane.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual) {
		command(Command{Kind: CmdZoomIn})
	}
	if pane.Shortcut(ui.Cmd, ui.KeyMinus) {
		command(Command{Kind: CmdZoomOut})
	}
	if pane.Shortcut(ui.Cmd, ui.Key0) {
		command(Command{Kind: CmdZoomReset})
	}
	if pane.Shortcut(0, ui.KeyF12) {
		command(Command{Kind: CmdDevTools})
	}
	if pane.Shortcut(ui.Alt, ui.KeyLeft) || pane.Shortcut(0, ui.KeyBack) {
		command(Command{Kind: CmdBack})
	}
	if pane.Shortcut(ui.Alt, ui.KeyRight) || pane.Shortcut(0, ui.KeyForward) {
		command(Command{Kind: CmdForward})
	}
}

func renderPageStrip(c *ui.Context, st *State, cb Callbacks) {
	p := cb.Palette
	ui.Row(c).FillWidth().Height(30).PaddingX(10).Gap(5).AlignItems(ui.Center).Background(p.BgPanel).Children(func() {
		for _, pg := range st.Pages {
			page := pg
			active := page.ID == st.ActivePageID
			lbl := firstNonEmptyStr(page.Title, page.URL, page.DocFilePath)
			variant := uikit.BtnGhost
			if active {
				variant = uikit.BtnFilled
			}
			ui.Row(c.Key("page-" + page.ID)).Gap(1).AlignItems(ui.Center).MaxWidth(220).Children(func() {
				if uikit.Button(c, lbl, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM}).Clicked() && !active {
					page = st.selectPage(page)
					if cb.OnSelectPage != nil {
						cb.OnSelectPage(page)
					}
				}
				if cb.OnClosePage != nil && uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{
					BoxSize: 18, GlyphSize: 11, Title: "Close Page",
				}).Clicked() {
					cb.OnClosePage(page)
				}
			})
		}
	})
	theme.HDivider(c, p.BorderSubtle)
}

func renderDocument(c *ui.Context, doc documentState, cb Callbacks) {
	p := cb.Palette
	ui.Scroll(c).Fill().Padding(20).Children(func() {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.FileSVG(doc.path, p.IsDark)).TextColor(p.TextMuted).Size(14, 14).Shrink(0)
				ui.Text(c, "Workspace Document · "+doc.path).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
			})
			switch doc.phase {
			case documentPending:
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					uikit.Spinner(c, 12, p.TextMuted)
					ui.Text(c, "Loading workspace document…").FontSize(theme.FontSM).TextColor(p.TextSecondary)
				})
			case documentReady:
				if doc.content == "" {
					ui.Text(c, "This document is empty.").FontSize(theme.FontSM).TextColor(p.TextSecondary)
				} else {
					ui.Text(c, doc.content).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
				}
			case documentFailed:
				ui.Text(c, "Could not load document: "+doc.err.Error()).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
				if cb.OnRetryDocument != nil {
					ui.Row(c).Children(func() {
						if uikit.Button(c, "Retry", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeMD}).Clicked() {
							cb.OnRetryDocument()
						}
					})
				}
			case documentIdle:
				ui.Text(c, "Workspace document is unavailable.").FontSize(theme.FontSM).TextColor(p.TextSecondary)
			}
		})
	})
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
