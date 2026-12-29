package gorcadcmd

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/macosperm"
	"github.com/dacsang97/gorca/internal/orcacli"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcadserver/watcher"
	"github.com/dacsang97/gorca/internal/orcahelpers"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/sshhost"
)

func Main(development bool) {
	signal.Ignore(syscall.SIGPIPE)
	orcad.RaiseNofileLimit()

	// ssh starts this program for each question it asks while it signs in to a host.
	if code, handled := sshhost.RunAskpass(os.Args, os.Stdout); handled {
		os.Exit(code)
	}

	selfExe, _ := os.Executable()
	if selfExe != "" && !(len(os.Args) > 1 && os.Args[1] == "--ns-dev") && orcacli.ShouldRunAsCLI(selfExe) {
		if development || os.Getenv("GORCA_CLI_COMMAND") == "gorca-dev" {
			os.Exit(orcacli.DevMain())
		}
		os.Exit(orcacli.Main())
	}

	// Fast-path macOS TCC permission probe (`--permission-probe <accessibility|screen-recording>`).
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

	// The per-user Windows installer invokes this before launching the UI.
	if len(os.Args) == 2 && os.Args[1] == "--install-orca-helpers" {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		manager, err := orcahelpers.New()
		if err == nil {
			_, err = manager.Ensure(ctx)
		}
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "install Orca helpers: %v\n", err)
			os.Exit(1)
		}
		return
	}
	// Fast-path managed agent command-hook helper (`--gorca-agent-hook <codex|claude|antigravity>`).
	if len(os.Args) >= 3 && (os.Args[1] == "--gorca-agent-hook" || os.Args[1] == "-gorca-agent-hook") {
		os.Exit(agenthooks.RunCLIHelper(os.Args[2], os.Stdin, os.Stdout))
	}

	// A connection from another computer over SSH has this host start its server.
	if len(os.Args) >= 2 && os.Args[1] == sshhost.ServeFlag {
		os.Exit(sshhost.ServeMain(os.Args[2:], os.Stdout))
	}

	// Fast-path detached PTY daemon worker (`--pty-daemon-worker <dir> --pty-host <bin>`).
	if workerDir, workerPty, workerNonce, ok := parsePtyWorkerArgs(os.Args[1:]); ok {
		orcadserver.ScrubInheritedOrcaEnv()
		os.Exit(ptyhost.RunDaemonWorker(workerDir, workerPty, workerNonce))
	}

	// Fast-path detached structured agent relay worker (`--agent-relay-worker <dir>`).
	for i := 1; i < len(os.Args); i++ {
		arg := os.Args[i]
		dir, inline := strings.CutPrefix(arg, "--agent-relay-worker=")
		if (arg == "--agent-relay-worker" || arg == "-agent-relay-worker") && i+1 < len(os.Args) {
			dir = os.Args[i+1]
		} else if !inline || dir == "" {
			continue
		}
		orcadserver.ScrubInheritedOrcaEnv()
		if err := orcadserver.RunAgentRelayWorker(dir); err != nil {
			fmt.Fprintf(os.Stderr, "gorcad relay worker: %v\n", err)
			os.Exit(1)
		}
		return
	}

	defaultProfile := orcad.ProfileOverride()
	if defaultProfile == "" {
		defaultProfile, _ = orcad.ProductionRuntimeProfile()
	}

	fs := flag.NewFlagSet("gorcad", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	profileDir := fs.String("data-dir", defaultProfile, "separate private Gorca candidate profile")
	ptyBinary := fs.String("pty-host", os.Getenv("GORCA_RUST_PTY_BIN"), "verified Rust terminal host executable")
	watcherBinary := fs.String("file-watcher", os.Getenv("GORCA_RUST_WATCHER_BIN"), "verified Rust file watcher executable")
	cliBinary := fs.String("gorca-cli", orcad.CLIBinaryOverride(), "explicit GOrca CLI executable")
	fs.StringVar(cliBinary, "orca-cli", *cliBinary, "legacy alias for --gorca-cli")
	helperGeneration := fs.String("helper-generation", "", "managed Orca helper installation identifier")
	source := fs.String("import-orca", "", "Orca profile root for one-time migration (ignored once candidate migration is committed)")
	allowDeferred := fs.Bool("allow-deferred-import", false, "start RPC server in migration-pending mode if source Orca is busy or ambiguous")
	emptyProfile := fs.Bool("empty-profile", false, "start a new profile empty instead of taking over an installed Orca's")
	parallelDev := fs.Bool("parallel-dev-snapshot", os.Getenv("GORCA_PARALLEL_DEV_SNAPSHOT") == "1", "read source snapshot without exclusive maintenance fence (dev only)")
	confirmCutover := fs.Bool("confirm-cutover", false, "hand off paired host identity & devices during migration with sealed rollback backup")
	rollbackCutover := fs.Bool("rollback-cutover", false, "restore source Orca host identity & cloud sessions from sealed cutover rollback backup")
	listRemotes := fs.Bool("list-remotes", false, "list saved server links without revealing credentials")
	nsDev := fs.Bool("ns-dev", development, "run against the shared ns dev profile and staged native helpers")

	// All 24 upstream shipped `orcad` flags:
	showHelp := fs.Bool("help", false, "print usage and exit")
	showHelpShort := fs.Bool("h", false, "print usage and exit")
	showVersion := fs.Bool("version", false, "print server version and exit")
	showVersionShort := fs.Bool("v", false, "print server version and exit")
	bindHost := fs.String("bind", "", "explicit WebSocket bind address (e.g. 127.0.0.1, 0.0.0.0, or Tailscale IP)")
	port := fs.Int("port", 0, "explicit WebSocket port (>0 pins exact port; 0 uses fallback/6768/6770..6799 ladder)")
	pairingAddr := fs.String("pairing-address", "", "explicit advertised IP/host for pairing offers")
	allowPublic := fs.Bool("allow-public", false, "admit public TCP source addresses on WebSocket listener")
	refusePublic := fs.Bool("refuse-public", false, "strictly refuse public TCP source addresses on WebSocket listener")
	fs.Bool("json", false, "emit machine-readable JSON readiness output")
	noPairing := fs.Bool("no-pairing", false, "do not generate an automatic startup pairing offer")
	mobilePairing := fs.Bool("mobile-pairing", false, "generate a mobile pairing offer on startup")
	grantDesktop := fs.Bool("grant-desktop-control", false, "grant desktop-control capability on startup runtime pairing offer")
	recipeJSON := fs.Bool("recipe-json", false, "emit recipe VM readiness JSON line (requires --project-root)")
	projectRoot := fs.String("project-root", "", "initial project directory to register on startup")
	webClientRoot := fs.String("web-client-root", "", "directory of static web client assets to serve over HTTP")
	reclaimStaleLock := fs.Bool("reclaim-stale-lock", false, "reclaim a stale dead-process orcad.lock and exit")
	nativePreflight := fs.Bool("orcad-native-preflight", false, "verify native helper availability and exit")
	startupPreflight := fs.Bool("orcad-startup-preflight", false, "verify orcad startup prerequisites and exit")
	profilePreflight := fs.Bool("orcad-profile-state-preflight", false, "verify profile SQLite state readability and exit")
	smokeLoadCheck := fs.Bool("orcad-smoke-load-check", false, "verify pure-Go orcad binary load health and exit")
	providerLoadCheck := fs.Bool("orcad-structured-provider-load-check", false, "verify structured agent session subsystem load health and exit")
	completeManagedStop := fs.Bool("complete-managed-stop", false, "signal graceful stop marker for profile and exit")
	cancelManagedStop := fs.Bool("cancel-managed-stop", false, "remove pending stop marker for profile and exit")
	fs.Bool("windows-breakaway-launch", false, "accepted compatibility flag for Windows breakaway spawn")
	ensureWinFirewall := fs.Bool("ensure-windows-firewall", false, "ensure Private/Domain Windows Firewall rule for this orcad.exe and exit")

	if !validateRawPortFlag(os.Args[1:]) {
		fmt.Fprintln(os.Stderr, "gorcad: --port expects an integer 0-65535")
		os.Exit(orcad.ExitCodeConfiguration)
	}
	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(orcad.ExitCodeConfiguration)
	}
	if development && !*nsDev {
		fmt.Fprintln(os.Stderr, "gorcad-dev requires dev mode")
		os.Exit(orcad.ExitCodeConfiguration)
	}
	if *nsDev {
		dir, err := orcad.DevRuntimeProfile()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(orcad.ExitCodeConfiguration)
		}
		for _, key := range []string{"GORCA_PROFILE", "GORCA_USER_DATA_PATH", "GORCA_USER_DATA", "GORCA_GO_ORCAD_PROFILE", "ORCA_USER_DATA_PATH", "ORCA_USER_DATA", "GORCA_ORCAD_BIN", "GORCA_ORCA_CLI_BIN", "GORCA_DAEMON_BIN", "GORCA_CLI_BIN"} {
			_ = os.Unsetenv(key)
		}
		*profileDir = dir
	}
	var explicitBind, explicitAllowPublic, explicitRefusePublic bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "bind":
			explicitBind = true
		case "allow-public":
			explicitAllowPublic = true
		case "refuse-public":
			explicitRefusePublic = true
		}
	})
	if *port < 0 || *port > 65535 {
		fmt.Fprintln(os.Stderr, "gorcad: --port expects an integer 0-65535")
		os.Exit(orcad.ExitCodeConfiguration)
	}

	if *showHelp || *showHelpShort {
		fs.SetOutput(os.Stdout)
		fmt.Fprintln(os.Stdout, "Usage: gorcad [options]")
		fs.PrintDefaults()
		return
	}
	if *showVersion || *showVersionShort {
		fmt.Fprintln(os.Stdout, orcadserver.BuildVersion)
		return
	}

	// Handle preflight / load-check one-shot flags before scrubbing or locking.
	if *smokeLoadCheck || *providerLoadCheck || *nativePreflight || *startupPreflight || *profilePreflight {
		mode := "smoke-load-check"
		switch {
		case *providerLoadCheck:
			mode = "structured-provider-load-check"
		case *nativePreflight:
			mode = "native-preflight"
		case *startupPreflight:
			mode = "startup-preflight"
		case *profilePreflight:
			mode = "profile-state-preflight"
		}
		if *nativePreflight && *ptyBinary != "" && *ptyBinary != ptyhost.NativePTYBinarySentinel {
			if st, err := os.Stat(*ptyBinary); err != nil || st.IsDir() {
				fmt.Fprintf(os.Stderr, "gorcad: native preflight pty-host missing: %s\n", *ptyBinary)
				os.Exit(1)
			}
		}
		if *profilePreflight && *profileDir != "" && profile.HasCommittedMigration(*profileDir) {
			if _, err := profile.OpenCandidateStore(context.Background(), *profileDir); err != nil {
				fmt.Fprintf(os.Stderr, "gorcad: profile-state preflight failed: %v\n", err)
				os.Exit(1)
			}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok":      true,
			"mode":    mode,
			"version": orcadserver.BuildVersion,
		})
		return
	}

	if *completeManagedStop || *cancelManagedStop {
		if *profileDir == "" {
			fmt.Fprintln(os.Stderr, "gorcad: -data-dir or GORCA_PROFILE is required")
			os.Exit(orcad.ExitCodeConfiguration)
		}
		if *cancelManagedStop {
			_ = os.Remove(orcad.StopRequestPath(*profileDir))
		} else if err := orcad.CompleteManagedStop(context.Background(), *profileDir, 5*time.Second); err != nil {
			fmt.Fprintf(os.Stderr, "gorcad: managed stop: %v\n", err)
			os.Exit(1)
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": true})
		return
	}

	if *reclaimStaleLock {
		if *profileDir == "" {
			fmt.Fprintln(os.Stderr, "gorcad: -data-dir or GORCA_PROFILE is required")
			os.Exit(orcad.ExitCodeConfiguration)
		}
		lk, err := orcad.AcquireOrcadInstanceLock(*profileDir, orcadserver.BuildVersion)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gorcad: %v\n", err)
			os.Exit(orcad.ExitCodeConfiguration)
		}
		_ = lk.Close()
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": true, "reclaimed": true})
		return
	}

	if *ensureWinFirewall {
		if selfExe == "" {
			fmt.Fprintln(os.Stderr, "gorcad: could not resolve executable path for --ensure-windows-firewall")
			os.Exit(1)
		}
		fwPort := *port
		if fwPort <= 0 {
			fwPort = paired.DefaultOrcaWSPort
		}
		spec, fwErr := orcad.EnsureWindowsPrivateFirewallRule(context.Background(), selfExe, fwPort)
		if fwErr != nil {
			fmt.Fprintf(os.Stderr, "gorcad: %v\n", fwErr)
			os.Exit(1)
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": true, "rule": spec})
		return
	}

	if *rollbackCutover {
		if *profileDir == "" {
			fmt.Fprintln(os.Stderr, "gorcad: -data-dir is required for -rollback-cutover")
			os.Exit(orcad.ExitCodeConfiguration)
		}
		if err := profile.RollbackSourceCutover(context.Background(), *profileDir, *source); err != nil {
			fmt.Fprintf(os.Stderr, "gorcad: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(`{"ok":true}`)
		return
	}

	if *listRemotes {
		src := *source
		if src == "" && *profileDir != "" && profile.HasCommittedMigration(*profileDir) {
			src = *profileDir
		}
		if src == "" {
			var err error
			src, err = orcad.ResolveUserDataDir()
			if err != nil {
				fmt.Fprintf(os.Stderr, "gorcad: %v\n", err)
				os.Exit(orcad.ExitCodeConfiguration)
			}
		}
		catalog, err := orcarpc.ReadSavedRemoteCatalog(src)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gorcad: %v\n", err)
			os.Exit(1)
		}
		if err := json.NewEncoder(os.Stdout).Encode(catalog.Summaries()); err != nil {
			fmt.Fprintf(os.Stderr, "gorcad: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Validate conflicting flags matching upstream `serve-option-validation.ts`.
	if *allowPublic && *refusePublic {
		fmt.Fprintln(os.Stderr, "gorcad: --allow-public and --refuse-public are mutually exclusive")
		os.Exit(orcad.ExitCodeConfiguration)
	}
	if *noPairing && (*mobilePairing || *grantDesktop) {
		fmt.Fprintln(os.Stderr, "gorcad: --no-pairing cannot be combined with --mobile-pairing or --grant-desktop-control")
		os.Exit(orcad.ExitCodeConfiguration)
	}
	if *recipeJSON && strings.TrimSpace(*projectRoot) == "" {
		fmt.Fprintln(os.Stderr, "gorcad: --recipe-json requires --project-root")
		os.Exit(orcad.ExitCodeConfiguration)
	}
	if *profileDir == "" && !*nsDev {
		fmt.Fprintln(os.Stderr, "gorcad: -data-dir or GORCA_PROFILE is required")
		os.Exit(orcad.ExitCodeConfiguration)
	}

	var stopLogCopy func()
	if *nsDev {
		dir, err := orcadserver.PrepareDevProfile(*profileDir, *source)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gorcad ns dev: %v\n", err)
			os.Exit(orcad.ExitCodeConfiguration)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		setupCtx, cancelSetup := context.WithTimeout(ctx, 2*time.Minute)
		manager, err := orcahelpers.New()
		var helpers orcahelpers.Set
		if err == nil {
			helpers, err = manager.Ensure(setupCtx)
		}
		cancelSetup()
		if err != nil {
			stop()
			fmt.Fprintf(os.Stderr, "gorcad ns dev: install Orca helpers: %v\n", err)
			os.Exit(orcad.ExitCodeConfiguration)
		}
		if retired, rErr := orcad.RetireDetachedOrcadIfPresent(ctx, dir); rErr != nil {
			fmt.Fprintf(os.Stderr, "gorcad ns dev: %v\n", rErr)
		} else if retired {
			fmt.Fprintf(os.Stderr, "gorcad ns dev: retired leftover detached orcad on %s\n", dir)
		}
		stop()
		*profileDir, *allowDeferred, *noPairing = dir, true, true
		// Naspeed shows Orcad's output in its terminal; keep a copy in the
		// profile so `orca debug` can read it like a packaged log.
		if stopTee, tErr := orcad.TeeStderrToLog(filepath.Join(dir, orcad.OrcadLogFile)); tErr != nil {
			fmt.Fprintf(os.Stderr, "gorcad ns dev: keep log copy: %v\n", tErr)
		} else {
			stopLogCopy = stopTee
		}
		ptyBin := ptyhost.NativePTYBinarySentinel
		if os.Getenv("GORCA_LEGACY_PTY_BRIDGE") == "1" && helpers.PtyHost != "" {
			ptyBin = helpers.PtyHost
		}
		watchBin := watcher.NativeWatcherSentinel
		if os.Getenv("GORCA_LEGACY_WATCHER") == "1" && helpers.Sidecar != "" {
			watchBin = helpers.Sidecar
		}
		*ptyBinary, *watcherBinary, *cliBinary = ptyBin, watchBin, selfExe
		if helpers.WebRoot != "" {
			*helperGeneration = filepath.Base(filepath.Dir(helpers.WebRoot))
		} else if helpers.PtyHost != "" {
			*helperGeneration = filepath.Base(filepath.Dir(helpers.PtyHost))
		}
		if *webClientRoot == "" {
			*webClientRoot = helpers.WebRoot
		}
		// Match Supervisor.startGoCompanion: leave *bindHost unpinned when --bind was not explicitly
		// supplied so DynamicListener.WidenToNetwork() + SourceAdmissionGuard serve loopback, Tailscale,
		// and LAN routes without pinning exclusively to a single interface IP.
		if !explicitBind {
			*bindHost = ""
		}
		if !explicitAllowPublic && !explicitRefusePublic {
			*refusePublic = true
			*allowPublic = false
		}
	}

	orcadserver.ScrubInheritedOrcaEnv()
	// GOrca enrolls its own node via browser login, not credentials inherited
	// from the user's shell or another Tailscale application.
	for _, key := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CLIENT_SECRET", "TS_CLIENT_ID", "TS_ID_TOKEN", "TS_AUDIENCE", "TSNET_FORCE_LOGIN"} {
		_ = os.Unsetenv(key)
	}

	orcad.WriteLifecycleLine(os.Stderr, "start", map[string]any{"by": orcad.TraceCurrentProcess(0)})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		sig := <-signals
		orcad.WriteLifecycleLine(os.Stderr, "stop", map[string]any{"pid": os.Getpid(), "reason": "signal", "signal": sig.String()})
		stop()
	}()
	if *ptyBinary == "" && os.Getenv("GORCA_LEGACY_PTY_BRIDGE") != "1" {
		*ptyBinary = ptyhost.NativePTYBinarySentinel
	}
	if *watcherBinary == "" && os.Getenv("GORCA_LEGACY_WATCHER") != "1" {
		*watcherBinary = watcher.NativeWatcherSentinel
	}
	err := orcadserver.RunWithOptions(ctx, *profileDir, *source, *ptyBinary, *watcherBinary, os.Stdout, orcadserver.RunOptions{
		HelperGeneration:    *helperGeneration,
		AllowDeferredImport: *allowDeferred,
		InitEmptyDevProfile: *nsDev || *emptyProfile,
		NSDev:               *nsDev,
		ParallelDevSnapshot: *parallelDev,
		ConfirmCutover:      *confirmCutover,
		ReclaimStaleLock:    *reclaimStaleLock,
		PinnedBind:          *bindHost,
		PinnedPort:          *port,
		PairingAddress:      *pairingAddr,
		AllowPublic:         *allowPublic,
		RefusePublic:        *refusePublic,
		NoPairing:           *noPairing,
		MobilePairing:       *mobilePairing,
		GrantDesktopControl: *grantDesktop,
		RecipeJSON:          *recipeJSON,
		ProjectRoot:         *projectRoot,
		WebClientRoot:       *webClientRoot,
		OrcaCLIBinary:       *cliBinary,
		OrcadBinary:         selfExe,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "gorcad: %v\n", err)
	}
	if stopLogCopy != nil {
		stopLogCopy() // flush before os.Exit skips deferred calls
	}
	if err != nil {
		if errors.Is(err, orcad.ErrInstanceLockHeld) || errors.Is(err, orcadserver.ErrConfiguration) || errors.Is(err, paired.ErrPinnedPortUnavailable) {
			os.Exit(orcad.ExitCodeConfiguration)
		}
		os.Exit(1)
	}
}

func parsePtyWorkerArgs(args []string) (dir, ptyBin, nonce string, ok bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case (a == "--pty-daemon-worker" || a == "-pty-daemon-worker") && i+1 < len(args):
			dir = args[i+1]
			ok = true
			i++
		case strings.HasPrefix(a, "--pty-daemon-worker="):
			dir = strings.TrimPrefix(a, "--pty-daemon-worker=")
			ok = dir != ""
		case (a == "--pty-host" || a == "-pty-host") && i+1 < len(args):
			ptyBin = args[i+1]
			i++
		case strings.HasPrefix(a, "--pty-host="):
			ptyBin = strings.TrimPrefix(a, "--pty-host=")
		case (a == "--launch-nonce" || a == "-launch-nonce") && i+1 < len(args):
			nonce = args[i+1]
			i++
		case strings.HasPrefix(a, "--launch-nonce="):
			nonce = strings.TrimPrefix(a, "--launch-nonce=")
		}
	}
	return dir, ptyBin, nonce, ok
}

func validateRawPortFlag(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--port" || a == "-port" {
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return false
			}
			i++
			continue
		}
		if val, ok := strings.CutPrefix(a, "--port="); ok && strings.TrimSpace(val) == "" {
			return false
		}
		if val, ok := strings.CutPrefix(a, "-port="); ok && strings.TrimSpace(val) == "" {
			return false
		}
	}
	return true
}
