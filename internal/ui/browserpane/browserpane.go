package browserpane

import (
	"slices"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// State tracks one restored or newly opened Browser tab inside a Gorca pane.
// NewFromTab makes one. Except for the document loads, its methods run on the
// UI thread.
type State struct {
	// Rev is touched after changing a field, and when Live or a document load
	// has news.
	Rev rx.Rev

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
	findOpen  *ui.Signal[bool]
	findQuery *ui.Signal[string]
	promptID  uint64
	authUser  *ui.Signal[string]
	authPass  *ui.Signal[string]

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
	// RenderWebView shows the page of key for as long as it is mounted, and
	// follows url. It reports false when it has no page to show.
	RenderWebView func(key string, url func() string) bool
	// Live reports what the active page shows; it is read again as State.Rev
	// is touched. OnCommand and OnAnswer act on the page, by the key
	// RenderWebView was given.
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
		findOpen:           ui.NewSignal(false),
		findQuery:          ui.NewSignal(""),
		authUser:           ui.NewSignal(""),
		authPass:           ui.NewSignal(""),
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
	s.findOpen.Set(false)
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

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
