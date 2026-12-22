//go:build !mygo_nowebview

package browserhost

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestMain(m *testing.M) {
	if os.Getenv("GORCA_WEBVIEW_CHROME_CHILD") == "1" {
		if err := runBrowserChromeOnMainThread(); err != nil {
			fmt.Fprintf(os.Stderr, "WEBVIEW_CHROME_FAIL: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stdout, "WEBVIEW_CHROME_OK")
		os.Exit(0)
	}
	if os.Getenv("GORCA_WEBVIEW_SPIKE_CHILD") == "1" {
		if err := runEmbeddedWebViewSpikeOnMainThread(); err != nil {
			fmt.Fprintf(os.Stderr, "WEBVIEW_SPIKE_FAIL: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stdout, "WEBVIEW_SPIKE_OK")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestEmbeddedWebViewInactivePaneCaptureAndInputSpike(t *testing.T) {
	if os.Getenv("GORCA_RUN_WEBVIEW_SPIKE") != "1" {
		t.Skip("set GORCA_RUN_WEBVIEW_SPIKE=1 to run live native mygo.WebView inactive-pane spike")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = append(os.Environ(), "GORCA_WEBVIEW_SPIKE_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("WEBVIEW_SPIKE_OK")) {
		t.Fatalf("live embedded WebView spike subprocess failed (err=%v):\n%s", err, string(out))
	}
	t.Logf("live embedded WebView spike output:\n%s", strings.TrimSpace(string(out)))
}

func runEmbeddedWebViewSpikeOnMainThread() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/page1", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html>
<html>
<head><title>SpikeInitial</title></head>
<body style="margin:0;padding:0;background:#e11d48;height:2400px;font-family:sans-serif;">
  <div style="padding:20px;">
    <input id="q" type="text" style="position:absolute;left:40px;top:40px;width:180px;height:36px;" />
    <button id="btn" style="position:absolute;left:40px;top:110px;width:120px;height:40px;"
      onclick="document.title='Clicked:' + document.getElementById('q').value">Submit</button>
  </div>
</body>
</html>`)
	})
	mux.HandleFunc("/page2", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html>
<html><head><title>SpikeSecond</title></head>
<body style="margin:0;background:#10b981;height:1200px;"><h1>Page 2</h1></body></html>`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var (
		winMu   sync.Mutex
		win     *mygo.Window
		rev     rx.Rev
		mgr     *Manager
		testErr error
	)

	invalidate := func() {
		winMu.Lock()
		w := win
		winMu.Unlock()
		if w != nil {
			w.Update(rev.Touch)
		}
	}
	mgr = NewManager(func() *mygo.Window {
		winMu.Lock()
		defer winMu.Unlock()
		return win
	}, invalidate)

	mygo.App.WhenReady(func() {
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:          "GOrca BrowserHost Spike",
			Width:          800,
			Height:         600,
			UseContentSize: true,
			Panel:          true,
			Content: ui.View(func() {
				mgr.RenderBackground(func() map[string]bool { rev.Track(); return nil })
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(15, 23, 42))).Children(func() {
					ui.Text("Active Desktop Terminal Tab Covering Background WebView")
				})
			}),
		})
		winMu.Lock()
		win = w
		winMu.Unlock()

		go func() {
			defer func() {
				mgr.Shutdown()
				winMu.Lock()
				cur := win
				winMu.Unlock()
				if cur != nil {
					cur.Destroy()
				}
				mygo.App.Quit()
			}()

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			rep := mgr.ExecuteCommand(ctx, orcarpc.BrowserHostCommand{
				CommandID:      "cmd-1",
				Kind:           "ensurePage",
				PageID:         "spike-page-1",
				WorktreeID:     "wt-spike",
				URL:            srv.URL + "/page1",
				ViewportWidth:  640,
				ViewportHeight: 480,
			})
			if !rep.OK || rep.Page == nil {
				testErr = fmt.Errorf("ensurePage failed: %+v", rep)
				return
			}

			var (
				jpgBytes []byte
				meta     orcarpc.BrowserScreencastFrameMeta
				st       orcarpc.BrowserHostPageState
				capErr   error
				gotRed   bool
			)
			deadline := time.Now().Add(6 * time.Second)
			for time.Now().Before(deadline) {
				invalidate()
				time.Sleep(80 * time.Millisecond)
				jpgBytes, meta, st, capErr = mgr.CaptureOnce(ctx, "spike-page-1", "jpeg", 80, 640, 480)
				if capErr == nil && len(jpgBytes) > 0 {
					if img, dErr := jpeg.Decode(bytes.NewReader(jpgBytes)); dErr == nil {
						r, g, b, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
						r8, g8, b8 := r>>8, g>>8, b>>8
						if r8 > 160 && g8 < 90 && b8 < 130 {
							gotRed = true
							break
						}
					}
				}
			}
			if !gotRed {
				testErr = fmt.Errorf("inactive background WebView did not capture red /page1 surface (capErr=%v, meta=%+v, st=%+v)", capErr, meta, st)
				return
			}
			if meta.DeviceWidth != 640 || meta.DeviceHeight != 480 || meta.ImageWidth <= 0 || meta.ImageHeight <= 0 {
				testErr = fmt.Errorf("unexpected viewport/image dimensions: %+v", meta)
				return
			}

			if r := mgr.ExecuteCommand(ctx, orcarpc.BrowserHostCommand{
				CommandID: "cmd-focus",
				Kind:      "mouseClick",
				PageID:    "spike-page-1",
				X:         90,
				Y:         55,
				Button:    "left",
			}); !r.OK {
				testErr = fmt.Errorf("mouseClick input focus failed: %+v", r)
				return
			}
			if r := mgr.ExecuteCommand(ctx, orcarpc.BrowserHostCommand{
				CommandID: "cmd-type",
				Kind:      "keyboardInsertText",
				PageID:    "spike-page-1",
				Text:      "hello-gorca",
			}); !r.OK {
				testErr = fmt.Errorf("keyboardInsertText failed: %+v", r)
				return
			}
			if r := mgr.ExecuteCommand(ctx, orcarpc.BrowserHostCommand{
				CommandID: "cmd-submit",
				Kind:      "mouseClick",
				PageID:    "spike-page-1",
				X:         168,
				Y:         130,
				Radius:    14,
				Button:    "left",
			}); !r.OK {
				testErr = fmt.Errorf("mouseClick submit with radius failed: %+v", r)
				return
			}
			wheelRep := mgr.ExecuteCommand(ctx, orcarpc.BrowserHostCommand{
				CommandID: "cmd-wheel",
				Kind:      "mouseWheel",
				PageID:    "spike-page-1",
				X:         200,
				Y:         200,
				DeltaY:    360,
			})
			if !wheelRep.OK || !wheelRep.Positioned {
				testErr = fmt.Errorf("mouseWheel failed or missing positioned=true: %+v", wheelRep)
				return
			}

			_, meta2, st2, err := mgr.CaptureOnce(ctx, "spike-page-1", "jpeg", 80, 640, 480)
			if err != nil {
				testErr = fmt.Errorf("CaptureOnce after input failed: %v", err)
				return
			}
			if st2.Title != "Clicked:hello-gorca" {
				testErr = fmt.Errorf("DOM title after input/click = %q, want %q", st2.Title, "Clicked:hello-gorca")
				return
			}
			if meta2.ScrollOffsetY < 300 {
				testErr = fmt.Errorf("scrollOffsetY after wheel = %v, want >= 300", meta2.ScrollOffsetY)
				return
			}

			if r := mgr.ExecuteCommand(ctx, orcarpc.BrowserHostCommand{
				CommandID: "cmd-goto2",
				Kind:      "goto",
				PageID:    "spike-page-1",
				URL:       srv.URL + "/page2",
			}); !r.OK {
				testErr = fmt.Errorf("goto /page2 failed: %+v", r)
				return
			}
			deadline = time.Now().Add(4 * time.Second)
			for time.Now().Before(deadline) {
				_, _, stCheck, _ := mgr.CaptureOnce(ctx, "spike-page-1", "jpeg", 75, 640, 480)
				if strings.HasSuffix(stCheck.URL, "/page2") && stCheck.CanGoBack {
					break
				}
				time.Sleep(60 * time.Millisecond)
			}
			if r := mgr.ExecuteCommand(ctx, orcarpc.BrowserHostCommand{
				CommandID: "cmd-back",
				Kind:      "back",
				PageID:    "spike-page-1",
			}); !r.OK {
				testErr = fmt.Errorf("back failed: %+v", r)
				return
			}
			deadline = time.Now().Add(4 * time.Second)
			backOK := false
			for time.Now().Before(deadline) {
				_, _, stCheck, _ := mgr.CaptureOnce(ctx, "spike-page-1", "jpeg", 75, 640, 480)
				if strings.HasSuffix(stCheck.URL, "/page1") && stCheck.CanGoForward {
					backOK = true
					break
				}
				time.Sleep(60 * time.Millisecond)
			}
			if !backOK {
				testErr = fmt.Errorf("back did not return to /page1 with canGoForward=true")
				return
			}
			if r := mgr.ExecuteCommand(ctx, orcarpc.BrowserHostCommand{
				CommandID: "cmd-bad-file",
				Kind:      "goto",
				PageID:    "spike-page-1",
				URL:       "file:///etc/hosts",
			}); r.OK {
				testErr = fmt.Errorf("goto file:///etc/hosts unexpectedly succeeded")
				return
			}

			if r := mgr.ExecuteCommand(ctx, orcarpc.BrowserHostCommand{
				CommandID: "cmd-close",
				Kind:      "closePage",
				PageID:    "spike-page-1",
			}); !r.OK {
				testErr = fmt.Errorf("closePage failed: %+v", r)
				return
			}
			if _, _, _, cErr := mgr.CaptureOnce(ctx, "spike-page-1", "jpeg", 75, 640, 480); cErr == nil {
				testErr = fmt.Errorf("CaptureOnce unexpectedly succeeded after closePage")
				return
			}
			fmt.Printf("SPIKE_METRICS jpeg_bytes=%d img=%dx%d dev=%dx%d scrollY=%.0f title=%q\n",
				len(jpgBytes), meta.ImageWidth, meta.ImageHeight, meta.DeviceWidth, meta.DeviceHeight, meta2.ScrollOffsetY, st2.Title)
		}()
	})

	if err := mygo.App.Run(); err != nil {
		return err
	}
	return testErr
}
