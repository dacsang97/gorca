// Package orcadserver owns the native Orcad process and its RPC services.
package orcadserver

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const BuildVersion = orcad.GoCandidateVersion

// ErrConfiguration indicates a non-retryable configuration or profile boundary refusal (exit 78).
var ErrConfiguration = errors.New("orcad_configuration_error")

type runtimeServer struct {
	hostDiskReading atomic.Bool // a look at the disks is under way (hostDisk)

	ssh            *sshHosts
	id             string
	root           string
	endpoint       string
	boundEndpoint  string
	advEndpoint    string
	wsPort         int
	pairingAddress string
	cliLauncher    string
	orcadBinary    string
	opts           RunOptions

	// titleTurns follows terminal titles to tell finished hookless turns from idle agents.
	titleTurnsOnce sync.Once
	titleTurns     *titleTurnTracker

	updateAdmission sync.RWMutex
	updateStop      chan struct{}
	updateCommitted bool

	// botsMu serializes bot record and home changes; orcaHomeOverride stands in for ~/.orca in tests.
	// Lock order: a session's turn mutex, then botsMu (a turn's preface takes botsMu while submitTurn
	// holds the turn mutex). Never call submitTurn, or anything that takes a turn mutex, while
	// holding botsMu.
	botsMu           sync.Mutex
	botTakeOverMu    sync.Mutex
	orcaHomeOverride string
	// botWork counts bot work running off the request path (turn ends, approval timeouts).
	botWork sync.WaitGroup
	// botNewChats: when each sender last opened a bot chat with --chat new (rate limit).
	botsRateMu  sync.Mutex
	botNewChats map[string][]time.Time
	// termTokenKey signs terminal tokens (terminal_token.go).
	termTokenMu  sync.Mutex
	termTokenKey []byte
	// terminalLiveForTest stands in for the PTY host's live check in tests.
	terminalLiveForTest func(handle string) bool
	botLaunchSyncMu     sync.Mutex // serializes syncBotLaunchOptions and keepSessionPicksOnBot
	itemsMu             sync.Mutex // serializes item writes; taken alone (bots_items.go)
	// botWorkMu guards botWorkStarts, the worker starts in progress here (bots_work.go); taken alone.
	botWorkMu     sync.Mutex
	botWorkStarts map[string]bool

	identMu     sync.RWMutex
	identity    *paired.HostIdentity
	registry    *paired.DeviceRegistry
	dynListener *paired.DynamicListener
	sourceGuard *paired.SourceAdmissionGuard
	tailnet     *tailnetService
	developer   *developerSettings

	stagedReplies         *stagedReplyStore
	streamTokens          *streamTokenManager
	inputSessions         *inputSessionLedger
	portForwards          *portForwardHub
	clipboard             *clipboardUploadManager
	orchestration         *orchestrationHub
	remoteOrchOnce        sync.Once
	remoteOrch            *remoteOrchestration
	inputGate             *inputGate
	agentSessions         *agentSessionManager
	agentHooks            *agentHookManager
	automations           *AutomationService
	cloudRelay            *paired.RelayHost
	runCtx                context.Context
	mobileNotifications   *mobileNotifications
	mobileRelay           *mobileDesktopRelay
	mobileRelayOnce       sync.Once
	terminalArtifacts     *terminalArtifactStore
	terminalArtifactsOnce sync.Once
	catalog               catalog
	terminal              *terminals
	mux                   *multiplex
	watches               *fileWatches

	metaMu          sync.Mutex
	runtimeMeta     orcad.RuntimeMetadata
	github          *githubState     // GitHub through gh (bots P7), under metaMu
	webhookState    *webhookState    // local webhooks (bots P8), under metaMu
	discordRT       *discordRuntime  // Discord connections, under metaMu
	groupRuntime    *botGroupRuntime // bot group rooms (bots P10), under metaMu
	memoryState     *botMemoryState  // bots' memory locks (P11), under metaMu
	tidyUpRuns      *tidyUpRunning   // tidy-ups under way (P11), under metaMu
	tidyTicking     atomic.Bool      // the tidy-up tick is running
	lookStartMu     sync.Mutex       // lookLastStart: when the last scheduled look started (stagger)
	lookLastStart   time.Time
	desktopBinaries []string // the GOrca desktop's possible executables (desktop_identity.go)
	botToolsOnce    sync.Once
	botTransfers    botTransfers
	botToolsSt      *botToolsState // bot tools (P13): the loopback front and sign-ins

	fileSavesMu sync.Mutex
	fileSaves   map[string]*stagedFileSave

	bundleCacheMu      sync.Mutex
	bundleCacheDir     string
	bundleCacheModNano int64
	bundleCacheSize    int64
	bundleCacheValid   bool
	bundleVerdicts     map[string]bundleAssetVerdict

	tabLifecycleMu sync.RWMutex
	tabSnapVersion atomic.Int64
	tabSubsMu      sync.Mutex
	tabSubs        []*sessionTabSubscriber
	tabRetirements []sessionTabRetirement

	clientEventsMu sync.Mutex
	pairingNotices []json.RawMessage // for the desktop once it attaches; under clientEventsMu
	clientEvents   map[string]*clientEventSubscriber

	browserHostOnce sync.Once
	browserHost     *browserHostHub

	catalogRegistrationMu sync.Mutex
	rpcFlights            rpcFlightGroup

	cloneOpsMu   sync.Mutex
	cloneOps     map[string]context.CancelFunc
	stopDetected chan struct{}
}

func (s *runtimeServer) flightBaseContext() context.Context {
	if s != nil && s.runCtx != nil {
		return s.runCtx
	}
	return context.Background()
}

type sessionTabSubscriber struct {
	conn         *paired.Connection
	sendOverride func([]byte)
	reqID        string
	subID        string
	worktree     string
	all          bool
}

// RunOptions configures candidate runtime startup, migration, and WebSocket listener behavior.
type RunOptions struct {
	AllowDeferredImport bool
	InitEmptyDevProfile bool // skip auto-import for an uninitialized ns dev profile
	ParallelDevSnapshot bool
	ConfirmCutover      bool
	ReclaimStaleLock    bool
	PinnedBind          string
	PinnedPort          int
	PairingAddress      string
	AllowPublic         bool
	RefusePublic        bool
	NoPairing           bool
	MobilePairing       bool
	GrantDesktopControl bool
	HumanReadiness      bool
	RecipeJSON          bool
	ProjectRoot         string
	WebClientRoot       string
	OrcaCLIBinary       string
	OrcadBinary         string
	HelperGeneration    string
	// NSDev marks the shared `ns dev` profile; it picks the development MCP port.
	NSDev bool
}

// Run starts a candidate in a dedicated Gorca profile. Once migrated,
// subsequent launches read and persist exclusively in `root` without touching `source`.
func Run(ctx context.Context, root, source, ptyBinary, watcherBinary string, readiness io.Writer) error {
	parallel := os.Getenv("GORCA_PARALLEL_DEV_SNAPSHOT") == "1" || os.Getenv("GORCA_TEST_ORCA_SOURCE") != ""
	return RunWithOptions(ctx, root, source, ptyBinary, watcherBinary, readiness, RunOptions{
		ParallelDevSnapshot: parallel,
	})
}

// RunWithOptions starts the Go orcad runtime with explicit migration, cutover, and listener options.
func RunWithOptions(ctx context.Context, root, source, ptyBinary, watcherBinary string, readiness io.Writer, opts RunOptions) error {
	root, err := candidateRoot(root, source)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrConfiguration, err)
	}
	lock, err := acquireRuntimeLock(root)
	if err != nil {
		return fmt.Errorf("%w: acquire candidate profile lease: %v", orcad.ErrInstanceLockHeld, err)
	}
	defer lock.Close()

	instLock, err := orcad.AcquireOrcadInstanceLock(root, BuildVersion)
	if err != nil {
		return err
	}
	defer instLock.Close()
	// Keep the identity available to a verified stop even if a service hangs
	// while shutting down. Remove it before releasing the profile lock.
	runtimeID := rand.Text()
	defer removeRuntimeMetadataIfOwned(root, runtimeID)

	workspaces, err := openCandidateCatalog(ctx, root, source, opts)
	if err != nil {
		return err
	}
	defer workspaces.Close()

	ident, err := paired.LoadOrCreateHostIdentity(root)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrConfiguration, err)
	}
	registry, err := paired.LoadDeviceRegistry(root)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrConfiguration, err)
	}
	sourceGuard, err := paired.LoadSourceAdmissionGuard(root, opts.AllowPublic, opts.RefusePublic, opts.PairingAddress)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrConfiguration, err)
	}
	sourceGuard.SetMutationObserver(func(kind string) {
		profile.RecordPostCutoverMutation(root, kind)
	})
	migPending := workspaces.state != nil && workspaces.state.migrationRequired
	dynLn, err := paired.OpenHostListener(root, paired.ListenerOptions{
		PinnedBind:            opts.PinnedBind,
		PinnedPort:            opts.PinnedPort,
		PairingAddress:        opts.PairingAddress,
		AllowPublic:           opts.AllowPublic,
		RefusePublic:          opts.RefusePublic,
		HasNetDevices:         !migPending && registry.HasActiveNetworkDevices(),
		EphemeralLoopbackOnly: migPending,
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrConfiguration, err)
	}
	defer dynLn.Close()

	termDir := filepath.Join(root, "terminals")
	if err := orcad.EnsurePrivateDir(termDir); err != nil {
		return err
	}
	inputLedger := newInputSessionLedger(termDir)

	var terminal *terminals
	var daemonHealth *orcad.TerminalDaemonHealth
	if ptyBinary != "" {
		absPty := ptyBinary
		if ptyBinary != ptyhost.NativePTYBinarySentinel {
			absPty, _ = filepath.Abs(ptyBinary)
		}
		startPTY := ptyhost.StartWithWorkerExec
		// Native workers outlive provisioning changes, including a manual
		// start without --helper-generation after a desktop upgrade.
		if ptyBinary == ptyhost.NativePTYBinarySentinel || opts.HelperGeneration != "" {
			startPTY = ptyhost.StartManagedWithWorkerExec
		}
		host, err := startPTY(ctx, opts.OrcadBinary, ptyBinary, filepath.Join(root, "native-pty"))
		if err != nil {
			return err
		}
		defer func() {
			// An update needs only workers that still own terminals. The worker
			// checks and commits retirement atomically with terminal creation.
			retireCtx, cancelRetire := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancelRetire()
			_, _ = host.RetireIdle(retireCtx, host.Identity())
			_ = host.Close()
		}()
		terminal = &terminals{host: host, dir: termDir, inputSessions: inputLedger}
		daemonHealth = &orcad.TerminalDaemonHealth{
			State:             "live",
			OwnsFreshSessions: true,
			PID:               host.Identity().PID,
			EntryPath:         firstNonempty(host.Identity().EntryPath, absPty),
			ProtocolVersion:   68,
		}
	}

	local, kind, err := localrpc.Listen(root)
	if err != nil {
		return err
	}
	defer local.Close()

	wsPort := dynLn.Port()
	bindHost := dynLn.BindHost()
	localDialHost := bindHost
	if localDialHost == "" || localDialHost == "0.0.0.0" || localDialHost == "::" {
		localDialHost = "127.0.0.1"
	}
	localEndpoint := "ws://" + net.JoinHostPort(localDialHost, strconv.Itoa(wsPort))
	boundEndpoint := "ws://" + net.JoinHostPort(bindHost, strconv.Itoa(wsPort))
	advHost := localDialHost
	if bindHost == "0.0.0.0" || opts.PairingAddress != "" {
		advHost = paired.CandidateAdvertisedHost(opts.PairingAddress, bindHost)
	}
	advEndpoint := "ws://" + net.JoinHostPort(advHost, strconv.Itoa(wsPort))

	cliLauncherPath, err := prepareProfileCLI(root, opts.OrcaCLIBinary, opts.NSDev)
	if err != nil {
		return fmt.Errorf("%w: prepare profile CLI launcher: %v", ErrConfiguration, err)
	}

	s := &runtimeServer{
		id:             runtimeID,
		stopDetected:   make(chan struct{}, 1),
		root:           root,
		endpoint:       localEndpoint,
		boundEndpoint:  boundEndpoint,
		advEndpoint:    advEndpoint,
		wsPort:         wsPort,
		pairingAddress: strings.TrimSpace(opts.PairingAddress),
		cliLauncher:    cliLauncherPath,
		orcadBinary:    strings.TrimSpace(opts.OrcadBinary),
		opts:           opts,
		identity:       ident,
		registry:       registry,
		dynListener:    dynLn,
		sourceGuard:    sourceGuard,
		stagedReplies:  newStagedReplyStore(),
		streamTokens:   newStreamTokenManager(),
		inputSessions:  inputLedger,
		clipboard:      newClipboardUploadManager(),
		orchestration:  newOrchestrationHub(root),
		inputGate:      newInputGate(),
		catalog:        workspaces,
		terminal:       terminal,
	}
	s.initDesktopBinary()
	s.updateStop = make(chan struct{})
	if terminal != nil {
		terminal.server = s
	}
	s.catalog.server = s
	s.ssh = newSSHHosts(s)
	s.tabSnapVersion.Store(1)
	s.portForwards = newPortForwardHub(s)
	s.agentSessions = newAgentSessionManager(s)
	s.agentHooks = newAgentHookManager(s, root)
	s.automations = newAutomationService(s)
	s.mobileNotifications = newMobileNotifications(s)
	s.ensureMobileRelay()
	defer s.mobileRelay.Close()
	defer func() {
		if bh := s.ensureBrowserHost(); bh != nil {
			bh.mu.Lock()
			sid := bh.hostSessionID
			bh.mu.Unlock()
			if sid != "" {
				bh.detachSession(sid, "server_shutdown")
			}
		}
	}()
	registry.SetPairedObserver(func(d paired.PairedDevice) {
		s.notifyDesktopPairing(orcarpc.DesktopPairingNotice{Kind: orcarpc.PairingDevicePaired, DeviceID: d.DeviceID, DeviceName: d.Name, Scope: d.Scope, Source: d.Source})
	})
	registry.SetMutationObserver(func(kind string) {
		profile.RecordPostCutoverMutation(root, kind)
		if kind == "device_revoked" {
			s.mobileNotifications.push.requestCleanup()
			s.ensureTerminalArtifacts().revokeActiveDeviceGrants(registry)
			s.ensureBrowserHost().revokeActiveDeviceStreams(registry)
		}
		s.ensureMobileRelay().onDevicesMutated()
	})
	if opts.ProjectRoot != "" {
		if absProj, pErr := filepath.Abs(opts.ProjectRoot); pErr == nil {
			if st, sErr := os.Stat(absProj); sErr == nil && st.IsDir() {
				addRaw, _ := json.Marshal(map[string]string{"path": absProj})
				_, _ = s.dispatchCatalogRegistration(ctx, localrpc.Request{Method: "repo.add", Params: addRaw})
			}
		}
	}
	if workspaces.state != nil {
		workspaces.state.onCutoverImported = func() {
			s.reloadAfterCutoverImport(opts)
		}
	}
	if watcherBinary != "" {
		s.watches = &fileWatches{binary: watcherBinary, active: make(map[string]watchLease)}
		defer s.watches.Close()
	}

	auth := rand.Text()
	pid := os.Getpid()
	startedAtMS, ok := orcad.ProcessStartTimeMS(pid)
	if !ok {
		startedAtMS = time.Now().UnixMilli()
	}
	meta := orcad.RuntimeMetadata{
		HelperGeneration: opts.HelperGeneration,
		RuntimeID:        s.id,
		PID:              pid,
		AuthToken:        auth,
		StartedAt:        startedAtMS,
		Transports: []orcad.RuntimeTransport{
			{Kind: kind, Endpoint: local.Addr().String()},
			{Kind: "websocket", Endpoint: s.endpoint},
		},
	}
	meta.RuntimeImageSHA256 = orcad.RuntimeImageDigest(root, opts.OrcadBinary)
	if daemonHealth != nil && opts.HelperGeneration != "" {
		meta.HelperPTY = daemonHealth.EntryPath
	}
	meta.Transport = &meta.Transports[0]
	s.metaMu.Lock()
	s.runtimeMeta = meta
	s.metaMu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.runCtx = ctx
	mux := &multiplex{
		server:     s,
		streams:    make(map[*paired.Connection]map[uint32]*terminalStream),
		appliedSeq: make(map[string]uint64),
	}
	s.mux = mux
	go s.watchProcessStalls(ctx)
	s.ensureMobileRelay().start(ctx)
	if terminal != nil {
		go mux.routeEvents()
		s.startAgentPresenceWatcher(ctx)
		s.recoverBotMail()
		s.startOrchestrationDelivery(ctx)
		s.remoteOrchestration().start(ctx)
		s.startBotItemsSweep(ctx)
		s.startBotWorkspaceCleanup(ctx)
		s.startGithubPoller(ctx)
		s.startWebhookListenerKeeper(ctx)
		s.startDiscordKeeper(ctx)
		go s.reconcileBotGroupTurns(ctx)
		go s.followBotChats(ctx, "")
		go s.reconcileLookArounds(ctx)
		go s.cleanBotToolRuns()
	}
	pairOpts := paired.ServerOptions{
		KeyFunc:     s.currentE2EEKey,
		Registry:    registry,
		SourceGuard: sourceGuard,
		Dispatch:    mux.dispatch,
		Diag:        s.logDiag,
	}
	s.cloudRelay = paired.NewRelayHost(pairOpts)
	defer s.cloudRelay.Stop()
	wsHandler := paired.NewWithRegistry(pairOpts)
	var rootHandler http.Handler = wsHandler
	if strings.TrimSpace(opts.WebClientRoot) != "" {
		webRootHandle, wErr := os.OpenRoot(opts.WebClientRoot)
		if wErr != nil {
			return fmt.Errorf("%w: open web-client-root: %v", ErrConfiguration, wErr)
		}
		defer webRootHandle.Close()
		staticFS := gzipWebClient(http.FileServer(http.FS(webRootHandle.FS())))
		rootHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				wsHandler.ServeHTTP(w, r)
				return
			}
			staticFS.ServeHTTP(w, r)
		})
	}
	s.tailnet = newTailnetService(ctx, root, opts.PinnedPort, rootHandler)
	defer s.tailnet.close()
	if !migPending && orcad.TailnetEnabled(root) {
		s.tailnet.start()
	}
	s.developer = newDeveloperSettings(root, opts.NSDev)
	httpServer := &http.Server{
		Handler:           rootHandler,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	defer httpServer.Close()
	pushCtx, stopPush := context.WithCancel(ctx)
	defer stopPush()
	go s.mobileNotifications.push.run(pushCtx)
	go s.mobileNotifications.push.runCleanup(pushCtx)
	s.agentHooks.Start(ctx)
	defer s.agentHooks.Close()
	s.restoreBotToolsFront()
	s.agentSessions.startRecovery(ctx)
	defer s.agentSessions.Close()
	defer func() {
		s.stopGroupRooms()
		waitDone := make(chan struct{})
		go func() {
			s.botWork.Wait()
			close(waitDone)
		}()
		select {
		case <-waitDone:
		case <-time.After(5 * time.Second):
		}
	}()
	s.ssh.start(ctx)
	defer s.ssh.stop()
	s.automations.Start(ctx)
	defer s.automations.Quiesce()
	localExit := make(chan error, 1)
	webExit := make(chan error, 1)
	go func() {
		localExit <- localrpc.ServeWithTailnet(ctx, local, s.id, auth, s.dispatchLocal, s.tailnet.dial)
	}()
	go func() { webExit <- httpServer.Serve(dynLn) }()
	if err := publishRuntimeMetadata(root, meta); err != nil {
		cancel()
		return err
	}

	// Stop the metadata repair loop before releasing services or removing
	// our record. It must never republish an exiting runtime's endpoint.
	watcherDone := make(chan struct{})
	defer func() {
		cancel()
		<-watcherDone
	}()
	go func() {
		defer close(watcherDone)
		stopTicker := time.NewTicker(100 * time.Millisecond)
		metaTicker := time.NewTicker(2 * time.Second)
		defer stopTicker.Stop()
		defer metaTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopTicker.C:
				if orcad.ConsumeStopRequest(root, &meta) {
					s.requestStop("stop_request_file", nil)
					return
				}
			case <-metaTicker.C:
				// If the profile root or our orcad.lock was removed or superseded, exit cleanly
				// instead of recreating files inside a deleted directory and leaking ports.
				if !instLock.StillOwned() {
					s.requestStop("instance_lock_lost", nil)
					return
				}
				s.metaMu.Lock()
				curMetaSnap := s.runtimeMeta
				s.metaMu.Unlock()
				if cur, err := orcad.ReadRuntimeMetadata(root); err != nil {
					if instLock.StillOwned() {
						_ = publishRuntimeMetadata(root, curMetaSnap)
					}
				} else if cur.RuntimeID != s.id {
					if orcad.IsSameLiveProcess(cur.PID, cur.StartedAt) {
						// Another live runtime now owns orca-runtime.json; yield cleanly.
						s.requestStop("runtime_superseded", map[string]any{"ownerPid": cur.PID, "ownerRuntimeId": cur.RuntimeID})
						return
					}
					if instLock.StillOwned() {
						_ = publishRuntimeMetadata(root, curMetaSnap)
					}
				}
			}
		}
	}()

	if readiness != nil {
		if err := s.emitStartupReadiness(ctx, readiness, meta.PID, daemonHealth, opts); err != nil && !errors.Is(err, os.ErrClosed) {
			return err
		}
	}
	select {
	case <-ctx.Done():
		return nil
	case <-s.stopDetected:
		return nil
	case <-s.updateStop:
		s.logDiag("lifecycle", map[string]any{"event": "stop", "pid": os.Getpid(), "reason": "update_restart"})
		return nil
	case err := <-localExit:
		return err
	case err := <-webExit:
		return err
	}
}

func (s *runtimeServer) currentE2EEKey() *ecdh.PrivateKey {
	s.identMu.RLock()
	defer s.identMu.RUnlock()
	if s.identity == nil {
		return nil
	}
	return s.identity.Key
}

func (s *runtimeServer) currentIdentity() *paired.HostIdentity {
	s.identMu.RLock()
	defer s.identMu.RUnlock()
	return s.identity
}

func (s *runtimeServer) reloadAfterCutoverImport(opts RunOptions) {
	if ident, err := paired.LoadOrCreateHostIdentity(s.root); err == nil {
		s.identMu.Lock()
		s.identity = ident
		s.identMu.Unlock()
	}
	if s.registry != nil {
		s.registry.Reload()
	}
	if s.sourceGuard != nil {
		s.sourceGuard.Reload()
	}
	// Rebind onto 6768 (or source's imported `mobile-ws-fallback-port.json`) and widen if paired network devices exist!
	s.rebindDynamicListener(opts, false)
	if s.automations != nil && s.runCtx != nil {
		s.automations.Start(s.runCtx)
	}
}

func (s *runtimeServer) reloadAfterCutoverRollback() {
	if s.automations != nil {
		if s.automations.isProfileRolledBack() {
			s.automations.HaltAfterRollback()
		} else {
			s.automations.Quiesce()
		}
	}
	if s.catalog.state != nil {
		_ = s.catalog.Close()
		if profile.HasCommittedMigration(s.root) {
			if reopened, err := profile.OpenManagedStore(context.Background(), s.root); err == nil {
				s.catalog.state.mu.Lock()
				s.catalog.state.store = reopened
				s.catalog.state.mu.Unlock()
			}
		}
	}
	if ident, err := paired.LoadOrCreateHostIdentity(s.root); err == nil {
		s.identMu.Lock()
		s.identity = ident
		s.identMu.Unlock()
	}
	if s.registry != nil {
		s.registry.Reload()
		s.registry.CloseAllConnections()
	}
	if s.sourceGuard != nil {
		s.sourceGuard.Reload()
	}
	// Release port 6768 (or source's fallback port) back to an ephemeral loopback port so reopened stock Orca reclaims it!
	s.rebindDynamicListener(s.opts, true)
	if s.automations != nil && !s.automations.isProfileRolledBack() && s.runCtx != nil {
		s.automations.Start(s.runCtx)
	}
}

func (s *runtimeServer) currentWSPort() int {
	if s.dynListener != nil {
		if p := s.dynListener.Port(); p > 0 {
			return p
		}
	}
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	return s.wsPort
}

func (s *runtimeServer) rebindDynamicListener(opts RunOptions, ephemeralLoopback bool) {
	_, _ = s.rebindDynamicListenerExcluding(opts, ephemeralLoopback, false, nil)
}

func (s *runtimeServer) rebindDynamicListenerExcluding(opts RunOptions, ephemeralLoopback bool, forceNetwork bool, excludePorts []int) (int, error) {
	if s.dynListener == nil || opts.PinnedPort > 0 {
		return s.currentWSPort(), nil
	}
	hasNet := !ephemeralLoopback && (forceNetwork || (s.registry != nil && s.registry.HasActiveNetworkDevices()))
	bindHost, wsPort, err := s.dynListener.Rebind(s.root, paired.ListenerOptions{
		PinnedBind:            opts.PinnedBind,
		PinnedPort:            opts.PinnedPort,
		PairingAddress:        opts.PairingAddress,
		AllowPublic:           opts.AllowPublic,
		RefusePublic:          opts.RefusePublic,
		HasNetDevices:         hasNet,
		EphemeralLoopbackOnly: ephemeralLoopback,
		ExcludePorts:          excludePorts,
	})
	if err != nil || wsPort <= 0 {
		return s.currentWSPort(), err
	}
	localDialHost := bindHost
	if localDialHost == "" || localDialHost == "0.0.0.0" || localDialHost == "::" {
		localDialHost = "127.0.0.1"
	}
	localEndpoint := "ws://" + net.JoinHostPort(localDialHost, strconv.Itoa(wsPort))
	boundEndpoint := "ws://" + net.JoinHostPort(bindHost, strconv.Itoa(wsPort))
	advHost := localDialHost
	if bindHost == "0.0.0.0" || opts.PairingAddress != "" {
		advHost = paired.CandidateAdvertisedHost(opts.PairingAddress, bindHost)
	}
	advEndpoint := "ws://" + net.JoinHostPort(advHost, strconv.Itoa(wsPort))

	s.metaMu.Lock()
	s.wsPort = wsPort
	s.endpoint = localEndpoint
	s.boundEndpoint = boundEndpoint
	s.advEndpoint = advEndpoint
	for i := range s.runtimeMeta.Transports {
		if s.runtimeMeta.Transports[i].Kind == "websocket" {
			s.runtimeMeta.Transports[i].Endpoint = localEndpoint
		}
	}
	metaCopy := s.runtimeMeta
	s.metaMu.Unlock()
	if metaCopy.RuntimeID != "" {
		_ = publishRuntimeMetadata(s.root, metaCopy)
	}
	return wsPort, nil
}

func (s *runtimeServer) checkRuntimeSourceFence(exp *localrpc.ExpectedRuntimeSource) *orcarpc.RPCError {
	if exp == nil {
		return nil
	}
	if strings.TrimSpace(exp.SourceID) == "" || strings.TrimSpace(exp.RuntimeID) == "" {
		return rpcError("bad_request", "expectedRuntimeSource requires non-empty sourceId and runtimeId")
	}
	if exp.RuntimeID != s.id {
		return rpcError("runtime_source_mismatch", "Request targeted a different Orca runtime incarnation")
	}
	ident := s.currentIdentity()
	if ident == nil || ident.InstallationID == "" {
		return rpcError("runtime_source_unverifiable", "Host installation identity is unavailable")
	}
	if ident.InstallationID != exp.SourceID {
		return rpcError("runtime_source_mismatch", "Request targeted a different Orca host installation")
	}
	return nil
}

func (s *runtimeServer) ensureMobileRelay() *mobileDesktopRelay {
	if s == nil {
		return nil
	}
	s.mobileRelayOnce.Do(func() {
		if s.mobileRelay == nil {
			s.mobileRelay = newMobileDesktopRelay(s)
		}
	})
	return s.mobileRelay
}

func (s *runtimeServer) validatePairedEnvelope(principal *paired.Principal, req localrpc.Request) *orcarpc.RPCError {
	if req.DeviceToken != "" {
		if principal == nil || principal.CredentialKind != "" || principal.Token == "" || subtle.ConstantTimeCompare([]byte(req.DeviceToken), []byte(principal.Token)) != 1 {
			return rpcError("unauthorized", "Device token does not match the authenticated WebSocket session")
		}
	}
	if _, relayed, _ := parseRelayedExecutionTarget(req); !relayed {
		if rpcErr := s.checkRuntimeSourceFence(req.ExpectedRuntimeSource); rpcErr != nil {
			return rpcErr
		}
	}
	return authorizeCallerForMethod(principal, req.Method)
}

func publishRuntimeMetadata(root string, meta orcad.RuntimeMetadata) error {
	encoded, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return orcad.WritePrivateFileAtomic(orcad.RuntimeMetadataPath(root), encoded)
}

func removeRuntimeMetadataIfOwned(root, runtimeID string) {
	cur, err := orcad.ReadRuntimeMetadata(root)
	if err == nil && cur.RuntimeID == runtimeID {
		_ = os.Remove(orcad.RuntimeMetadataPath(root))
	}
}

func (s *runtimeServer) dispatchLocal(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	started := time.Now()
	// A look-around run's token is answered only for reads (P12), before any local-only method.
	if rpcErr := s.readOnlyRunRefusal(req); rpcErr != nil {
		s.logRPCOutcome("local", nil, req.Method, req.Params, rpcErr, time.Since(started))
		return nil, rpcErr
	}
	if s.isDesktopPeer(ctx) {
		ctx = withDesktopApp(ctx)
	}
	if rpcErr := s.checkRuntimeSourceFence(req.ExpectedRuntimeSource); rpcErr != nil {
		s.logRPCOutcome("local", nil, req.Method, req.Params, rpcErr, time.Since(started))
		return nil, rpcErr
	}
	if holdsUpdateAdmission(req.Method) {
		if !s.admitRuntimeRPC() {
			return nil, runtimeUpdateBusy("Orcad is checking or applying an update. Try again in a moment.")
		}
		defer s.updateAdmission.RUnlock()
	}
	var (
		out    any
		rpcErr *orcarpc.RPCError
	)
	switch req.Method {
	case "orcad.control.stop":
		out = localrpc.AfterReply{Result: map[string]any{"stopping": true}, Finish: func(delivered bool) {
			if delivered {
				s.requestStop("control_stop_rpc", nil)
			}
		}}
	case "gorca.update.restartIfIdle":
		out, rpcErr = s.restartIfIdle(ctx)
	case "pairing.relaySession", "pairing.relayStatus", "pairing.createOffer", "pairing.listDevices", "pairing.revokeDevice", "pairing.getDirectEndpoints", "pairing.getEndpoints", "profile.rollbackCutover":
		out, rpcErr = s.dispatchOwnerPairing(ctx, req)
	case "gorca.agentHooks.localTitles", "gorca.agentHooks.getStatus", "gorca.agentHooks.setEnabled":
		out, rpcErr = s.dispatchOwnerAgentHooks(ctx, req)
	case "gorca.orchestrationSkill.getStatus", "gorca.orchestrationSkill.setInstalled":
		out, rpcErr = s.dispatchOwnerOrchestrationSkill(req)
	case "gorca.tailnet.status", "gorca.tailnet.setEnabled", "gorca.tailnet.signOut", "gorca.tailnet.configure":
		out, rpcErr = s.dispatchOwnerTailnet(ctx, req)
	case "gorca.developer.status", "gorca.developer.configure":
		out, rpcErr = s.dispatchOwnerDeveloper(req)
	case "gorca.resources.snapshot", "gorca.resources.end":
		out, rpcErr = s.dispatchResourceManager(ctx, req)
	case "gorca.resources.worktrees", "gorca.resources.removeWorktree":
		out, rpcErr = s.dispatchResourceWorktrees(ctx, req)
	case "gorca.ssh.connect", "gorca.ssh.disconnect", "gorca.ssh.test", "gorca.ssh.answerPrompt", "gorca.ssh.configHosts":
		out, rpcErr = s.dispatchOwnerSSH(ctx, req)
	case "gorca.window.attach", "gorca.window.reply":
		out, rpcErr = s.desktopReply(req)
	case "gorca.sessionTabs.publishLayout":
		out, rpcErr = s.catalog.dispatchTabsCtx(ctx, req)
	case "gorca.browserHost.attach",
		"gorca.browserHost.detach",
		"gorca.browserHost.nextCommand",
		"gorca.browserHost.reply",
		"gorca.browserHost.syncPages",
		"gorca.browserHost.pushFrame":
		out, rpcErr = s.ensureBrowserHost().dispatchOwnerRPC(ctx, req)
	default:
		out, rpcErr = s.dispatch(ctx, nil, req)
	}
	s.logRPCOutcome("local", nil, req.Method, req.Params, rpcErr, time.Since(started))
	return out, rpcErr
}

func (s *runtimeServer) replyPaired(c *paired.Connection, payload []byte) {
	ctx := c.Context()
	if resp, err := s.servePaired(ctx, c, payload); err == nil && len(resp) > 0 {
		_ = c.SendText(ctx, resp)
	}
}

func (s *runtimeServer) servePaired(ctx context.Context, c *paired.Connection, payload []byte) ([]byte, error) {
	var req localrpc.Request
	res := orcarpc.Response{ID: "unknown", Meta: &orcarpc.EnvelopeMeta{RuntimeID: s.id}}
	if json.Unmarshal(payload, &req) != nil || req.ID == "" || req.Method == "" {
		res.Error = rpcError("bad_request", "Invalid RPC request")
		return json.Marshal(res)
	}
	res.ID = req.ID

	var principal paired.Principal
	if c != nil {
		principal = c.Principal()
	} else if pCtx, ok := paired.PrincipalFromContext(ctx); ok {
		principal = pCtx
	}

	if rpcErr := s.validatePairedEnvelope(&principal, req); rpcErr != nil {
		s.logRPCOutcome("paired", &principal, req.Method, req.Params, rpcErr, 0)
		res.Error = rpcErr
		return json.Marshal(res)
	}
	if holdsUpdateAdmission(req.Method) {
		if !s.admitRuntimeRPC() {
			res.Error = runtimeUpdateBusy("Orcad is checking or applying an update. Try again in a moment.")
			return json.Marshal(res)
		}
		defer s.updateAdmission.RUnlock()
	}

	started := time.Now()
	out, rpcErr := s.dispatch(ctx, &principal, req)
	elapsed := time.Since(started)
	s.logRPCOutcome("paired", &principal, req.Method, req.Params, rpcErr, elapsed)
	if paired.StallRPC.Stalled(elapsed) && !rpcWaitsByDesign(req.Method) {
		c.ObserveStall(paired.StallRPC, elapsed, req.Method)
	}
	res.Error = rpcErr
	if rpcErr == nil {
		var err error
		res.Result, err = json.Marshal(out)
		if err != nil {
			return nil, err
		}
		res.OK = true
	}
	serialized, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	if res.OK && s.stagedReplies != nil {
		if replacement, staged := s.stagedReplies.maybeStageOversizeResponse(req.ID, s.id, principal, serialized, res.Result); staged {
			return replacement, nil
		}
	}
	return serialized, nil
}

func (s *runtimeServer) resolveRelayExecutable() (string, error) {
	if s.orcadBinary != "" {
		return s.orcadBinary, nil
	}
	if envBin := strings.TrimSpace(orcad.DaemonBinaryOverride()); envBin != "" {
		return envBin, nil
	}
	return os.Executable()
}

func (s *runtimeServer) emitStartupReadiness(ctx context.Context, w io.Writer, pid int, daemonHealth *orcad.TerminalDaemonHealth, opts RunOptions) error {
	// The endpoints as they are now, read under metaMu: a rebind may change them meanwhile.
	s.metaMu.Lock()
	endpointNow, boundNow, advNow := s.endpoint, s.boundEndpoint, s.advEndpoint
	s.metaMu.Unlock()
	var pairingURL string
	if !opts.NoPairing && (opts.RecipeJSON || opts.MobilePairing || opts.GrantDesktopControl || opts.HumanReadiness) {
		scope := "runtime"
		if opts.MobilePairing {
			scope = "mobile"
		}
		reach := "network"
		if s.dynListener != nil && s.dynListener.BindHost() == "127.0.0.1" && !opts.MobilePairing {
			reach = "this-computer"
		}
		endpoint, embedded := advNow, false
		if reach == "network" && s.pairingAddress == "" {
			if st := s.tailnet.status(ctx); st.Endpoint != "" {
				endpoint, embedded = st.Endpoint, true
			}
		}
		var desc *orcarpc.HostDescriptor
		pubB64 := ""
		if ident := s.currentIdentity(); ident != nil {
			cp := ident.Descriptor
			desc = &cp
			pubB64 = ident.PublicKeyB64
		}
		if endpoint != "" {
			if offer, err := s.registry.CreateOffer(paired.CreateOfferRequest{
				Scope:               scope,
				Reach:               reach,
				EmbeddedTailnet:     embedded,
				GrantDesktopControl: opts.GrantDesktopControl,
			}, endpoint, pubB64, desc); err == nil {
				pairingURL = offer.PairingURL
			}
		}
	}
	if opts.RecipeJSON {
		payload := map[string]any{
			"type":               "orca_recipe_ready",
			"schemaVersion":      1,
			"runtimeId":          s.id,
			"endpoint":           endpointNow,
			"boundEndpoint":      boundNow,
			"advertisedEndpoint": advNow,
			"projectRoot":        opts.ProjectRoot,
			"pairingUrl":         pairingURL,
		}
		return json.NewEncoder(w).Encode(payload)
	}
	if opts.HumanReadiness {
		_, err := fmt.Fprintf(w, "Orca server ready (%s) at %s\n", BuildVersion, advNow)
		if err == nil && pairingURL != "" {
			_, err = fmt.Fprintf(w, "Pairing URL: %s\n", pairingURL)
		}
		return err
	}
	return json.NewEncoder(w).Encode(orcad.Readiness{
		Type:               "orca_server_ready",
		SchemaVersion:      1,
		RuntimeID:          s.id,
		Endpoint:           endpointNow,
		BoundEndpoint:      boundNow,
		AdvertisedEndpoint: advNow,
		Health: &orcad.OrcadHealth{
			PID:            pid,
			BuildVersion:   BuildVersion,
			TerminalDaemon: daemonHealth,
		},
	})
}

func (s *runtimeServer) dispatch(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError) {
	// A look-around run's token is answered only for reads (P12), whatever the method.
	if rpcErr := s.readOnlyRunRefusal(req); rpcErr != nil {
		return nil, rpcErr
	}
	if strings.HasPrefix(req.Method, "window.") || req.Method == "desktop.openMobilePairing" {
		if principal != nil {
			return nil, rpcError("forbidden", "Window ownership RPCs are restricted to local callers")
		}
		switch req.Method {
		case "window.list", "window.focus", "desktop.openMobilePairing":
			return s.desktopWindow(ctx, req)
		default:
			return nil, rpcError("unsupported_capability", "This desktop only supports the main window")
		}
	}
	if req.Method == "status.get" {
		return s.buildRuntimeStatus(principal, req.Params), nil
	}
	if strings.HasPrefix(req.Method, "notifications.") {
		return s.dispatchMobileNotifications(ctx, principal, req)
	}
	if strings.HasPrefix(req.Method, "gorca.debug.") {
		return s.dispatchDebug(ctx, principal, req)
	}
	if out, rpcErr, handled := s.dispatchPairedSelfAndMobileExtras(ctx, principal, req); handled {
		return out, rpcErr
	}
	if canon, rpcErr := s.catalog.canonicalizeWorktreeParam(ctx, req); rpcErr != nil {
		return nil, rpcErr
	} else {
		req = canon
	}
	switch req.Method {
	case "profile.discoverRoots", "profile.previewImport", "profile.quitSourceOrca", "profile.runImport", "profile.startFresh", "profile.list", "profile.setActive":
		out, err := s.catalog.dispatchProfile(ctx, req)
		if err == nil && s.cloudRelay != nil && req.Method == "profile.setActive" {
			s.cloudRelay.Stop()
		}
		return out, err
	case "settings.get", "settings.update":
		if req.Method == "settings.update" {
			var patch map[string]json.RawMessage
			if json.Unmarshal(req.Params, &patch) == nil {
				if patch["botCodeWork"] != nil || patch["botQuestions"] != nil || patch["botWorkIntro"] != nil {
					if err := s.validateBotWorkPatch(ctx, req.Params, patch); err != nil {
						return nil, botsRPCError(err)
					}
				}
				_, hasDef := patch["agentPermissionDefault"]
				_, hasOver := patch["agentPermissionOverrides"]
				if hasDef || hasOver {
					if err := s.botPermissionOwnerCall(ctx, req.Params); err != nil {
						return nil, botsRPCError(err)
					}
				}
			}
		}
		out, err := s.catalog.dispatchSettings(ctx, req)
		if err == nil && req.Method == "settings.update" {
			go s.syncDefaultBotPermissions(context.WithoutCancel(ctx))
		}
		return out, err
	case "repo.add", "repo.rm", "folderWorkspace.create", "folderWorkspace.add", "folderWorkspace.openOrAdd", "folderWorkspace.delete", "folderWorkspace.remove":
		return s.dispatchCatalogRegistration(ctx, req)
	case "repo.update", "repo.setHidden", "repo.setBaseRef", "folderWorkspace.update":
		out, rpcErr, _ := s.catalog.dispatchWorkspaceExtras(ctx, req)
		if rpcErr == nil {
			result := out.(map[string]any)
			repo, _ := result["repo"].(map[string]json.RawMessage)
			folder, _ := result["folder"].(map[string]json.RawMessage)
			if f, ok := result["folderWorkspace"].(map[string]json.RawMessage); ok && f != nil {
				folder = f // Orca's answer shape.
			}
			if repo != nil || folder != nil {
				s.emitReposChanged()
			}
		}
		return out, rpcErr
	case "worktree.create":
		out, rpcErr, _ := s.catalog.dispatchWorkspaceExtras(ctx, req)
		if rpcErr == nil {
			result := out.(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
			var source struct {
				CLI *struct{} `json:"cliProvenanceRequest"`
			}
			_ = json.Unmarshal(req.Params, &source)
			creator := &orcarpc.WorkspaceProvenance{Kind: "host"}
			if principal != nil && principal.DeviceID != "" {
				creator = &orcarpc.WorkspaceProvenance{Kind: "paired-device", DeviceID: principal.DeviceID}
			}
			fields := map[string]json.RawMessage{"creatorProvenance": mustJSON(creator)}
			result.CreatorProvenance = creator
			if source.CLI != nil {
				result.CLIProvenance = &orcarpc.WorkspaceProvenance{Kind: "created-by-cli", CreatedAt: time.Now().UnixMilli()}
				fields["cliProvenance"] = mustJSON(result.CLIProvenance)
			}
			if _, metaErr := s.catalog.patchWorkspace(ctx, result.ID, fields, true); metaErr != nil {
				out.(map[string]any)["provenanceError"] = metaErr
			} else {
				out.(map[string]any)["worktree"] = result
			}
			s.emitWorktreesChanged(result.RepoID)
			if launched, launchErr := s.launchCreatedWorktreeAgent(ctx, req.Params, result); launchErr != nil {
				out.(map[string]any)["agentLaunchError"] = launchErr
			} else if launched != nil {
				out.(map[string]any)["agent"] = launched
			}
		}
		return out, rpcErr
	case "worktree.rm":
		// The removal handler and resolver each unwrap an id: prefix.
		if strings.HasPrefix(strings.TrimPrefix(catalogWorktreeSelector(req.Params), "id:"), "folder:") {
			return s.dispatchCatalogRegistration(ctx, req)
		}
		out, rpcErr, _ := s.catalog.dispatchWorkspaceExtras(ctx, req)
		if rpcErr == nil {
			id := out.(map[string]any)["worktreeId"].(string)
			repoID, _, _, _ := workspace.SplitWorktreeID(id)
			s.emitWorktreesChanged(repoID)
		}
		return out, rpcErr
	case "worktree.archive", "worktree.restore", "worktree.set":
		out, rpcErr := s.catalog.dispatch(withRPCPrincipal(ctx, principal), req)
		if rpcErr == nil {
			if repoID, _, _, ok := workspace.SplitWorktreeID(catalogWorktreeSelector(req.Params)); ok {
				s.emitWorktreesChanged(repoID)
			}
		}
		return out, rpcErr
	case "repo.list", "worktree.list", "worktree.detectedList", "worktree.show", "worktree.activate":
		return s.catalog.dispatch(ctx, req)
	case "session.tabs.list", "session.tabs.listAll", "session.tabs.activate", "session.tabs.close", "session.tabs.closeLifecycle", "session.tabs.createTerminal", "session.tabs.createBrowser", "session.tabs.updateBrowser", "session.tabs.openFile":
		return s.catalog.dispatchTabsCtx(ctx, req)
	case "files.read", "files.readDir", "files.write", "files.writeIfUnchanged", "files.createFile", "files.createDir", "files.searchPaths", "files.resolveTerminalPath":
		if rpcErr := s.authorizeBotFileWrite(ctx, req.Method, req.Params); rpcErr != nil {
			return nil, rpcErr
		}
		out, rpcErr := s.catalog.dispatchFiles(ctx, principal, req)
		if rpcErr == nil {
			if syncErr := s.syncOwnerMemoryFileWrite(ctx, req.Method, req.Params, out); syncErr != nil {
				return nil, syncErr
			}
		}
		return out, rpcErr
	case "files.watch", "files.unwatch":
		return nil, rpcError("runtime_error", req.Method+" requires a streaming WebSocket session")
	case "git.status":
		return s.catalog.dispatchGitStatus(ctx, req)
	case "terminal.close":
		return s.closeOwnedTerminal(ctx, principal, req)
	case "terminal.create", "terminal.list", "terminal.show", "terminal.send", "terminal.resize", "terminal.read", "terminal.wait":
		return s.terminal.dispatch(ctx, principal, req, s.catalog)
	case "terminal.multiplex", "terminal.subscribe", "session.tabs.subscribe", "session.tabs.subscribeAll", "runtime.clientEvents.subscribe":
		return nil, rpcError("runtime_error", req.Method+" requires a streaming WebSocket session")
	case "runtime.clientCapabilities.update", "terminal.unsubscribe":
		return map[string]any{"ok": true}, nil
	}

	if strings.HasPrefix(req.Method, "clipboard.") && s.clipboard != nil {
		out, rpcErr := s.clipboard.dispatch(principal, req)
		return out, rpcErr
	}
	if out, rpcErr, handled := s.catalog.dispatchFilesExtra(ctx, principal, req); handled {
		return out, rpcErr
	}
	if out, rpcErr, handled := s.catalog.dispatchGitExtra(ctx, principal, req); handled {
		return out, rpcErr
	}
	if out, rpcErr, handled := s.catalog.dispatchWorkspaceExtras(ctx, req); handled {
		return out, rpcErr
	}
	if out, rpcErr, handled := s.dispatchOrchestration(ctx, principal, req); handled {
		return out, rpcErr
	}
	if s.agentSessions != nil {
		if out, rpcErr, handled := s.agentSessions.dispatch(ctx, principal, req); handled {
			return out, rpcErr
		}
	}
	if out, rpcErr, handled := s.dispatchRemainingDomains(ctx, principal, req); handled {
		return out, rpcErr
	}
	if _, known := referenceRPCDelta[req.Method]; known {
		return nil, rpcError("unsupported_capability", req.Method+" is unavailable on this host")
	}
	return nil, rpcError("method_not_found", "Unknown method: "+req.Method)
}

func catalogWorktreeSelector(params json.RawMessage) string {
	var p struct {
		Worktree string `json:"worktree"`
	}
	_ = json.Unmarshal(params, &p)
	return strings.TrimPrefix(strings.TrimSpace(p.Worktree), "id:")
}

func (s *runtimeServer) dispatchCatalogRegistration(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	// Registration and removal can return success without changing the catalog.
	// Serialize the registration steps so a concurrent retry cannot publish
	// another request's change. Git init and clone run before registration.
	s.catalogRegistrationMu.Lock()
	defer s.catalogRegistrationMu.Unlock()

	before := s.catalog.currentWorkspace()
	var out any
	var rpcErr *orcarpc.RPCError
	switch req.Method {
	case "repo.add", "repo.rm":
		out, rpcErr = s.catalog.dispatch(ctx, req)
	default:
		out, rpcErr, _ = s.catalog.dispatchWorkspaceExtras(ctx, req)
	}
	if rpcErr == nil {
		after := s.catalog.currentWorkspace()
		if after.ProfileID == before.ProfileID &&
			(len(after.Repos) != len(before.Repos) || len(after.FolderWorkspaces) != len(before.FolderWorkspaces)) {
			s.emitReposChanged()
		}
	}
	return out, rpcErr
}

// computerName is the name this computer's owner gave it (Orca's runtime-machine-name): macOS's
// ComputerName; the hostname elsewhere, or when that lookup fails.
var computerName = sync.OnceValue(func() string {
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
		defer cancel()
		out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--get", "ComputerName").Output()
		if name := strings.TrimSpace(string(out)); err == nil && name != "" {
			return name
		}
	}
	host, _ := os.Hostname()
	return host
})

func statusPlatformName() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

func rpcError(code, message string) *orcarpc.RPCError {
	return &orcarpc.RPCError{Code: code, Message: message}
}

// PrepareDevProfile validates or creates the profile before the dev launcher
// opens its log. Only an empty directory or known startup logs may precede the marker.
func PrepareDevProfile(root, source string) (string, error) {
	if err := orcad.CheckDevProfile(root); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(root), 0o700); err != nil {
		return "", fmt.Errorf("create profile parent: %w", err)
	}
	return prepareCandidateRoot(root, source, true)
}

func candidateRoot(root, source string) (string, error) {
	return prepareCandidateRoot(root, source, false)
}

func prepareCandidateRoot(root, source string, dev bool) (string, error) {
	if root == "" {
		return "", errors.New("orcad: candidate profile path is required")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(root))
	if err != nil {
		return "", fmt.Errorf("orcad: candidate parent must exist: %w", err)
	}
	root = filepath.Join(parent, filepath.Base(root))
	if strings.TrimSpace(source) != "" {
		resolvedSrc, sErr := filepath.EvalSymlinks(source)
		if sErr != nil {
			return "", sErr
		}
		resolvedSrc, sErr = filepath.Abs(resolvedSrc)
		if sErr != nil {
			return "", sErr
		}
		if pathsOverlap(root, resolvedSrc) || pathsOverlap(resolvedSrc, root) {
			return "", errors.New("orcad: candidate must not overlap the Orca profile")
		}
	} else if roots, _, dErr := profile.DiscoverOrcaRoots(""); dErr == nil {
		for _, r := range roots {
			if pathsOverlap(root, r.Path) || pathsOverlap(r.Path, root) {
				return "", errors.New("orcad: candidate must not overlap an installed Orca profile")
			}
		}
	}
	created := false
	if _, statErr := os.Lstat(root); errors.Is(statErr, os.ErrNotExist) {
		created = true
	}
	if dev && !created {
		_, markerErr := os.Lstat(filepath.Join(root, ".gorca-go-orcad"))
		if errors.Is(markerErr, os.ErrNotExist) {
			// Older cold launches could create only these logs before the daemon started.
			entries, err := os.ReadDir(root)
			if err != nil {
				return "", err
			}
			for _, entry := range entries {
				name := strings.TrimSuffix(entry.Name(), ".1")
				if !entry.Type().IsRegular() || (name != orcad.OrcadLogFile && name != orcad.DesktopLogFile) {
					return "", errors.New("unrecognized dev profile contents; choose an empty GORCA_DEV_PROFILE")
				}
			}
			created = true
		}
	}
	if err := orcad.EnsurePrivateDir(root); err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		return "", errors.New("orcad: candidate profile must be a private, non-symlink directory")
	}
	marker := filepath.Join(root, ".gorca-go-orcad")
	if created {
		if err := orcad.WritePrivateFileAtomic(marker, []byte("gorca-go-orcad\n")); err != nil {
			return "", err
		}
	} else {
		info, err := os.Lstat(marker)
		if err != nil || !info.Mode().IsRegular() {
			return "", errors.New("orcad: existing directory is not a Gorca Go candidate profile")
		}
	}
	return root, nil
}

func pathsOverlap(dir, other string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		dir, other = strings.ToLower(dir), strings.ToLower(other)
	}
	rel, err := filepath.Rel(dir, other)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// requestStop asks Run to return, and logs why: every path here exits cleanly
// and silently, so without this an Orcad that stopped looks like it vanished.
func (s *runtimeServer) requestStop(reason string, fields map[string]any) {
	entry := map[string]any{"event": "stop", "pid": os.Getpid(), "reason": reason}
	for k, v := range fields {
		entry[k] = v
	}
	s.logDiag("lifecycle", entry)
	if s.stopDetected == nil {
		return
	}
	select {
	case s.stopDetected <- struct{}{}:
	default:
	}
}
