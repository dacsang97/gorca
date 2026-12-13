//go:build !mygo_nowebview

package browserhost

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/egoist/mygo"
)

const (
	maxPendingPrompts = 8
	maxDownloads      = 20
	// progressRedraw spaces the redraws a download's progress asks for.
	progressRedraw = 250 * time.Millisecond
)

// pageChrome is what a desktop browser shows around a page: its failure,
// searches, the questions it waits on, and its downloads. Main thread for
// the page's events; mu for the pane, which reads it as it draws.
type pageChrome struct {
	mu         sync.Mutex
	loadErr    *browserpane.LoadFailure
	find       browserpane.FindResult
	findSeq    uint64
	prompts    []*pendingPrompt
	nextPrompt uint64
	// credentials answer an authentication challenge once, so a server
	// refusing them asks the user again instead of looping.
	credentials map[string]mygo.AuthResponse
	permissions map[string]bool // origin + "\x00" + permission
	certs       map[string]bool // host + "\x00" + sha256 of the certificate
	downloads   []*pageDownload
	nextDL      uint64
}

type pageDownload struct {
	browserpane.Download
	ctl        *mygo.DownloadControl
	lastRedraw time.Time
}

type pendingPrompt struct {
	browserpane.Prompt
	certKey string // the certificate a PromptCertificate asks about
}

func (pc *pageChrome) addPromptLocked(p pendingPrompt, same func(*pendingPrompt) bool) {
	for _, q := range pc.prompts {
		if q.Kind == p.Kind && same(q) {
			return
		}
	}
	if len(pc.prompts) >= maxPendingPrompts {
		return
	}
	pc.nextPrompt++
	p.ID = pc.nextPrompt
	pc.prompts = append(pc.prompts, &p)
}

func authKey(host, realm string, proxy bool) string {
	return host + "\x00" + realm + "\x00" + strconv.FormatBool(proxy)
}

func certKey(host string, der []byte) string {
	sum := sha256.Sum256(der)
	return strings.ToLower(host) + "\x00" + hex.EncodeToString(sum[:])
}

// blockedExternalSchemes never leave the page, even when the user agrees:
// they read local files, run script, or start Windows tools known to run
// code from a link.
var blockedExternalSchemes = map[string]bool{
	"file": true, "javascript": true, "vbscript": true, "data": true, "blob": true,
	"about": true, "chrome": true, "edge": true, "view-source": true, "res": true,
	"ms-msdt": true, "search-ms": true, "search": true, "ms-search": true, "ms-officecmd": true,
	"ms-word": true, "ms-excel": true, "ms-powerpoint": true, "ms-appinstaller": true,
	"shell": true, "hcp": true, "its": true, "mk": true,
}

// externalAppURL reports whether a link a page follows belongs to another
// app (mailto:, tel:, an editor's scheme) that may open after asking.
func externalAppURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme != "http" && scheme != "https" && !blockedExternalSchemes[scheme]
}

// loadFailureText names a WebView2 error status, which arrives only as a
// number; other platforms describe their failures themselves.
func loadFailureText(code int, desc string) string {
	if runtime.GOOS != "windows" {
		return desc
	}
	switch code {
	case 1, 2, 3, 4, 5:
		return "The site's security certificate is not trusted."
	case 6, 12:
		return "The server refused the connection or is not running."
	case 7:
		return "The server took too long to respond."
	case 8:
		return "The server sent an invalid response."
	case 9:
		// WebView2 reports a refused connection, as to a dev server not running, so.
		return "The server refused or dropped the connection; it may not be running."
	case 10, 11:
		return "The connection was interrupted."
	case 13:
		return "The server's address could not be found."
	case 15:
		return "The page redirected too many times."
	case 17, 18:
		return "The server needs you to sign in."
	}
	return desc
}

// installChrome handles a desktop page's questions, pop-ups, downloads and
// context menu, returning what removes its listeners. Its handlers run on
// the main thread.
func (m *Manager) installChrome(mp *managedPage, pg *mygo.Page) []func() {
	pc := &mp.chrome
	pg.SetAuthHandler(func(req mygo.AuthRequest) mygo.AuthResponse {
		key := authKey(req.Host, req.Realm, req.IsProxy)
		pc.mu.Lock()
		defer pc.mu.Unlock()
		if cred, ok := pc.credentials[key]; ok {
			delete(pc.credentials, key)
			return cred
		}
		pc.addPromptLocked(pendingPrompt{Prompt: browserpane.Prompt{Kind: browserpane.PromptAuth, Host: req.Host, Realm: req.Realm, Proxy: req.IsProxy}},
			func(q *pendingPrompt) bool {
				return q.Host == req.Host && q.Realm == req.Realm && q.Proxy == req.IsProxy
			})
		m.triggerInvalidate()
		return mygo.AuthResponse{}
	})
	pg.SetPermissionHandler(func(req mygo.PermissionRequest) bool {
		pc.mu.Lock()
		defer pc.mu.Unlock()
		var asked []string
		for _, perm := range req.Permissions {
			allowed, decided := pc.permissions[req.Origin+"\x00"+string(perm)]
			if decided && !allowed {
				return false
			}
			if !decided {
				asked = append(asked, string(perm))
			}
		}
		if len(asked) == 0 {
			return true
		}
		pc.addPromptLocked(pendingPrompt{Prompt: browserpane.Prompt{Kind: browserpane.PromptPermission, Origin: req.Origin, Permissions: asked}},
			func(q *pendingPrompt) bool { return q.Origin == req.Origin && slices.Equal(q.Permissions, asked) })
		m.triggerInvalidate()
		return false
	})
	pg.SetCertificateErrorHandler(func(e mygo.CertificateError) bool {
		key := certKey(e.Host, e.Certificate)
		pc.mu.Lock()
		defer pc.mu.Unlock()
		if pc.certs[key] {
			return true
		}
		mp.mu.Lock()
		pageURL := mp.url
		mp.mu.Unlock()
		pc.addPromptLocked(pendingPrompt{Prompt: browserpane.Prompt{Kind: browserpane.PromptCertificate, Host: e.Host, URL: pageURL, Detail: e.Error}, certKey: key},
			func(q *pendingPrompt) bool { return q.certKey == key })
		m.triggerInvalidate()
		return false
	})
	pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		safe, ok := browserpane.SafeBrowserURL(req.URL)
		if !ok {
			if externalAppURL(req.URL) && req.UserInitiated {
				m.askExternalApp(mp, req.URL)
			}
			return nil
		}
		// A pop-up a script opened on its own is refused, as browsers do.
		if !req.UserInitiated {
			return nil
		}
		if !m.openPage(mp, safe) {
			// No desktop pane shows this page (a phone's): follow the link in place.
			mp.mu.Lock()
			mp.url, mp.requested = safe, safe
			mp.mu.Unlock()
			_ = pg.LoadURL(safe)
			mp.wake()
		}
		return nil
	})
	offMenu := pg.OnContextMenu(func(e *mygo.ContextMenuEvent) {
		m.extendContextMenu(mp, pg, e)
	})
	offWillDL := pg.OnWillDownload(func(e *mygo.DownloadEvent) {
		pc.mu.Lock()
		pc.nextDL++
		d := &pageDownload{Download: browserpane.Download{ID: pc.nextDL, Name: filepath.Base(e.Path), Path: e.Path}}
		if d.Name == "." || d.Name == "" {
			d.Name = e.SuggestedName
		}
		pc.downloads = append(pc.downloads, d)
		if len(pc.downloads) > maxDownloads {
			pc.downloads = slices.DeleteFunc(pc.downloads, func(x *pageDownload) bool { return x.Done && x != d })
		}
		pc.mu.Unlock()
		ctl := mygo.ControlDownload(e)
		pc.mu.Lock()
		d.ctl = ctl
		pc.mu.Unlock()
		ctl.OnProgress(func(received, total int64) {
			pc.mu.Lock()
			d.Received, d.Total = received, total
			redraw := time.Since(d.lastRedraw) >= progressRedraw
			if redraw {
				d.lastRedraw = time.Now()
			}
			pc.mu.Unlock()
			if redraw {
				m.triggerInvalidate()
			}
		})
		m.triggerInvalidate()
	})
	offDLDone := pg.OnDownloadDone(func(done *mygo.Download) {
		pc.mu.Lock()
		for _, d := range pc.downloads {
			if !d.Done && d.Path == done.Path {
				d.Done = true
				d.ctl = nil
				if done.Err != nil {
					if errors.Is(done.Err, mygo.ErrDownloadCanceled) {
						d.Err = "Canceled"
					} else {
						d.Err = done.Err.Error()
					}
				} else if fi, err := os.Stat(d.Path); err == nil {
					// A quick download can end before reporting any progress.
					d.Received, d.Total = fi.Size(), fi.Size()
				}
				break
			}
		}
		pc.mu.Unlock()
		m.triggerInvalidate()
	})
	return []func(){offMenu, offWillDL, offDLDone}
}

// openPage opens url in a new page of the Browser tab showing mp.
func (m *Manager) openPage(mp *managedPage, rawURL string) bool {
	m.mu.Lock()
	hooks := m.hooks
	m.mu.Unlock()
	return hooks.OpenPage != nil && hooks.OpenPage(mp.pageID, rawURL)
}

func (m *Manager) askExternalApp(mp *managedPage, rawURL string) {
	pc := &mp.chrome
	pc.mu.Lock()
	pc.addPromptLocked(pendingPrompt{Prompt: browserpane.Prompt{Kind: browserpane.PromptExternalApp, URL: rawURL}},
		func(q *pendingPrompt) bool { return q.URL == rawURL })
	pc.mu.Unlock()
	m.triggerInvalidate()
}

func (m *Manager) extendContextMenu(mp *managedPage, pg *mygo.Page, e *mygo.ContextMenuEvent) {
	if e.Menu == nil {
		return
	}
	m.mu.Lock()
	hooks := m.hooks
	m.mu.Unlock()
	var items []*mygo.MenuItem
	addOpen := func(label, raw string) {
		if safe, ok := browserpane.SafeBrowserURL(raw); ok && safe != "about:blank" {
			items = append(items, &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) {
				if !m.openPage(mp, safe) {
					_ = pg.LoadURL(safe)
				}
			}})
		}
	}
	if e.LinkURL != "" {
		addOpen("Open Link in New Page", e.LinkURL)
		if safe, ok := browserpane.SafeBrowserURL(e.LinkURL); ok && hooks.OpenExternal != nil && safe != "about:blank" {
			items = append(items, &mygo.MenuItem{Label: "Open Link in System Browser", Click: func(*mygo.MenuItem, *mygo.Window) {
				hooks.OpenExternal(safe)
			}})
		}
		link := e.LinkURL
		items = append(items, &mygo.MenuItem{Label: "Copy Link Address", Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.Clipboard.WriteText(link)
		}})
	}
	if e.ImageURL != "" {
		if len(items) > 0 {
			items = append(items, mygo.Separator())
		}
		addOpen("Open Image in New Page", e.ImageURL)
		img := e.ImageURL
		items = append(items, &mygo.MenuItem{Label: "Copy Image Address", Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.Clipboard.WriteText(img)
		}})
	}
	if e.LinkURL == "" && e.ImageURL == "" && e.SelectionText == "" && !e.Editable {
		items = append(items,
			&mygo.MenuItem{Label: "Back", Disabled: !pg.CanGoBack(), Click: func(*mygo.MenuItem, *mygo.Window) { pg.GoBack() }},
			&mygo.MenuItem{Label: "Forward", Disabled: !pg.CanGoForward(), Click: func(*mygo.MenuItem, *mygo.Window) { pg.GoForward() }},
			&mygo.MenuItem{Label: "Reload", Click: func(*mygo.MenuItem, *mygo.Window) { m.reload(mp, pg) }},
		)
	}
	items = append(items, mygo.Separator(), &mygo.MenuItem{Label: "Inspect", Click: func(*mygo.MenuItem, *mygo.Window) {
		pg.OpenDevTools()
	}})
	// The page's own items (copy, paste, spelling) come first.
	if len(e.Menu.Items()) > 0 {
		e.Menu.Append(mygo.Separator())
	}
	e.Menu.Append(items...)
}

func (m *Manager) reload(mp *managedPage, pg *mygo.Page) {
	mp.clearLoadError()
	pg.Reload()
	m.triggerInvalidate()
}

// clearLoadError forgets the last load's failure as another load starts or
// one succeeds. LoadURL starts a load without OnWillNavigate.
func (mp *managedPage) clearLoadError() {
	mp.chrome.mu.Lock()
	mp.chrome.loadErr = nil
	mp.chrome.mu.Unlock()
}

// live reports what a desktop page shows. Main thread.
func (m *Manager) live(key string) (browserpane.Live, bool) {
	m.mu.Lock()
	mp := m.resolvePageLocked(key)
	m.mu.Unlock()
	if mp == nil || mp.wv == nil || mp.wv.IsDestroyed() {
		return browserpane.Live{}, false
	}
	pg := mp.wv.Page()
	if pg == nil {
		return browserpane.Live{}, false
	}
	mp.mu.Lock()
	l := browserpane.Live{URL: mp.url, Title: mp.title}
	mp.mu.Unlock()
	l.Loading = pg.IsLoading()
	l.CanGoBack = pg.CanGoBack()
	l.CanGoForward = pg.CanGoForward()
	l.Zoom = pg.ZoomFactor()
	pc := &mp.chrome
	pc.mu.Lock()
	if pc.loadErr != nil && !l.Loading {
		f := *pc.loadErr
		l.LoadError = &f
	}
	l.Find = pc.find
	if len(pc.prompts) > 0 {
		p := pc.prompts[0].Prompt
		l.Prompt = &p
	}
	if len(pc.downloads) > 0 {
		l.Downloads = make([]browserpane.Download, len(pc.downloads))
		for i, d := range pc.downloads {
			l.Downloads[i] = d.Download
		}
	}
	pc.mu.Unlock()
	return l, true
}

// command acts on a desktop page. Main thread.
func (m *Manager) command(key string, cmd browserpane.Command) {
	m.mu.Lock()
	mp := m.resolvePageLocked(key)
	m.mu.Unlock()
	if mp == nil || mp.wv == nil || mp.wv.IsDestroyed() {
		return
	}
	pg := mp.wv.Page()
	if pg == nil {
		return
	}
	pc := &mp.chrome
	switch cmd.Kind {
	case browserpane.CmdBack:
		pg.GoBack()
	case browserpane.CmdForward:
		pg.GoForward()
	case browserpane.CmdReload:
		m.reload(mp, pg)
	case browserpane.CmdStop:
		pg.Stop()
	case browserpane.CmdZoomIn, browserpane.CmdZoomOut:
		pg.SetZoomFactor(browserpane.NextZoom(pg.ZoomFactor(), cmd.Kind == browserpane.CmdZoomOut))
	case browserpane.CmdZoomReset:
		pg.SetZoomFactor(1)
	case browserpane.CmdDevTools:
		pg.ToggleDevTools()
	case browserpane.CmdFind:
		pc.mu.Lock()
		pc.findSeq++
		seq := pc.findSeq
		pc.mu.Unlock()
		text, opts := cmd.Text, mygo.FindOptions{FindNext: cmd.Next, Backward: cmd.Backward}
		// Finding runs a script in the page, whose answer the main thread delivers.
		go func() {
			res, err := pg.FindInPage(text, opts)
			pc.mu.Lock()
			if seq == pc.findSeq {
				if err != nil {
					res = mygo.FindResult{}
				}
				pc.find = browserpane.FindResult{Matches: res.Matches, Active: res.Active}
			}
			pc.mu.Unlock()
			m.triggerInvalidate()
		}()
	case browserpane.CmdFocusPage:
		mp.wv.Focus()
	case browserpane.CmdStopFind:
		pc.mu.Lock()
		pc.findSeq++
		pc.find = browserpane.FindResult{}
		pc.mu.Unlock()
		pg.StopFindInPage()
	case browserpane.CmdCancelDownload, browserpane.CmdDismissDownload, browserpane.CmdShowDownload:
		pc.mu.Lock()
		var target *pageDownload
		for _, d := range pc.downloads {
			if d.ID == cmd.Download {
				target = d
				break
			}
		}
		if target != nil && cmd.Kind == browserpane.CmdDismissDownload && target.Done {
			pc.downloads = slices.DeleteFunc(pc.downloads, func(d *pageDownload) bool { return d == target })
		}
		var ctl *mygo.DownloadControl
		var path string
		if target != nil {
			ctl, path = target.ctl, target.Path
		}
		pc.mu.Unlock()
		switch {
		case target == nil:
		case cmd.Kind == browserpane.CmdCancelDownload && ctl != nil:
			ctl.Cancel()
		case cmd.Kind == browserpane.CmdShowDownload && path != "":
			mygo.Shell.ShowItemInFolder(path)
		}
	}
	m.triggerInvalidate()
}

// answer settles a desktop page's question. Main thread.
func (m *Manager) answer(key string, ans browserpane.PromptAnswer) {
	m.mu.Lock()
	mp := m.resolvePageLocked(key)
	m.mu.Unlock()
	if mp == nil || mp.wv == nil || mp.wv.IsDestroyed() {
		return
	}
	pg := mp.wv.Page()
	if pg == nil {
		return
	}
	pc := &mp.chrome
	pc.mu.Lock()
	i := slices.IndexFunc(pc.prompts, func(p *pendingPrompt) bool { return p.ID == ans.ID })
	if i < 0 {
		pc.mu.Unlock()
		return
	}
	p := pc.prompts[i]
	pc.prompts = slices.Delete(pc.prompts, i, i+1)
	retry := false
	switch p.Kind {
	case browserpane.PromptAuth:
		if ans.Allow {
			if pc.credentials == nil {
				pc.credentials = make(map[string]mygo.AuthResponse)
			}
			pc.credentials[authKey(p.Host, p.Realm, p.Proxy)] = mygo.AuthResponse{Username: ans.Username, Password: ans.Password}
			retry = true
		}
	case browserpane.PromptPermission:
		if pc.permissions == nil {
			pc.permissions = make(map[string]bool)
		}
		for _, perm := range p.Permissions {
			pc.permissions[p.Origin+"\x00"+perm] = ans.Allow
		}
		retry = ans.Allow
	case browserpane.PromptCertificate:
		if ans.Allow {
			if pc.certs == nil {
				pc.certs = make(map[string]bool)
			}
			pc.certs[p.certKey] = true
			retry = true
		}
	}
	pc.mu.Unlock()
	switch {
	case p.Kind == browserpane.PromptExternalApp && ans.Allow && externalAppURL(p.URL):
		target := p.URL
		go func() { _ = mygo.Shell.OpenExternal(target) }()
	case retry:
		if p.Kind == browserpane.PromptCertificate && p.URL != "" {
			mp.clearLoadError()
			_ = pg.LoadURL(p.URL)
		} else {
			m.reload(mp, pg)
		}
	}
	m.triggerInvalidate()
}

// setHooks gives the desktop's handlers for what a page opens elsewhere.
func (m *Manager) setHooks(h shell.BrowserHooks) {
	m.mu.Lock()
	m.hooks = h
	m.mu.Unlock()
}
