package shell

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/linkguard"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// serverPort is a port on a paired server's loopback.
type serverPort struct {
	host string // what the server dials: localhost, 127.0.0.1 or ::1
	port int
}

// parseLoopbackURL reports the loopback port an http(s) URL names: localhost
// and its subdomains, 127.0.0.1, ::1, and the wildcard binds a dev server
// prints (0.0.0.0, ::). On a paired server, that is the server's own port.
func parseLoopbackURL(raw string) (*url.URL, serverPort, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil {
		return nil, serverPort{}, false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, serverPort{}, false
	}
	var dial string
	switch h := strings.TrimSuffix(strings.ToLower(u.Hostname()), "."); {
	case h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "0.0.0.0" || h == "::":
		dial = "localhost"
	case h == "127.0.0.1":
		dial = "127.0.0.1"
	case h == "::1":
		dial = "::1"
	default:
		return nil, serverPort{}, false
	}
	port := 80
	if scheme == "https" {
		port = 443
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return nil, serverPort{}, false
		}
		port = n
	}
	return u, serverPort{host: dial, port: port}, true
}

// forwardedURL points u at this computer's end of a forward.
func forwardedURL(u *url.URL, localPort int) string {
	v := *u
	v.Host = net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort))
	return v.String()
}

// unforwardedURL points a URL at this computer's end of a forward back at
// the server port behind it, given remote, which names that port.
func unforwardedURL(raw string, remote func(localPort int) (string, int, bool)) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() != "127.0.0.1" {
		return raw
	}
	localPort, err := strconv.Atoi(u.Port())
	if err != nil {
		return raw
	}
	host, port, ok := remote(localPort)
	if !ok {
		return raw
	}
	v := *u
	v.Host = net.JoinHostPort(host, strconv.Itoa(port))
	if s := strings.ToLower(u.Scheme); (s == "http" && port == 80) || (s == "https" && port == 443) {
		v.Host = host
		if strings.Contains(host, ":") {
			v.Host = "[" + host + "]"
		}
	}
	return v.String()
}

// displayBrowserURL is the URL a Browser tab's page shows as the user knows
// it: on a paired server, its localhost rather than this computer's forward.
func (a *App) displayBrowserURL(raw string) string {
	cl := a.Client()
	if cl == nil || cl.Loopback == nil {
		return raw
	}
	return unforwardedURL(raw, cl.Loopback.Remote)
}

// serverLoopback reports whether rawURL names a loopback port of the paired
// server the desktop is viewing, which this computer reaches only through a
// forward. It is false for this computer's own runtime.
func (a *App) serverLoopback(rawURL string) (*orcarpc.LoopbackForwards, *url.URL, serverPort, bool) {
	cl := a.Client()
	if cl == nil || cl.Loopback == nil {
		return nil, nil, serverPort{}, false
	}
	u, target, ok := parseLoopbackURL(rawURL)
	if !ok {
		return nil, nil, serverPort{}, false
	}
	return cl.Loopback, u, target, true
}

// OpenAgentURL opens an http(s) link from an agent's terminal or chat. A
// paired server's localhost opens in a GOrca Browser tab forwarded to that
// server, as Orca does, since this computer's browser would reach its own
// localhost instead. Other links open in the system browser.
func (a *App) OpenAgentURL(worktreeID, rawURL string) {
	fwds, _, target, ok := a.serverLoopback(rawURL)
	if !ok {
		a.openSystemURL(rawURL)
		return
	}
	// A click is the gesture that retries a forward that failed before.
	fwds.Retry(target.host, target.port)
	fwds.Ensure(target.host, target.port, a.InvalidateViews)
	if worktreeID == "" {
		worktreeID = a.Store.Snapshot().ActiveWorktreeID
	}
	a.openURLInBrowserTab(worktreeID, rawURL)
}

func (a *App) openSystemURL(rawURL string) {
	if a.OpenSafeURL != nil {
		a.OpenSafeURL(rawURL)
	}
}

// OpenExternalURL opens a Browser tab's page in the system browser, through
// a forward when the page is on a paired server's localhost.
func (a *App) OpenExternalURL(rawURL string) {
	fwds, u, target, ok := a.serverLoopback(rawURL)
	if !ok {
		a.openSystemURL(rawURL)
		return
	}
	fwds.Retry(target.host, target.port)
	a.openForwardedURL(fwds, u, target, a.openSystemURL)
}

func (a *App) openForwardedURL(fwds *orcarpc.LoopbackForwards, u *url.URL, target serverPort, open func(string)) {
	fw := fwds.Ensure(target.host, target.port, a.InvalidateViews)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		localPort, err := fw.Wait(ctx)
		if err != nil {
			a.PostToast("Couldn't forward port " + strconv.Itoa(target.port) + ": " + err.Error())
			return
		}
		a.postUI(func() { open(forwardedURL(u, localPort)) })
	}()
}

// openURLInBrowserTab focuses worktreeID's Browser tab already showing
// rawURL, or opens one in the focused pane.
func (a *App) openURLInBrowserTab(worktreeID, rawURL string) {
	if worktreeID == "" {
		a.PostToast("Open or select a workspace first")
		return
	}
	a.Layout.Lock()
	found := false
	for _, pane := range a.Layout.AllWorkspacePanes() {
		for i, t := range pane.Tabs {
			if t.Kind == splittree.TabBrowser && t.WorktreeID == worktreeID && t.DocFilePath == "" && t.URL == rawURL {
				pane.ActiveTab = i
				a.Layout.FocusedPaneID = pane.PaneID
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	a.Layout.Unlock()
	if !found {
		a.createBrowserTabAsync("", worktreeID, rawURL)
		return
	}
	a.layoutChanged()
}

// openChatLink opens a link in an agent chat's Markdown: web links as
// OpenAgentURL does, file paths and file:// URLs resolved by the chat's host,
// and in a bot's or a group's chat item:<number> on machineID, the chat's own.
func (a *App) openChatLink(machineID, worktreeID, link string) {
	if isBotWorkLink(link) {
		if b := a.botOfWorkspace(machineID, worktreeID); b != nil {
			a.openBotSettings(machineID, b.ID, false)
		}
		return
	}
	if strings.HasPrefix(strings.TrimSpace(link), "#") {
		return
	}
	if number, ok := orcarpc.ItemLinkNumber(link); ok {
		if home, ok := a.itemHomeOf(machineID, worktreeID); ok {
			a.openItemLink(home, number)
		}
		return
	}
	linkguard.Open(link, linkguard.Callbacks{
		OpenSafeURL:  func(u string) { a.OpenAgentURL(worktreeID, u) },
		OpenFilePath: func(p string) { a.openFileLink(machineID, worktreeID, "", chatLinkPath(link, p)) },
		OnRejectedLink: func(_, reason string) {
			a.PostToast("Blocked chat link: " + reason)
		},
	})
}

// browserViewURL maps a Browser tab's URL to the one its WebView loads: a
// paired server's localhost becomes this computer's end of its forward. ok is
// false while the forward is pending or failed; fw then tells which.
func (a *App) browserViewURL(rawURL string) (viewURL string, fw *orcarpc.LoopbackForward, target serverPort, ok bool) {
	fwds, u, target, remote := a.serverLoopback(rawURL)
	if !remote {
		return rawURL, nil, serverPort{}, true
	}
	fw = fwds.Ensure(target.host, target.port, a.InvalidateViews)
	localPort, err, ready := fw.State()
	if !ready || err != nil {
		return "", fw, target, false
	}
	return forwardedURL(u, localPort), fw, target, true
}

// renderBrowserWebView shows a Browser tab's page, or the forward it waits on,
// and follows rawURL. It reports false when it has no page to show.
func (a *App) renderBrowserWebView(key string, rawURL func() string, p theme.Palette) bool {
	if a.BrowserManager == nil || a.BrowserManager.Render == nil {
		return false
	}
	// forward is what a page waits on; the zero value is a page that can load.
	type forward struct {
		port, err string
	}
	last := ""
	view := func() string {
		a.rev.Track()
		if viewURL, _, _, ok := a.browserViewURL(rawURL()); ok {
			last = viewURL
		}
		return last
	}
	waits := rx.Derive(func() forward {
		_, fw, target, ok := a.browserViewURL(rawURL())
		if ok {
			return forward{}
		}
		out := forward{port: strconv.Itoa(target.port)}
		if _, err, ready := fw.State(); ready {
			out.err = err.Error()
		}
		return out
	}, &a.rev)
	shown := true
	ui.DynamicOn(waits.Get, func(fw forward) {
		switch {
		case fw.port == "":
			shown = a.BrowserManager.Render(key, view)
		case fw.err != "":
			uikit.EmptyState(icons.Globe, "Couldn't forward port "+fw.port+" from the server", fw.err, "Retry", p, func() {
				if fwds, _, t, remote := a.serverLoopback(rawURL()); remote {
					fwds.Retry(t.host, t.port)
					a.touch()
				}
			})
		default:
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Background(p.BgPanel)).Children(func() {
				ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
					uikit.Spinner(14, p.TextMuted)
					ui.Text("Forwarding port "+fw.port+" from the server…").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted))
				})
			})
		}
	})
	return shown
}

// routeBrowserNavigation loads a link to a paired server's localhost that a
// page follows through that port's forward, once it is open; the page would
// otherwise reach this computer's own localhost. A link to a forward
// already open (the page's own origin) is left to the page.
func (a *App) routeBrowserNavigation(key, rawURL string) bool {
	fwds, u, target, ok := a.serverLoopback(rawURL)
	if !ok {
		return false
	}
	if u.Hostname() == "127.0.0.1" {
		if p, err := strconv.Atoi(u.Port()); err == nil {
			if _, _, known := fwds.Remote(p); known {
				return false
			}
		}
	}
	a.openForwardedURL(fwds, u, target, func(viewURL string) {
		if a.BrowserManager != nil && a.BrowserManager.Navigate != nil {
			a.BrowserManager.Navigate(key, viewURL)
		}
	})
	return true
}

// navigateBrowser loads rawURL in a Browser tab's WebView. A forward still
// pending loads later, once renderBrowserWebView has its port.
func (a *App) navigateBrowser(key, rawURL string) {
	if a.BrowserManager == nil || a.BrowserManager.Navigate == nil {
		return
	}
	if viewURL, _, _, ok := a.browserViewURL(rawURL); ok {
		a.BrowserManager.Navigate(key, viewURL)
	}
}
