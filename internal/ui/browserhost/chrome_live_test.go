//go:build !mygo_nowebview

package browserhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestDesktopBrowserChromeLive drives a real WebView through the desktop
// Browser tab's controls: following the page, history, find, zoom, sign-in,
// load failures and downloads.
func TestDesktopBrowserChromeLive(t *testing.T) {
	if os.Getenv("GORCA_RUN_WEBVIEW_SPIKE") != "1" {
		t.Skip("set GORCA_RUN_WEBVIEW_SPIKE=1 to run the live native WebView browser test")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "GORCA_WEBVIEW_CHROME_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("WEBVIEW_CHROME_OK")) {
		t.Fatalf("live browser chrome subprocess failed (err=%v):\n%s", err, out)
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}

func runBrowserChromeOnMainThread() error {
	mux := http.NewServeMux()
	page := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, "<!doctype html><html><body>"+body+"</body></html>")
	}
	mux.HandleFunc("/a", func(w http.ResponseWriter, _ *http.Request) {
		page(w, `<title>Page A</title><a id="same" href="/c">same</a> <a id="pop" target="_blank" href="/b">pop</a><p>needle and needle</p>`)
	})
	mux.HandleFunc("/c", func(w http.ResponseWriter, _ *http.Request) { page(w, `<title>Page C</title>`) })
	mux.HandleFunc("/secret", func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); ok && u == "gorca" && p == "s3cret" {
			page(w, `<title>Secret OK</title>`)
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="gorca-test"`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	payload := bytes.Repeat([]byte("gorca"), 13000)
	mux.HandleFunc("/file", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="gorca-live-test.bin"`)
		_, _ = w.Write(payload)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var (
		winMu   sync.Mutex
		win     *mygo.Window
		rev     rx.Rev
		paneURL = ui.NewSignal(srv.URL + "/a")
		popups  []string
		testErr error
		mgr     *Manager
		pageKey = "chrome-page"
	)
	setURL := func(u string) {
		winMu.Lock()
		w := win
		winMu.Unlock()
		if w != nil {
			w.Update(func() { paneURL.Set(u) })
		}
	}
	mgr = NewManager(func() *mygo.Window {
		winMu.Lock()
		defer winMu.Unlock()
		return win
	}, func() {
		winMu.Lock()
		w := win
		winMu.Unlock()
		if w != nil {
			w.Update(rev.Touch)
		}
	})
	adapter := mgr.Adapter()
	adapter.SetHooks(shell.BrowserHooks{OpenPage: func(key, u string) bool {
		popups = append(popups, u)
		return true
	}})
	// onMain runs fn on the main thread and waits for it.
	onMain := func(fn func()) {
		done := make(chan struct{})
		winMu.Lock()
		w := win
		winMu.Unlock()
		w.Update(func() { fn(); close(done) })
		<-done
	}
	live := func() (l browserpane.Live) {
		onMain(func() { l, _ = adapter.Live(pageKey) })
		return l
	}
	waitFor := func(what string, d time.Duration, ok func(browserpane.Live) bool) (browserpane.Live, error) {
		deadline := time.Now().Add(d)
		var l browserpane.Live
		for time.Now().Before(deadline) {
			if l = live(); ok(l) {
				return l, nil
			}
			time.Sleep(50 * time.Millisecond)
		}
		if l.LoadError != nil {
			return l, fmt.Errorf("%s: last %+v (failure %+v)", what, l, *l.LoadError)
		}
		return l, fmt.Errorf("%s: last %+v", what, l)
	}

	mygo.App.WhenReady(func() {
		w := mygo.NewWindow(mygo.WindowOptions{
			Title: "GOrca Browser Chrome Live", Width: 900, Height: 640, UseContentSize: true, Panel: true,
			Content: ui.View(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					adapter.Render(pageKey, func() string { rev.Track(); return paneURL.Get() })
				})
			}),
		})
		winMu.Lock()
		win = w
		winMu.Unlock()

		go func() {
			defer func() {
				mgr.Shutdown()
				w.Destroy()
				mygo.App.Quit()
			}()
			fail := func(err error) { testErr = err }

			if _, err := waitFor("page A loads with its title", 10*time.Second, func(l browserpane.Live) bool {
				return strings.HasSuffix(l.URL, "/a") && l.Title == "Page A" && !l.Loading
			}); err != nil {
				fail(err)
				return
			}
			var pg *mygo.Page
			onMain(func() { pg = mgr.resolvePageLocked(pageKey).wv.Page() })
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			// The page follows its own link; the pane, still asking for /a, does not pull it back.
			if _, err := pg.EvalContext(ctx, `document.getElementById("same").click()`); err != nil {
				fail(err)
				return
			}
			if _, err := waitFor("the page follows its link", 5*time.Second, func(l browserpane.Live) bool {
				return strings.HasSuffix(l.URL, "/c") && l.CanGoBack && !l.Loading
			}); err != nil {
				fail(err)
				return
			}
			time.Sleep(500 * time.Millisecond)
			if l := live(); !strings.HasSuffix(l.URL, "/c") {
				fail(fmt.Errorf("the pane pulled the page back to %s", l.URL))
				return
			}
			onMain(func() { adapter.Command(pageKey, browserpane.Command{Kind: browserpane.CmdBack}) })
			if _, err := waitFor("back returns to /a", 5*time.Second, func(l browserpane.Live) bool {
				return strings.HasSuffix(l.URL, "/a") && l.CanGoForward && !l.Loading
			}); err != nil {
				fail(err)
				return
			}

			onMain(func() { adapter.Command(pageKey, browserpane.Command{Kind: browserpane.CmdFind, Text: "needle"}) })
			found, err := waitFor("find counts matches", 5*time.Second, func(l browserpane.Live) bool { return l.Find.Matches == 2 })
			if err != nil {
				fail(err)
				return
			}
			onMain(func() { adapter.Command(pageKey, browserpane.Command{Kind: browserpane.CmdZoomIn}) })
			zoomed, err := waitFor("zoom in", 3*time.Second, func(l browserpane.Live) bool { return l.Zoom > 1.05 && l.Zoom < 1.15 })
			if err != nil {
				fail(err)
				return
			}
			onMain(func() { adapter.Command(pageKey, browserpane.Command{Kind: browserpane.CmdZoomReset}) })

			// A pop-up opens as a page of the tab (WebView2 counts script run by the
			// app as the user's), never a window of its own, and the opener stays.
			if _, err := pg.EvalContext(ctx, `window.open("/b")`); err != nil {
				fail(err)
				return
			}
			time.Sleep(700 * time.Millisecond)
			var popped []string
			onMain(func() { popped = append(popped, popups...) })
			if l := live(); !strings.HasSuffix(l.URL, "/a") || len(popped) != 1 || popped[0] != srv.URL+"/b" {
				fail(fmt.Errorf("pop-up: opener at %s, pages opened %v", l.URL, popped))
				return
			}

			setURL(srv.URL + "/secret")
			asked, err := waitFor("sign-in prompt", 8*time.Second, func(l browserpane.Live) bool {
				return l.Prompt != nil && l.Prompt.Kind == browserpane.PromptAuth && l.Prompt.Realm == "gorca-test"
			})
			if err != nil {
				fail(err)
				return
			}
			onMain(func() {
				adapter.Answer(pageKey, browserpane.PromptAnswer{ID: asked.Prompt.ID, Allow: true, Username: "gorca", Password: "s3cret"})
			})
			if _, err := waitFor("signed in", 8*time.Second, func(l browserpane.Live) bool {
				return l.Title == "Secret OK" && l.Prompt == nil && l.LoadError == nil && !l.Loading
			}); err != nil {
				fail(err)
				return
			}

			if l := live(); l.Find.Matches != 0 {
				fail(fmt.Errorf("find results outlived their page: %+v", l.Find))
				return
			}
			closed, lErr := net.Listen("tcp4", "127.0.0.1:0")
			if lErr != nil {
				fail(lErr)
				return
			}
			deadURL := "http://" + closed.Addr().String() + "/"
			_ = closed.Close()
			setURL(deadURL)
			failed, err := waitFor("load failure", 10*time.Second, func(l browserpane.Live) bool {
				return l.LoadError != nil && !strings.Contains(l.LoadError.Description, "COREWEBVIEW2")
			})
			if err != nil {
				fail(err)
				return
			}

			setURL(srv.URL + "/file")
			dl, err := waitFor("download", 10*time.Second, func(l browserpane.Live) bool {
				return len(l.Downloads) == 1 && l.Downloads[0].Done
			})
			if err != nil {
				fail(err)
				return
			}
			d := dl.Downloads[0]
			got, rErr := os.ReadFile(d.Path)
			_ = os.Remove(d.Path)
			if d.Err != "" || rErr != nil || !bytes.Equal(got, payload) || d.Received != int64(len(payload)) {
				fail(fmt.Errorf("download %+v: read %d bytes, %v", d, len(got), errors.Join(rErr)))
				return
			}
			fmt.Printf("CHROME_METRICS find=%d/%d zoom=%.2f failure=%q download=%s(%d)\n",
				found.Find.Active, found.Find.Matches, zoomed.Zoom, failed.LoadError.Description, d.Name, d.Received)
		}()
	})
	if err := mygo.App.Run(); err != nil {
		return err
	}
	return testErr
}
