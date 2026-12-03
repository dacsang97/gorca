//go:build !mygo_nowebview

package main

import (
	"sync"

	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func buildBrowserAdapter(getWindow func() *mygo.Window) shell.BrowserAdapter {
	var (
		mu       sync.Mutex
		views    = make(map[string]*mygo.WebView)
		lastURLs = make(map[string]string)
	)
	return shell.BrowserAdapter{
		Render: func(c *ui.Context, key, targetURL string) bool {
			safeURL, ok := browserpane.SafeBrowserURL(targetURL)
			if key == "" || !ok {
				return false
			}
			win := getWindow()
			if win == nil {
				return false
			}
			mu.Lock()
			wv := views[key]
			prevURL := lastURLs[key]
			mu.Unlock()

			if wv == nil || wv.IsDestroyed() {
				created, err := win.NewWebView(mygo.WebViewOptions{URL: safeURL})
				if err != nil || created == nil {
					return false
				}
				mu.Lock()
				views[key] = created
				lastURLs[key] = safeURL
				wv = created
				mu.Unlock()
			} else if prevURL != safeURL {
				mu.Lock()
				lastURLs[key] = safeURL
				mu.Unlock()
				if pg := wv.Page(); pg != nil {
					_ = pg.LoadURL(safeURL)
				}
			}
			ui.WebView(c, wv).Grow(1)
			return true
		},
		Navigate: func(key, targetURL string) {
			safeURL, ok := browserpane.SafeBrowserURL(targetURL)
			if !ok {
				return
			}
			mu.Lock()
			wv := views[key]
			lastURLs[key] = safeURL
			mu.Unlock()
			if wv != nil && !wv.IsDestroyed() {
				if pg := wv.Page(); pg != nil {
					_ = pg.LoadURL(safeURL)
				}
			}
		},
		Close: func(key string) {
			mu.Lock()
			wv := views[key]
			delete(views, key)
			delete(lastURLs, key)
			mu.Unlock()
			if wv != nil && !wv.IsDestroyed() {
				wv.Destroy()
			}
		},
		CloseAll: func() {
			mu.Lock()
			toDestroy := make([]*mygo.WebView, 0, len(views))
			for k, wv := range views {
				toDestroy = append(toDestroy, wv)
				delete(views, k)
			}
			clear(lastURLs)
			mu.Unlock()
			for _, wv := range toDestroy {
				if wv != nil && !wv.IsDestroyed() {
					wv.Destroy()
				}
			}
		},
	}
}
