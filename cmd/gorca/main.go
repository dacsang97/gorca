package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/icons"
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
	if err := orcad.EnsurePrivateDir(gorcaDataDir); err != nil {
		log.Fatalf("gorca: initialize app data: %v", err)
	}
	goProfile := strings.TrimSpace(os.Getenv("GORCA_GO_ORCAD_PROFILE"))
	remoteID := strings.TrimSpace(os.Getenv("GORCA_REMOTE_ENVIRONMENT"))
	isPackaged := mygo.App.IsPackaged()
	devProfile, _ := orcad.DevRuntimeProfile()
	// MyGo dev also runs inside a bundle. Naspeed, not the bundle, owns this daemon.
	nsDev := mygo.IsDev() && (os.Getenv("GORCA_NS_DEV") == "1" ||
		(goProfile != "" && devProfile != "" && filepath.Clean(goProfile) == filepath.Clean(devProfile)))
	goCompanion := ""
	if isPackaged && !nsDev {
		goCompanion, err = findGoCompanionBundle()
		if err != nil {
			log.Fatalf("gorca: %v", err)
		}
	}
	explicitDevProfile := goProfile != ""
	if goProfile == "" {
		goProfile = filepath.Join(gorcaDataDir, "orcad-profile")
	}
	if explicitDevProfile {
		gorcaDataDir = filepath.Join(gorcaDataDir, "go-candidate-ui")
		if err := orcad.EnsurePrivateDir(gorcaDataDir); err != nil {
			log.Fatalf("gorca: initialize Go candidate UI data: %v", err)
		}
	}
	if remoteID != "" {
		digest := sha256.Sum256([]byte(remoteID))
		gorcaDataDir = filepath.Join(gorcaDataDir, "remote", hex.EncodeToString(digest[:16]))
		if err := orcad.EnsurePrivateDir(gorcaDataDir); err != nil {
			log.Fatalf("gorca: initialize saved server UI data: %v", err)
		}
	}

	var resDirs []string
	if rdir, err := mygo.App.Path(mygo.PathResources); err == nil && rdir != "" {
		resDirs = append(resDirs, rdir)
	}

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
		UserDataDir:           goProfile,
		AttachOnly:            nsDev || remoteID != "" || (explicitDevProfile && !isPackaged && goCompanion == "" && os.Getenv("GORCA_ORCAD_BIN") == ""),
		GoCompanion:           goCompanion,
		RequireSignedManifest: isPackaged,
		ResourceDirs:          resDirs,
		BindMode:              orcad.BindModeAuto, // Tailscale-first (--bind <tailscale-ip> --refuse-public), fallback 127.0.0.1
		Probe: func(ctx context.Context, meta *orcad.RuntimeMetadata) error {
			lc, err := orcarpc.NewLocalClientFromMetadata(meta)
			if err != nil {
				return os.ErrNotExist
			}
			var st orcarpc.StatusResult
			if err := lc.Call(ctx, "status.get", map[string]any{}, &st); err != nil {
				return err
			}
			if goProfile != "" && (st.AppVersion != orcad.GoCandidateVersion || st.RuntimeID != meta.RuntimeID || st.PID != meta.PID) {
				return errors.New("orcad: candidate runtime identity did not match its metadata")
			}
			return nil
		},
		Logger: log.Printf,
	})

	layoutPath := filepath.Join(gorcaDataDir, "gorca-layout.json")
	app := shell.NewApp(store, sup, layoutPath)
	app.Invalidate = invalidate
	store.SetInvalidate(app.InvalidateViews)
	openExternalHTTP := func(rawURL string) {
		if browserpane.IsSafeExternalURL(rawURL) {
			_ = mygo.Shell.OpenExternal(rawURL)
		}
	}
	app.OpenSafeURL = openExternalHTTP
	app.SetBrowserAdapter(buildBrowserAdapter(func() *mygo.Window {
		winMu.Lock()
		defer winMu.Unlock()
		return win
	}))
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
		OnOpenSafeURL:  openExternalHTTP,
		OnOpenFilePath: app.OpenTerminalFileLink,
		OnTitleChanged: app.UpdateTerminalTitle,
		OnToast:        app.PostToast,
		OnInvalidate:   invalidate,
	})
	app.SetTerminalAdapter(shell.TerminalAdapter{
		Render: func(c *ui.Context, handle string, pal theme.Palette, onRetry, onNewTerm func(), onAction func(string), takeFocus func() bool) {
			sess, _, errMsg := termMgr.Status(handle)
			terminalpane.RenderWithStatus(c, sess, errMsg, pal, onRetry, onNewTerm, onAction, takeFocus)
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
	app.OnSwitchRemote = func(targetRemoteID string) {
		go func() {
			swCtx, swCancel := context.WithTimeout(rootCtx, 30*time.Second)
			defer swCancel()
			nextClient, nextStatus, swErr := connectRuntime(swCtx, sup, goProfile, targetRemoteID, orcarpc.ConnectOptions{
				CredentialDir: gorcaDataDir,
				Logger:        log.Printf,
			})
			if swErr != nil {
				app.PostToast("Remote server connection failed: " + swErr.Error())
				return
			}
			if prev := app.Client(); prev != nil {
				_ = prev.Close()
			}
			app.SetSettingsRemote(strings.TrimPrefix(targetRemoteID, "id:"))
			termMgr.SetClient(nextClient)
			app.SetClient(nextClient)
			nextStatus.Connected = true
			store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: nextStatus})
			if targetRemoteID == "" {
				app.PostToast("Connected to Local Host")
			} else {
				app.PostToast("Connected to Remote Server (" + nextStatus.BindHost + ")")
			}
		}()
	}

	mygo.App.WhenReady(func() {
		mygo.Theme.SetSource(mygo.ThemeDark)
		titleStyle := mygo.TitleBarDefault
		if runtime.GOOS == "darwin" {
			titleStyle = mygo.TitleBarHiddenInset
		}
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:         "GOrca",
			Width:         1440,
			Height:        900,
			StateKey:      "main",
			TitleBarStyle: titleStyle,
			Content:       ui.View(app.View),
		})
		w.OnClosed(app.CloseSettingsWindow)
		if runtime.GOOS != "darwin" && len(icons.BrandLogoPNG) > 0 {
			_ = w.SetIcon(icons.BrandLogoPNG)
		}
		winMu.Lock()
		win = w
		winMu.Unlock()

		// Launch or attach to zero-Electron orcad off the main UI goroutine (< 500 ms UI cold start).
		go func() {
			bootCtx, cancel := context.WithTimeout(rootCtx, 5*time.Minute)
			defer cancel()

			var initialConnectDone sync.Once
			booted := false
			client, status, err := connectRuntime(bootCtx, sup, goProfile, remoteID, orcarpc.ConnectOptions{
				CredentialDir: gorcaDataDir,
				OnConnected: func() {
					rt := store.Snapshot().Runtime
					rt.Connected = true
					rt.LastError = ""
					if remoteID == "" && goProfile != "" {
						if m, mErr := orcad.ReadRuntimeMetadata(goProfile); mErr == nil && m != nil {
							rt.PID = m.PID
							rt.RuntimeID = m.RuntimeID
						}
					}
					store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: rt})
					if booted {
						go app.RefreshInitialData(rootCtx)
					}
					initialConnectDone.Do(func() { booted = true })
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
				log.Printf("gorca: runtime connection failed: %v", err)
				status.LastError = err.Error()
				store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: status})
				app.PostToast("Runtime connection failed: " + err.Error())
				return
			}

			termMgr.SetClient(client)
			app.SetClient(client)
			status.Connected = true
			store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: status})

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
