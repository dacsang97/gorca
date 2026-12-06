package browserpane

import (
	"strings"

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
	CurrentURL         string
	AddressInput       string
	Title              string
	DocFilePath        string
	DocContent         string
	History            []string
	HistoryIdx         int
}

type Callbacks struct {
	Palette        theme.Palette
	OnNavigate     func(url string)
	OnSelectPage   func(page splittree.BrowserPage)
	OnOpenExternal func(url string)
	RenderWebView  func(c *ui.Context, key, url string) bool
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
	st := &State{
		StateKey:           firstNonEmptyStr(tab.BrowserWorkspaceID, tab.RemoteTabID, tab.ID),
		TabID:              tab.RemoteTabID,
		WorktreeID:         tab.WorktreeID,
		BrowserWorkspaceID: tab.BrowserWorkspaceID,
		ActivePageID:       activePageID,
		Pages:              pages,
		CurrentURL:         u,
		AddressInput:       u,
		Title:              tab.Title,
		DocFilePath:        docFP,
	}
	if u != "" {
		st.History = []string{u}
		st.HistoryIdx = 0
	}
	return st
}

func (s *State) Navigate(rawURL string) string {
	u := normalizeInputURL(rawURL)
	if u == "" {
		return ""
	}
	s.CurrentURL = u
	s.AddressInput = u
	s.DocFilePath = ""
	if s.HistoryIdx >= 0 && s.HistoryIdx < len(s.History)-1 {
		s.History = s.History[:s.HistoryIdx+1]
	}
	if len(s.History) == 0 || s.History[len(s.History)-1] != u {
		s.History = append(s.History, u)
		s.HistoryIdx = len(s.History) - 1
	}
	for i := range s.Pages {
		if s.Pages[i].ID == s.ActivePageID || (s.ActivePageID == "" && i == 0) {
			s.Pages[i].URL = u
			break
		}
	}
	return u
}

func (s *State) Back() (string, bool) {
	if s.HistoryIdx <= 0 || len(s.History) == 0 {
		return "", false
	}
	s.HistoryIdx--
	u := s.History[s.HistoryIdx]
	s.CurrentURL = u
	s.AddressInput = u
	return u, true
}

func (s *State) Forward() (string, bool) {
	if s.HistoryIdx+1 >= len(s.History) {
		return "", false
	}
	s.HistoryIdx++
	u := s.History[s.HistoryIdx]
	s.CurrentURL = u
	s.AddressInput = u
	return u, true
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

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		if len(st.Pages) > 1 {
			ui.Row(c).FillWidth().Height(30).PaddingX(10).Gap(5).AlignItems(ui.Center).Background(p.BgPanel).Children(func() {
				for _, pg := range st.Pages {
					page := pg
					active := page.ID == st.ActivePageID
					lbl := page.Title
					if lbl == "" {
						lbl = page.URL
					}
					if lbl == "" {
						lbl = page.DocFilePath
					}
					variant := uikit.BtnGhost
					if active {
						variant = uikit.BtnFilled
					}
					if uikit.Button(c.Key("page-"+page.ID), lbl, p, uikit.ButtonProps{
						Variant: variant,
						Size:    theme.SizeSM,
					}).Clicked() {
						safeURL, _ := SafeBrowserURL(page.URL)
						page.URL = safeURL
						if st.DocFilePath != page.DocFilePath {
							st.DocContent = ""
						}
						st.ActivePageID = page.ID
						st.CurrentURL = safeURL
						st.AddressInput = safeURL
						st.DocFilePath = page.DocFilePath
						if cb.OnSelectPage != nil {
							cb.OnSelectPage(page)
						}
					}
				}
			})
			theme.HDivider(c, p.BorderSubtle)
		}

		ui.Row(c).FillWidth().Height(38).PaddingX(10).Gap(6).AlignItems(ui.Center).Background(p.BgPanel).Children(func() {
			if uikit.ActionIcon(c, icons.ArrowLeft, p, uikit.ActionIconProps{
				BoxSize:   26,
				GlyphSize: 14,
				Title:     "Back",
				Disabled:  st.HistoryIdx <= 0,
			}).Clicked() {
				if u, ok := st.Back(); ok && cb.OnNavigate != nil {
					cb.OnNavigate(u)
				}
			}
			if uikit.ActionIcon(c, icons.ArrowRight, p, uikit.ActionIconProps{
				BoxSize:   26,
				GlyphSize: 14,
				Title:     "Forward",
				Disabled:  st.HistoryIdx+1 >= len(st.History),
			}).Clicked() {
				if u, ok := st.Forward(); ok && cb.OnNavigate != nil {
					cb.OnNavigate(u)
				}
			}
			if uikit.ActionIcon(c, icons.Refresh, p, uikit.ActionIconProps{
				BoxSize:   26,
				GlyphSize: 13.5,
				Title:     "Reload",
				Disabled:  st.CurrentURL == "",
			}).Clicked() {
				if st.CurrentURL != "" && cb.OnNavigate != nil {
					cb.OnNavigate(st.CurrentURL)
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
			goClicked := uikit.Button(c, "Go", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault,
				Size:    theme.SizeSM,
			}).Clicked()
			if inp.Submitted() || goClicked {
				if next := st.Navigate(st.AddressInput); next != "" && cb.OnNavigate != nil {
					cb.OnNavigate(next)
				}
			}

			if st.CurrentURL != "" && cb.OnOpenExternal != nil {
				if uikit.ActionIcon(c, icons.ExternalLink, p, uikit.ActionIconProps{
					BoxSize:   26,
					GlyphSize: 13.5,
					Title:     "Open in system browser",
				}).Clicked() {
					cb.OnOpenExternal(st.CurrentURL)
				}
			}
		})
		theme.HDivider(c, p.BorderSubtle)

		if st.DocFilePath != "" {
			ui.Scroll(c).Fill().Padding(20).Children(func() {
				ui.Column(c).FillWidth().Gap(10).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Image(c, icons.FileSVG(st.DocFilePath, p.IsDark)).Size(14, 14).Shrink(0)
						ui.Text(c, "Workspace Document · "+st.DocFilePath).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
					})
					if st.DocContent != "" {
						ui.Text(c, st.DocContent).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
					} else {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							uikit.Spinner(c, 12, p.TextMuted)
							ui.Text(c, "Loading workspace document…").FontSize(theme.FontSM).TextColor(p.TextMuted)
						})
					}
				})
			})
			return
		}

		if st.CurrentURL != "" && cb.RenderWebView != nil {
			key := firstNonEmptyStr(st.StateKey, st.BrowserWorkspaceID, st.TabID, st.CurrentURL)
			if cb.RenderWebView(c, key, st.CurrentURL) {
				return
			}
		}

		if st.CurrentURL != "" {
			var openFn func()
			actionLbl := ""
			if cb.OnOpenExternal != nil {
				actionLbl = "Open in System Browser"
				u := st.CurrentURL
				openFn = func() { cb.OnOpenExternal(u) }
			}
			uikit.EmptyState(c, icons.Globe, firstNonEmptyStr(st.Title, "Restored Browser Tab"), st.CurrentURL, actionLbl, p, openFn)
		} else {
			uikit.EmptyState(c, icons.Globe, "Browser ready", "Enter an http:// or https:// URL above to preview inside this workspace.", "", p, nil)
		}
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
