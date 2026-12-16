package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/macosperm"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcahelpers"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/browserhost"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/terminalpane"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	updaternative "github.com/egoist/mygo/plugins/updater/native"
	"github.com/egoist/mygo/ui"
)

// desktopUpdateCheckInterval is how often the running app checks for a new
// desktop release. The updater's default of a day meant a window left open
// only checked once, soon after launch, and missed releases that shipped
// later that day, so the update notice rarely appeared.
const desktopUpdateCheckInterval = time.Hour

func main() {
	// Fast-path macOS TCC permission probe / floating drag-to-grant guide.
	if len(os.Args) == 3 && os.Args[1] == "--permission-probe" {
		switch os.Args[2] {
		case "accessibility":
			if macosperm.Preflight(macosperm.StepAccessibility) {
				os.Exit(0)
			}
		case "screen-recording":
			if macosperm.Preflight(macosperm.StepScreenRecording) {
				os.Exit(0)
			}
		}
		os.Exit(1)
	}
	if len(os.Args) == 3 && os.Args[1] == "--permission-guide" {
		os.Exit(macosperm.RunGuide(os.Args[2], 0))
	}

	orcad.RaiseNofileLimit()
	if err := enforcePackagedGhosttyGuard(); err != nil {
		log.Fatalf("gorca: security check failed: %v", err)
	}
	// Single-instance lock prevents dual-Gorca layout and orcad startup races.
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	mygo.Use(updaternative.New(updater.Options{Interval: desktopUpdateCheckInterval}))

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
	var packagedImage string
	var manager *orcahelpers.Manager
	var resolveHelpers func(context.Context) (orcad.NativeOrcadBundle, error)
	if isPackaged && !nsDev {
		bundle, err := findGoCompanionBundle()
		if err != nil {
			log.Fatalf("gorca: %v", err)
		}
		goCompanion, packagedImage = bundle.OrcadBinary, bundle.RuntimeImageSHA256
	}
	if isPackaged || nsDev {
		manager, err = orcahelpers.New()
		if err != nil {
			log.Fatalf("gorca: locate helper store: %v", err)
		}
	}
	if manager != nil && !nsDev {
		resolveHelpers = func(ctx context.Context) (orcad.NativeOrcadBundle, error) {
			var set orcahelpers.Set
			var err error
			if generation, _ := ctx.Value(helperRestartGenerationKey{}).(string); generation != "" {
				set, err = manager.Current()
				if err == nil && helperGeneration(set) != generation {
					err = errors.New("active helper generation changed during restart")
				}
			} else {
				set, err = manager.Ensure(ctx)
			}
			if err != nil {
				return orcad.NativeOrcadBundle{}, err
			}
			return orcad.NativeOrcadBundle{PtyHostBinary: set.PtyHost, WatcherBinary: set.Sidecar, WebClientRoot: set.WebRoot, HelperGeneration: helperGeneration(set)}, nil
		}
	}
	explicitDevProfile := goProfile != ""
	if goProfile == "" {
		goProfile = filepath.Join(gorcaDataDir, "orcad-profile")
	}
	// Keep this window's log beside Orcad's so `orca debug` can read both.
	log.SetOutput(io.MultiWriter(orcad.NewProfileLog(goProfile, orcad.DesktopLogFile), os.Stderr))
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
	desktopBinary, _ := os.Executable()
	if real, err := filepath.EvalSymlinks(desktopBinary); err == nil {
		desktopBinary = real
	}
	sup := orcad.NewSupervisor(orcad.SupervisorOptions{
		UserDataDir:           goProfile,
		DesktopBinary:         desktopBinary,
		AttachOnly:            nsDev || (explicitDevProfile && !isPackaged && goCompanion == "" && os.Getenv("GORCA_ORCAD_BIN") == ""),
		GoCompanion:           goCompanion,
		RequireSignedManifest: isPackaged,
		ResourceDirs:          resDirs,
		ResolveHelpers:        resolveHelpers,
		BindMode:              orcad.BindModeAuto, // Tailscale-first (--bind <tailscale-ip> --refuse-public), fallback 127.0.0.1
		Probe: func(ctx context.Context, meta *orcad.RuntimeMetadata) error {
			lc, err := orcarpc.NewLocalClientFromMetadata(meta)
			if err != nil {
				return os.ErrNotExist
			}
			defer lc.Close()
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
	var cache runtimeCache
	app.Invalidate = invalidate
	app.ListRemoteServers = func(ctx context.Context) ([]orcarpc.SavedRemoteSummary, error) {
		root, err := resolveRemoteCatalogRoot(goProfile)
		if err != nil {
			return nil, err
		}
		catalog, err := orcarpc.ReadSavedRemoteCatalog(root)
		if err != nil {
			return nil, err
		}
		return catalog.Summaries(), nil
	}
	app.LoadMachineCatalog = func(ctx context.Context, id string) (sidebar.MachineCatalog, error) {
		var cl *orcarpc.Client
		var err error
		if id == "" {
			root := goProfile
			if root == "" {
				root, err = orcad.ResolveUserDataDir()
			}
			if err == nil {
				var local *orcarpc.LocalClient
				local, err = orcarpc.ConnectLocal(ctx, root)
				if err == nil {
					defer local.Close()
					cl = &orcarpc.Client{Local: local}
				}
			}
		} else {
			cl, _, err = connectSavedRemote(ctx, sup, goProfile, id, orcarpc.ConnectOptions{}, nil)
		}
		if err != nil {
			return sidebar.MachineCatalog{}, err
		}
		defer cl.Close()
		return shell.ReadMachineCatalog(ctx, cl, id)
	}
	app.ConnectMachine = func(ctx context.Context, id string) (*orcarpc.Client, error) {
		var cl *orcarpc.Client
		var err error
		if id == "" {
			cl, _, err = connectRuntime(ctx, sup, goProfile, "", orcarpc.ConnectOptions{CredentialDir: gorcaDataDir, Logger: log.Printf}, nil)
		} else {
			cl, _, err = connectSavedRemote(ctx, sup, goProfile, id, orcarpc.ConnectOptions{}, nil)
		}
		return cl, err
	}
	app.AddRemoteServer = func(ctx context.Context, link string) error {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		root, err := resolveRemoteCatalogRoot(goProfile)
		if err != nil {
			return err
		}
		endpoint, err := orcarpc.RemoteAccessLinkEndpoint(link)
		if err != nil {
			return err
		}
		opts := orcarpc.ConnectOptions{
			RemoteHTTPClient: orcarpc.TailnetHTTPClient(endpoint, root, func(ctx context.Context) (*orcad.RuntimeMetadata, error) {
				info, err := sup.Start(ctx)
				if err != nil {
					return nil, err
				}
				return info.Metadata, nil
			}),
		}
		_, err = orcarpc.AddRemoteAccessLink(ctx, root, link, opts)
		return err
	}
	app.SharedRemoteCatalog = goProfile == ""
	app.RemoveRemoteServer = func(id string) error {
		root, err := resolveRemoteCatalogRoot(goProfile)
		if err != nil {
			return err
		}
		if err := orcarpc.RemoveSavedRemote(root, id); err != nil {
			return err
		}
		cache.drop(id, nil)
		return nil
	}
	app.LocalMachineAccess = func(ctx context.Context, revokeID string) ([]orcarpc.SanitizedPairedDevice, error) {
		info, err := sup.Start(ctx)
		if err != nil {
			return nil, err
		}
		owner, err := orcarpc.NewLocalClientFromMetadata(info.Metadata)
		if err != nil {
			return nil, err
		}
		defer owner.Close()
		if revokeID != "" {
			if err := owner.Call(ctx, "pairing.revokeDevice", map[string]string{"deviceId": revokeID}, nil); err != nil {
				return nil, err
			}
		}
		return owner.ListPairedDevices(ctx)
	}
	app.CreateRemoteLink = func(ctx context.Context, address, reach string, rotate bool) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		info, err := sup.Start(ctx)
		if err != nil {
			return "", err
		}
		if reach == "lan" {
			address, err = localLANAddress()
			if err != nil {
				return "", err
			}
		}
		owner, err := orcarpc.NewLocalClientFromMetadata(info.Metadata)
		if err != nil {
			return "", err
		}
		grant := true
		offer, err := owner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
			Scope: "runtime", Reach: "network", Address: address, RequireTailnet: reach == "tailnet",
			GrantDesktopControl: &grant, Rotate: &rotate,
		})
		if err != nil {
			return "", err
		}
		if !offer.Available || offer.PairingURL == "" {
			return "", fmt.Errorf("runtime pairing unavailable (%s): %s", offer.Reason, offer.Guidance)
		}
		return offer.PairingURL, nil
	}
	store.SetInvalidate(app.InvalidateViews)
	openExternalHTTP := func(rawURL string) {
		if browserpane.IsSafeExternalURL(rawURL) {
			_ = mygo.Shell.OpenExternal(rawURL)
		}
	}
	app.OpenSafeURL = openExternalHTTP
	browserMgr := browserhost.NewManager(func() *mygo.Window {
		winMu.Lock()
		defer winMu.Unlock()
		return win
	}, invalidate)
	app.SetBrowserAdapter(browserMgr.Adapter())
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
		OnOpenURL:      app.OpenAgentURL,
		OnOpenFilePath: app.OpenTerminalFileLink,
		OnTitleChanged: app.UpdateTerminalTitle,
		OnToast:        app.PostToast,
		OnInvalidate:   invalidate,
	})
	cache.forget = termMgr.ForgetClient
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
		DetachAll: func() {
			termMgr.DetachAll()
		},
		SetVisibleHandles: func(visible map[string]bool) {
			termMgr.SetVisibleHandles(visible)
		},
		ClearErr: func(handle string) {
			termMgr.ClearError(handle)
		},
		SetFontSize: termMgr.SetFontSize,
	})
	app.PreferencesPath = filepath.Join(gorcaDataDir, "gorca-preferences.json")
	app.LoadAppPreferences()

	rootCtx, rootCancel := context.WithCancel(context.Background())
	go app.WatchAgents(rootCtx)
	// WS subscriptions live for the transport, not a visit. Drain events
	// while parked without applying them or resubscribing on each return.
	subscribeRuntime := func(r *desktopRuntime) {
		ctx, stop := context.WithCancel(rootCtx)
		r.stopEvents = stop
		active := func() bool {
			owner := r.owner.Load()
			return owner != nil && app.Client() == owner
		}
		go func() {
			if evCh, err := r.client.SubscribeClientEvents(ctx); err == nil {
				go func() {
					for raw := range evCh {
						if active() {
							app.HandleClientEvent(raw)
						}
					}
				}()
			}
			if dockCh, err := r.client.OrchestrationWorkerDockSubscribe(ctx, "default"); err == nil {
				go func() {
					for range dockCh {
						if active() {
							go app.RefreshInitialData(rootCtx)
						}
					}
				}()
			}
			if tabCh, err := r.client.SessionTabsSubscribeAll(ctx); err == nil && tabCh != nil {
				for raw := range tabCh {
					if active() {
						app.HandleSessionTabsEvent(raw)
					}
				}
			}
		}()
	}
	var helpers *desktopHelpers
	var helperAction func(string)
	if manager != nil {
		helpers = &desktopHelpers{manager: manager, profile: goProfile, image: packagedImage, app: app, status: settings.HelperStatus{Managed: true}}
		helperAction = func(action string) {
			helpers.run(rootCtx, action, func(ctx context.Context) error {
				if !sup.CanRestart() {
					return nil // The development daemon applies the set on its next restart.
				}
				// previous is the open workspace's client when it is this
				// computer's; another machine's workspace keeps its own
				// connection and only this computer's runtime restarts.
				previous := app.Client()
				localOpen := previous != nil && previous.Local != nil && store.Snapshot().Runtime.BindMode != "paired"
				if !localOpen {
					previous = nil
				}
				hostChanged := func() bool {
					if localOpen {
						return app.Client() != previous
					}
					cl := app.Client()
					return cl != nil && cl.Local != nil
				}
				candidate, err := manager.Preflight(ctx, "")
				if err != nil {
					return fmt.Errorf("validate staged helpers: %w", err)
				}
				old, err := liveHelperRuntime(goProfile)
				if err != nil {
					return err
				}
				bundle, err := orcad.VerifyPackagedOrcad(filepath.Dir(goCompanion))
				if err != nil {
					return fmt.Errorf("validate packaged runtime before restart: %w", err)
				}
				helpers.image = bundle.RuntimeImageSHA256
				helpersChanged := old != nil && !runtimeUsesHelpers(old, candidate)
				// Restarting the terminal host stops Orcad, retires its host
				// with the terminals on it, and starts both on this build.
				retireHost := action == "restart-terminal-host" && old != nil
				shouldStop := helpersChanged || runtimeImagePending(old, helpers.image) || retireHost
				if old != nil && !shouldStop && (previous != nil || !localOpen) {
					return nil
				}
				fallback := candidate
				canRollbackImage := false
				canRollbackHelpers := false
				if shouldStop {
					if err := sup.StagePackagedRuntimeImage(); err != nil {
						return fmt.Errorf("stage packaged runtime before restart: %w", err)
					}
					if err := sup.VerifyRuntimeImage(helpers.image); err != nil {
						return fmt.Errorf("validate staged runtime before restart: %w", err)
					}
					if old.RuntimeImageSHA256 != "" {
						if vErr := sup.VerifyRuntimeImage(old.RuntimeImageSHA256); vErr == nil {
							canRollbackImage = true
						} else {
							log.Printf("gorca: previous runtime image unavailable for rollback (proceeding with upgrade): %v", vErr)
						}
					}
					if old.HelperGeneration != "" {
						if helpersChanged {
							if fb, pErr := manager.Preflight(ctx, old.HelperGeneration); pErr == nil && runtimeUsesHelpers(old, fb) {
								fallback = fb
								canRollbackHelpers = true
							} else {
								log.Printf("gorca: previous helper generation %q unavailable for rollback (proceeding with upgrade)", old.HelperGeneration)
							}
						} else {
							canRollbackHelpers = true
						}
					}
					if hostChanged() {
						return errors.New("active host changed before restarting Orcad")
					}
					accepted := false
					if previous != nil {
						// Do not let socket-recovery traffic launch an untracked
						// candidate while this restart owns the startup attempt.
						previous.Local.SetEnsureRuntime(nil)
						defer func() {
							if !accepted && app.Client() == previous && orcad.IsSameLiveProcess(old.PID, old.StartedAt) {
								previous.Local.SetEnsureRuntime(func(ctx context.Context) (*orcad.RuntimeMetadata, error) {
									info, err := sup.Start(ctx)
									if err != nil {
										return nil, err
									}
									return info.Metadata, nil
								})
							}
						}()
					}
					isForce := action == "force-restart" || retireHost
					if err := requestRuntimeUpdateRestart(ctx, old, isForce); err != nil {
						if !isForce {
							return err
						}
						log.Printf("gorca: force-restart RPC failed (%v); falling back to supervisor shutdown", err)
						if shutErr := sup.ShutdownRuntime(ctx); shutErr != nil {
							return fmt.Errorf("force stop Orcad: %w", shutErr)
						}
					}
					accepted = true
					cache.drop("", nil)
					if previous != nil {
						_ = previous.Close()
					}
					if err := awaitRuntimeUpdateExit(ctx, old); err != nil {
						if !isForce {
							return err
						}
						log.Printf("gorca: force-restart exit wait timed out; retiring via supervisor")
						if shutErr := sup.ShutdownRuntime(ctx); shutErr != nil {
							return shutErr
						}
					}
				}
				var retireErr error
				if retireHost {
					if _, err := ptyhost.ForceRetireHost(ctx, filepath.Join(goProfile, "native-pty")); err != nil {
						// Orcad still starts and keeps the older host; the notice stays.
						retireErr = fmt.Errorf("retire terminal host: %w", err)
					}
				}
				expectedImage := helpers.image
				if old != nil && !shouldStop && old.RuntimeImageSHA256 == "" {
					expectedImage = "" // Connecting to an already-running legacy Orcad is harmless.
				}
				startCandidate := sup.Start
				if shouldStop {
					startCandidate = func(ctx context.Context) (*orcad.RuntimeInfo, error) {
						return sup.StartRuntimeImage(ctx, expectedImage)
					}
				}
				client, status, err := connectHelperRuntime(ctx, startCandidate, candidate, expectedImage, gorcaDataDir, log.Printf)
				var updateErr error
				if client != nil {
					updateErr, err = err, nil
				}
				if err != nil && shouldStop && status.PID == 0 && !errors.Is(err, orcad.ErrRuntimeExitUnconfirmed) {
					live, metaErr := liveHelperRuntime(goProfile)
					switch {
					case metaErr != nil:
						err = errors.Join(err, fmt.Errorf("cannot verify profile for helper rollback: %w", metaErr))
					case live != nil:
						err = errors.Join(err, errors.New("another Orcad is running; refusing helper rollback"))
					default:
						var restoreErr error
						if helpersChanged && canRollbackHelpers {
							fallback, restoreErr = manager.Restore(helperGeneration(candidate), old.HelperGeneration)
						}
						if restoreErr != nil {
							err = errors.Join(err, fmt.Errorf("restore previous helpers: %w", restoreErr))
							break
						}
						start := sup.Start
						rollbackImage := ""
						if canRollbackImage && old.RuntimeImageSHA256 != "" {
							rollbackImage = old.RuntimeImageSHA256
							start = func(ctx context.Context) (*orcad.RuntimeInfo, error) {
								return sup.StartRuntimeImage(ctx, rollbackImage)
							}
						}
						startErr := err
						client, status, err = connectHelperRuntime(rootCtx, start, fallback, rollbackImage, gorcaDataDir, log.Printf)
						switch {
						case client != nil && err != nil:
							updateErr = errors.Join(startErr, err)
							err = nil
						case err != nil:
							err = errors.Join(startErr, fmt.Errorf("restart with previous runtime components: %w", err))
						case old.RuntimeImageSHA256 != "":
							updateErr = fmt.Errorf("updated Orcad did not start; restored the previous runtime image and helpers: %w", startErr)
						default:
							updateErr = fmt.Errorf("updated Orcad did not start; restored the previous helpers (previous runtime image was unknown): %w", startErr)
						}
					}
				}
				if err != nil {
					if !localOpen || hostChanged() {
						return err
					}
					status.LastError = err.Error()
					store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: status})
					return err
				}
				if !localOpen {
					// Started and checked; the open workspace is another
					// machine's, so it keeps its connection.
					_ = client.Close()
					app.RefreshMachineCatalogs()
					return updateErr
				}
				if hostChanged() {
					_ = client.Close()
					return errors.New("active host changed while restarting Orcad")
				}
				if previous != nil && !shouldStop {
					_ = previous.Close()
				}
				termMgr.RebindClient(client)
				app.SetClient(client)
				status.Connected = true
				store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: status})
				restarted := &desktopRuntime{client: client}
				restarted.owner.Store(client)
				subscribeRuntime(restarted)
				return errors.Join(retireErr, updateErr)
			})
		}
	}
	// Requests originate on the UI thread. Only the latest successfully
	// validated destination may take ownership of the workbench.
	var current *desktopRuntime
	openRuntime := func(ctx context.Context, id string) (*desktopRuntime, error) {
		r := &desktopRuntime{machineID: strings.TrimPrefix(id, "id:")}
		connectionChanged := func(connected bool, err error) {
			if !connected {
				cache.disconnected(r)
			}
			cl := r.owner.Load()
			if cl == nil {
				return
			}
			mygo.RunOnMain(func() {
				if app.Client() != cl {
					return
				}
				rt := store.Drain().Runtime
				rt.Connected, rt.LastError = connected, ""
				if err != nil {
					rt.LastError = err.Error()
				}
				store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: rt})
				if connected {
					go app.RefreshInitialData(rootCtx)
				}
			})
		}
		opts := orcarpc.ConnectOptions{
			CredentialDir: gorcaDataDir, Logger: log.Printf,
			OnConnected:    func() { connectionChanged(true, nil) },
			OnDisconnected: func(err error) { connectionChanged(false, err) },
		}
		var err error
		r.client, r.status, err = connectRuntime(ctx, sup, goProfile, id, opts, &r.binding)
		return r, err
	}
	type machineSwitch struct {
		request shell.MachineActivation
		cancel  context.CancelFunc
	}
	var pending *machineSwitch
	app.OnCancelMachineSwitch = func() {
		if pending != nil {
			pending.cancel()
			pending = nil
			app.SetMachineSwitchPending("", false)
		}
	}
	app.OnActivateMachine = func(request shell.MachineActivation) {
		targetID, spaceID, project := request.MachineID, request.SpaceID, request.Project
		if pending != nil {
			// More clicks in the same destination only change the final tab.
			if pending.request.Agent != nil && request.Agent != nil && pending.request.MachineID == targetID && pending.request.SpaceID == spaceID {
				pending.request = request
				return
			}
			pending.cancel()
		}
		swCtx, cancel := context.WithTimeout(rootCtx, 30*time.Second)
		switching := &machineSwitch{request: request, cancel: cancel}
		pending = switching
		app.SetMachineSwitchPending(targetID, true)
		go func() {
			next := cache.take(targetID)
			if next != nil && !next.canResume(swCtx, sup, goProfile) {
				cache.discard(next)
				next = nil
			}
			var err error
			if next == nil {
				next, err = openRuntime(swCtx, targetID)
			}
			var target *orcarpc.WorktreeInfo
			if err == nil && spaceID != "" {
				target, err = next.client.WorktreeShow(swCtx, spaceID)
				if err == nil && (target == nil || target.ID == "" || target.ArchivedFlag()) {
					err = errors.New("Space is no longer available on that machine")
				}
			}
			if err == nil && project != nil {
				repos, listErr := next.client.RepoList(swCtx)
				if listErr != nil {
					err = listErr
				} else {
					var found bool
					for _, repo := range repos {
						if repo.ID == project.ID {
							fresh := *project
							fresh.Name, fresh.Path, fresh.Kind = repo.Label(), repo.Path, repo.Kind
							project, found = &fresh, true
							break
						}
					}
					if !found {
						err = errors.New("Project is no longer available on that machine")
					}
				}
			}
			mygo.RunOnMain(func() {
				defer cancel()
				latest := pending == switching
				if latest {
					pending = nil
					app.SetMachineSwitchPending("", false)
				}
				if err == nil {
					err = swCtx.Err()
				}
				if err == nil && next.interrupted.Load() {
					err = errors.New("machine disconnected during switch")
				}
				if !latest || err != nil {
					if next.client != nil {
						cache.discard(next)
					}
					if latest {
						app.PostToast("Could not open machine: " + err.Error())
					}
					return
				}
				prev := app.Client()
				termMgr.SwitchClient(next.client)
				if current != nil {
					owner := current.owner.Swap(nil)
					if owner == prev && current.machineID != targetID {
						cache.park(current)
					} else {
						cache.discard(current)
					}
				}
				if prev != nil && (current == nil || prev.WS != current.client.WS) {
					// An out-of-band runtime restart replaced the workbench client.
					cache.discard(&desktopRuntime{client: prev})
				}
				current = next
				app.SetSettingsRemote(targetID)
				next.status.Connected = true
				store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: next.status})
				request := switching.request
				request.Project = project
				app.SetMachineClient(next.activate(), request, target)
				if next.stopEvents == nil {
					subscribeRuntime(next)
				}
				if helpers != nil && helpers.mu.TryLock() {
					go func() {
						defer helpers.mu.Unlock()
						helpers.refresh()
					}()
				}
			})
		}()
	}
	app.OnSwitchRemote = func(id string) {
		app.OnActivateMachine(shell.MachineActivation{MachineID: strings.TrimPrefix(id, "id:")})
	}

	mygo.App.WhenReady(func() {
		if helpers != nil {
			app.SetHelperStatus(settings.HelperStatus{Managed: true})
			app.SetHelperManager(sup.CanRestart(), helperAction)
			if !nsDev {
				go helpers.watchReleases(rootCtx, time.Minute)
			}
		}
		updater.OnChange(func() { app.SetAppUpdateVersion(updater.AvailableVersion()) })
		// With automatic downloads on, a background check installs the
		// release without a window: the notice then offers the relaunch.
		updater.OnInstalled(func() { app.SetAppUpdateInstalled(updater.AvailableVersion()) })
		app.SetAppUpdateVersion(updater.AvailableVersion())
		app.ApplyThemeSource()
		titleStyle := mygo.TitleBarDefault
		titleHeight := 0
		if runtime.GOOS == "darwin" {
			app.InstallMacMenu()
			titleStyle = mygo.TitleBarHidden
		} else if runtime.GOOS == "windows" {
			titleStyle = mygo.TitleBarHidden
			titleHeight = int(theme.HeaderH)
		}
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:          "GOrca",
			Width:          1440,
			Height:         900,
			MinWidth:       shell.MinWorkspaceWidth,
			StateKey:       "main",
			TitleBarStyle:  titleStyle,
			TitleBarHeight: titleHeight,
			Content:        ui.View(app.View),
		})
		w.OnClosed(app.CloseSettingsWindow)
		if runtime.GOOS != "darwin" && len(icons.BrandLogoPNG) > 0 {
			_ = w.SetIcon(icons.BrandLogoPNG)
		}
		winMu.Lock()
		win = w
		winMu.Unlock()

		// Non-blocking main-thread confinement for background UI mutations and deduplicated Dock badge.
		app.PostUI = func(fn func()) {
			winMu.Lock()
			cur := win
			winMu.Unlock()
			if cur != nil {
				cur.Update(fn)
				return
			}
			fn()
		}
		app.SetDockBadge = func(label string) {
			mygo.App.Dock.SetBadge(label)
		}

		// Focus-aware 0-FPS animation gate and window-hide stream pause.
		var (
			focusMu       sync.Mutex
			windowFocused = true
			appActive     = true
		)
		updateAnimGate := func() {
			focusMu.Lock()
			active := windowFocused && appActive
			focusMu.Unlock()
			uikit.SetAnimationsActive(active)
			if active {
				invalidate()
			}
		}
		w.OnFocus(func() {
			focusMu.Lock()
			windowFocused = true
			focusMu.Unlock()
			updateAnimGate()
		})
		w.OnBlur(func() {
			focusMu.Lock()
			windowFocused = false
			focusMu.Unlock()
			updateAnimGate()
		})
		mygo.App.OnDidBecomeActive(func() {
			focusMu.Lock()
			appActive = true
			focusMu.Unlock()
			updateAnimGate()
		})
		mygo.App.OnDidResignActive(func() {
			focusMu.Lock()
			appActive = false
			focusMu.Unlock()
			updateAnimGate()
		})
		w.OnHide(func() { termMgr.SetWindowVisible(false) })
		w.OnMinimize(func() { termMgr.SetWindowVisible(false) })
		w.OnShow(func() { termMgr.SetWindowVisible(true) })
		w.OnRestore(func() { termMgr.SetWindowVisible(true) })

		app.SetSettingsRemote(strings.TrimPrefix(remoteID, "id:"))
		if helpers != nil && !nsDev && remoteID != "" {
			go func() {
				ctx, cancel := context.WithTimeout(rootCtx, 2*time.Minute)
				defer cancel()
				_ = helpers.startup(ctx) // The local download must not gate a remote connection.
			}()
		}
		// Launch or attach to zero-Electron orcad off the main UI goroutine (< 500 ms UI cold start).
		go func() {
			bootCtx, cancel := context.WithTimeout(rootCtx, 5*time.Minute)
			defer cancel()
			if helpers != nil && !nsDev && remoteID == "" {
				if err := helpers.startup(bootCtx); err != nil {
					meta, metaErr := orcad.ReadRuntimeMetadata(goProfile)
					if metaErr != nil || !orcad.IsSameLiveProcess(meta.PID, meta.StartedAt) {
						store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: state.RuntimeStatus{LastError: err.Error()}})
						app.PostToast("Runtime helpers could not be installed. Retry in Settings → Runtime.")
						go app.WatchMachineCatalogs(rootCtx)
						return
					}
				}
			}

			startup, err := openRuntime(bootCtx, remoteID)
			status := startup.status
			if err != nil {
				log.Printf("gorca: runtime connection failed: %v", err)
				status.LastError = err.Error()
				store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: status})
				app.PostToast("Runtime connection failed: " + err.Error())
				go app.WatchMachineCatalogs(rootCtx)
				return
			}

			if remoteID == "" {
				browserMgr.StartLocalBridge(rootCtx, func(dialCtx context.Context) (*orcarpc.LocalClient, error) {
					if meta, mErr := orcad.ReadRuntimeMetadata(goProfile); mErr == nil && meta != nil && meta.RuntimeID != "" {
						if lc, cErr := orcarpc.NewLocalClientFromMetadata(meta); cErr == nil {
							return lc, nil
						}
					}
					return orcarpc.ConnectLocal(dialCtx, goProfile)
				})
			}

			mygo.RunOnMain(func() {
				current = startup
				termMgr.SetClient(startup.client)
				status.Connected = true
				store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: status})
				app.SetMachineClient(startup.activate(), shell.MachineActivation{MachineID: startup.machineID}, nil)
				go app.WatchMachineCatalogs(rootCtx)
				subscribeRuntime(startup)
			})

			if helpers != nil && helpers.mu.TryLock() {
				helpers.refresh()
				autoApply := helpers.status.CoreOutdated && sup.CanRestart() && helperAction != nil
				helpers.mu.Unlock()
				if autoApply {
					go helperAction("auto-restart")
				}
			}
		}()
	})

	mygo.App.OnWillQuit(func(_ *mygo.QuitEvent) {
		browserMgr.Shutdown()
		rootCancel()
		cache.clear()
		app.FlushLayoutSaves()
		if app.BrowserManager != nil && app.BrowserManager.CloseAll != nil {
			app.BrowserManager.CloseAll()
		}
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
