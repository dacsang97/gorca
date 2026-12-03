package browserpane

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// State tracks one restored or newly opened Browser tab inside a Gorca pane.
type State struct {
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
	// Reject any other explicit URI scheme (`javascript:`, `file:`, `data:`, `about:srcdoc`, etc.).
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
		ui.Column(c).Fill().Padding(24).Background(p.BgPanel).Children(func() {
			ui.Text(c, "Loading browser tab…").FontSize(12).TextColor(p.TextMuted)
		})
		return
	}

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		// Multi-page strip when multiple saved pages exist in this BrowserWorkspace
		if len(st.Pages) > 1 {
			ui.Row(c).FillWidth().Height(30).PaddingX(10).Gap(6).Background(p.BgSurface).Children(func() {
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
					btn := ui.ButtonBase(c).Height(22).PaddingX(8).Radius(5)
					if active {
						btn.Background(p.BgActive)
					} else if btn.Hovered() {
						btn.Background(p.BgHover)
					}
					btn.Children(func() {
						ui.Text(c, lbl).FontSize(11).TextColor(p.TextPrimary).SingleLine()
					})
					if btn.Clicked() {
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

		// Navigation & URL bar
		ui.Row(c).FillWidth().Height(38).PaddingX(10).Gap(6).Background(p.BgSurface).Children(func() {
			if navBtn(c, "←", st.HistoryIdx > 0, p) {
				if u, ok := st.Back(); ok && cb.OnNavigate != nil {
					cb.OnNavigate(u)
				}
			}
			if navBtn(c, "→", st.HistoryIdx+1 < len(st.History), p) {
				if u, ok := st.Forward(); ok && cb.OnNavigate != nil {
					cb.OnNavigate(u)
				}
			}
			if navBtn(c, "↻", st.CurrentURL != "", p) {
				if st.CurrentURL != "" && cb.OnNavigate != nil {
					cb.OnNavigate(st.CurrentURL)
				}
			}

			inp := ui.TextInput(c, &st.AddressInput).Placeholder("Enter http:// or https:// URL…").FillWidth()
			if inp.Submitted() || navBtn(c, "Go", true, p) {
				if next := st.Navigate(st.AddressInput); next != "" && cb.OnNavigate != nil {
					cb.OnNavigate(next)
				}
			}

			if st.CurrentURL != "" && cb.OnOpenExternal != nil {
				if navBtn(c, "↗", true, p) {
					cb.OnOpenExternal(st.CurrentURL)
				}
			}
		})
		theme.HDivider(c, p.BorderSubtle)

		// Content area: workspace doc preview OR native embedded WebView OR headless summary
		if st.DocFilePath != "" {
			ui.Scroll(c).Fill().Padding(18).Children(func() {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, "Workspace Document: "+st.DocFilePath).FontSize(12).FontWeight(600).TextColor(p.Accent)
					if st.DocContent != "" {
						ui.Text(c, st.DocContent).FontSize(12.5).TextColor(p.TextPrimary)
					} else {
						ui.Text(c, "Loading workspace document…").FontSize(12).TextColor(p.TextMuted)
					}
				})
			})
			return
		}

		if st.CurrentURL != "" && cb.RenderWebView != nil {
			key := firstNonEmptyStr(st.BrowserWorkspaceID, st.TabID, st.CurrentURL)
			if cb.RenderWebView(c, key, st.CurrentURL) {
				return
			}
		}

		ui.Column(c).Fill().Padding(24).Gap(10).Children(func() {
			if st.CurrentURL != "" {
				ui.Text(c, firstNonEmptyStr(st.Title, "Restored Browser Tab")).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
				ui.Text(c, st.CurrentURL).FontSize(12).TextColor(p.Accent)
				if cb.OnOpenExternal != nil && ui.PrimaryButton(c, "Open in System Browser").Clicked() {
					cb.OnOpenExternal(st.CurrentURL)
				}
			} else {
				ui.Text(c, "Enter a URL above to browse inside this workspace.").FontSize(12).TextColor(p.TextMuted)
			}
		})
	})
}

func navBtn(c *ui.Context, label string, enabled bool, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(8).PaddingY(4).Radius(5)
	col := p.TextMuted
	if enabled {
		col = p.TextPrimary
		if b.Hovered() {
			b.Background(p.BgHover)
		}
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(col)
	})
	return enabled && b.Clicked()
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
