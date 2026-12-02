package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/dacsang97/gorca/internal/ui/terminalpane"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	if err := enforcePackagedGhosttyGuard(); err != nil {
		log.Fatalf("gorca: security check failed: %v", err)
	}
	// Single-instance lock prevents dual-Gorca layout and orcad startup races.
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	var (
		winMu sync.Mutex
		win   *mygo.Window
	)

	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		winMu.Lock()
		w := win
		winMu.Unlock()
		if w != nil {
			w.Show()
			w.Focus()
		}
	})

	gorcaDataDir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil || gorcaDataDir == "" {
		home, _ := os.UserHomeDir()
		gorcaDataDir = filepath.Join(home, ".gorca")
	}
	_ = orcad.EnsurePrivateDir(gorcaDataDir)

	orcadCacheDir := filepath.Join(gorcaDataDir, "orcad-cache")
	releaseTag := orcad.EffectiveReleaseTag("")
	var resDirs []string
	if rdir, err := mygo.App.Path(mygo.PathResources); err == nil && rdir != "" {
		resDirs = append(resDirs, rdir)
	}
	resDirs = append(resDirs, orcad.CachedPlatformDir(orcadCacheDir, releaseTag, runtime.GOOS, runtime.GOARCH))

	invalidate := func() {
		winMu.Lock()
		w := win
		winMu.Unlock()
		if w != nil {
			w.Invalidate()
		}
	}

	store := state.NewStore(invalidate)
	sup := orcad.NewSupervisor(orcad.SupervisorOptions{
		ResourceDirs:     resDirs,
		BindMode:         orcad.BindModeAuto, // Tailscale-first (--bind <tailscale-ip> --refuse-public), fallback 127.0.0.1
		AutoDownload:     true,
		DownloadCacheDir: orcadCacheDir,
		ReleaseRepo:      orcad.DefaultReleaseRepo,
		ReleaseTag:       releaseTag,
		Probe: func(ctx context.Context, meta *orcad.RuntimeMetadata) error {
			tr, ok := meta.FindTransport("unix", "named-pipe")
			if !ok {
				return os.ErrNotExist
			}
			lc := orcarpc.NewLocalClient(tr.Endpoint, meta.AuthToken)
			var st orcarpc.StatusResult
			return lc.Call(ctx, "status.get", map[string]any{}, &st)
		},
		Logger: log.Printf,
	})

	layoutPath := filepath.Join(gorcaDataDir, "gorca-layout.json")
	app := shell.NewApp(store, sup, layoutPath)
	app.Invalidate = invalidate
	app.CopyText = func(text string) {
		mygo.Clipboard.WriteText(text)
	}
	app.BrowseFolder = func() (string, error) {
		winMu.Lock()
		w := win
		winMu.Unlock()
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            w,
			Title:             "Open Project Folder",
			ButtonLabel:       "Open Project",
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 {
			return "", err
		}
		return paths[0], nil
	}

	termMgr := terminalpane.NewManager(nil, terminalpane.ManagerCallbacks{
		OnAppShortcut:  app.HandleAppShortcut,
		OnOpenSafeURL:  func(safeURL string) { _ = mygo.Shell.OpenExternal(safeURL) },
		OnOpenFilePath: app.OpenTerminalFileLink,
		OnTitleChanged: app.UpdateTerminalTitle,
		OnToast:        app.PostToast,
	})
	app.SetTerminalAdapter(shell.TerminalAdapter{
		Render: func(c *ui.Context, handle string, pal theme.Palette, onRetry, onNewTerm func()) {
			sess, _, errMsg := termMgr.Status(handle)
			terminalpane.RenderWithStatus(c, sess, errMsg, pal, onRetry, onNewTerm)
		},
		Status: func(handle string) (bool, bool, string) {
			sess, attaching, errMsg := termMgr.Status(handle)
			return sess != nil && sess.Term != nil, attaching, errMsg
		},
		Attach: func(ctx context.Context, handle, worktreeID string) {
			termMgr.EnsureAttachedAsync(ctx, handle, worktreeID, func(err error) {
				if err != nil {
					log.Printf("gorca: attach terminal %s failed: %v", handle, err)
					app.PostToast("Attach terminal failed: " + err.Error())
				}
				invalidate()
			})
		},
		Detach: func(handle string) {
			termMgr.Detach(handle)
		},
		ClearErr: func(handle string) {
			termMgr.ClearError(handle)
		},
	})

	rootCtx, rootCancel := context.WithCancel(context.Background())

	mygo.App.WhenReady(func() {
		mygo.Theme.SetSource(mygo.ThemeDark)
		titleStyle := mygo.TitleBarDefault
		if runtime.GOOS == "darwin" {
			titleStyle = mygo.TitleBarHiddenInset
		}
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:         "Gorca",
			Width:         1440,
			Height:        900,
			StateKey:      "main",
			TitleBarStyle: titleStyle,
			Content:       ui.View(app.View),
		})
		winMu.Lock()
		win = w
		winMu.Unlock()

		// Launch or attach to zero-Electron orcad off the main UI goroutine (< 500 ms UI cold start).
		go func() {
			bootCtx, cancel := context.WithTimeout(rootCtx, 5*time.Minute)
			defer cancel()

			info, err := sup.Start(bootCtx)
			if err != nil {
				log.Printf("gorca: orcad startup failed: %v", err)
				store.Enqueue(state.Event{
					Kind: state.EventRuntimeStatus,
					Runtime: state.RuntimeStatus{
						Connected: false,
						LastError: err.Error(),
					},
				})
				app.PostToast("orcad startup error: " + err.Error())
				return
			}

			client, err := orcarpc.Connect(bootCtx, orcarpc.ConnectOptions{
				RuntimeInfo:   info,
				CredentialDir: gorcaDataDir,
				OnConnected: func() {
					rt := store.Snapshot().Runtime
					rt.Connected = true
					store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: rt})
				},
				OnDisconnected: func(derr error) {
					rt := store.Snapshot().Runtime
					rt.Connected = false
					if derr != nil {
						rt.LastError = derr.Error()
					}
					store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: rt})
				},
				Logger: log.Printf,
			})
			if err != nil {
				log.Printf("gorca: orcarpc connect failed: %v", err)
				store.Enqueue(state.Event{
					Kind: state.EventRuntimeStatus,
					Runtime: state.RuntimeStatus{
						Connected:   false,
						Owned:       info.Owned,
						PID:         info.PID,
						UserDataDir: info.UserDataDir,
						BindHost:    info.BindHost,
						LastError:   err.Error(),
					},
				})
				app.PostToast("RPC connect failed: " + err.Error())
				return
			}

			termMgr.SetClient(client)
			app.SetClient(client)
			store.Enqueue(state.Event{
				Kind: state.EventRuntimeStatus,
				Runtime: state.RuntimeStatus{
					Connected:   true,
					Owned:       info.Owned,
					Bundled:     info.Bundled,
					PID:         info.PID,
					RuntimeID:   info.Metadata.RuntimeID,
					UserDataDir: info.UserDataDir,
					BindHost:    info.BindHost,
					BindMode:    string(info.BindMode),
				},
			})

			// Stream runtime.clientEvents into store
			if evCh, err := client.SubscribeClientEvents(rootCtx); err == nil {
				go func() {
					for raw := range evCh {
						app.HandleClientEvent(raw)
					}
				}()
			}
			// Stream orchestration worker dock updates
			if dockCh, err := client.OrchestrationWorkerDockSubscribe(rootCtx, "default"); err == nil {
				go func() {
					for range dockCh {
						go app.RefreshInitialData(rootCtx)
					}
				}()
			}
			// Stream session.tabs updates so tabs & split panels stay synced with Orca
			if tabCh, err := client.SessionTabsSubscribeAll(rootCtx); err == nil && tabCh != nil {
				go func() {
					for raw := range tabCh {
						app.HandleSessionTabsEvent(raw)
					}
				}()
			}
		}()
	})

	mygo.App.OnWillQuit(func(_ *mygo.QuitEvent) {
		rootCancel()
		termMgr.CloseAll()
		if cl := app.Client(); cl != nil {
			_ = cl.Close()
		}
		_ = sup.Stop()
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatalf("gorca: %v", err)
	}
}
