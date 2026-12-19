package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type cliBenchSummary struct {
	Case       string `json:"case"`
	Arm        string `json:"arm"`
	ExecTarget string `json:"execTarget"`
	ExecSHA256 string `json:"execSha256"`
	Samples    int    `json:"samples"`
	ColdUs     int64  `json:"coldUs"`
	P50Us      int64  `json:"p50Us"`
	P95Us      int64  `json:"p95Us"`
	P99Us      int64  `json:"p99Us"`
	PeakRSSKiB int64  `json:"peakRssKiB"`
	ExitCode   int    `json:"exitCode"`
}

func sha256FileHex(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "unreadable:" + err.Error()
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func inspectInstalledCLILauncherTarget(launcherPath string) (targetPath, targetSHA string) {
	if runtime.GOOS == "windows" {
		return launcherPath, sha256FileHex(launcherPath)
	}
	raw, err := os.ReadFile(launcherPath)
	if err != nil {
		return launcherPath, "unreadable:" + err.Error()
	}
	re := regexp.MustCompile(`exec '([^']+)'`)
	m := re.FindStringSubmatch(string(raw))
	if len(m) == 2 {
		return m[1], sha256FileHex(m[1])
	}
	return launcherPath, sha256FileHex(launcherPath)
}

func runCLIBenchCase(
	t *testing.T,
	caseName, arm, binPath, execTarget, execSHA string,
	args, env []string,
	stdinPayload []byte,
	samples int,
) cliBenchSummary {
	t.Helper()
	durs := make([]int64, 0, samples)
	var coldUs, maxRSS int64
	var lastExit int
	for i := 0; i < samples+1; i++ {
		cmd := exec.Command(binPath, args...)
		cmd.Env = env
		if stdinPayload != nil {
			cmd.Stdin = bytes.NewReader(stdinPayload)
		}
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		start := time.Now()
		err := cmd.Run()
		durUs := time.Since(start).Microseconds()
		exitCode := 0
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				exitCode = ee.ExitCode()
			} else {
				t.Fatalf("%s (%s) exec failed: %v", caseName, arm, err)
			}
		}
		lastExit = exitCode
		if rss := childPeakRSSBytes(cmd.ProcessState); rss > maxRSS {
			maxRSS = rss
		}
		if i == 0 {
			coldUs = durUs
			continue
		}
		durs = append(durs, durUs)
	}
	slices.Sort(durs)
	return cliBenchSummary{
		Case:       caseName,
		Arm:        arm,
		ExecTarget: filepath.Base(execTarget),
		ExecSHA256: execSHA,
		Samples:    len(durs),
		ColdUs:     coldUs,
		P50Us:      durs[len(durs)/2],
		P95Us:      durs[(len(durs)*95)/100],
		P99Us:      durs[len(durs)-1],
		PeakRSSKiB: maxRSS / 1024,
		ExitCode:   lastExit,
	}
}

type rttCountingProxy struct {
	ln        net.Listener
	target    string
	oneWay    time.Duration
	txBytes   atomic.Int64
	rxBytes   atomic.Int64
	closeOnce chan struct{}
}

func startRTTCountingProxy(t *testing.T, targetEndpoint string, oneWayDelay time.Duration) (*rttCountingProxy, string) {
	t.Helper()
	u, err := url.Parse(targetEndpoint)
	if err != nil {
		t.Fatalf("parse endpoint %q: %v", targetEndpoint, err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	p := &rttCountingProxy{
		ln:        ln,
		target:    u.Host,
		oneWay:    oneWayDelay,
		closeOnce: make(chan struct{}),
	}
	t.Cleanup(func() {
		select {
		case <-p.closeOnce:
		default:
			close(p.closeOnce)
		}
		_ = ln.Close()
	})
	go func() {
		for {
			cConn, err := ln.Accept()
			if err != nil {
				return
			}
			sConn, err := net.DialTimeout("tcp", p.target, 3*time.Second)
			if err != nil {
				_ = cConn.Close()
				continue
			}
			pipe := func(dst, src net.Conn, counter *atomic.Int64) {
				defer dst.Close()
				defer src.Close()
				buf := make([]byte, 32*1024)
				for {
					n, rErr := src.Read(buf)
					if n > 0 {
						counter.Add(int64(n))
						if p.oneWay > 0 {
							time.Sleep(p.oneWay)
						}
						if _, wErr := dst.Write(buf[:n]); wErr != nil {
							return
						}
					}
					if rErr != nil {
						return
					}
				}
			}
			go pipe(sConn, cConn, &p.txBytes) // client -> server
			go pipe(cConn, sConn, &p.rxBytes) // server -> client
		}
	}()
	proxyURL := *u
	proxyURL.Host = ln.Addr().String()
	return p, proxyURL.String()
}

// TestPhase1BaselineAndABHarness executes the isolated Phase 1 runtime, transport, CLI launcher,
// and Mobile parity diagnostic suite on a clean disposable profile.
func TestPhase1BaselineAndABHarness(t *testing.T) {
	if os.Getenv("GORCA_RUN_PHASE1_HARNESS") != "1" {
		t.Skip("set GORCA_RUN_PHASE1_HARNESS=1 to run Phase 1 baseline/A-B harness")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	base := makeShortTempDir(t, "gp-p1-")
	resRoot := filepath.Join(base, "res")
	profileDir := filepath.Join(base, "profile")
	repoDir := filepath.Join(base, "repo")
	emptyOrca := filepath.Join(base, "empty-orca")
	_ = os.MkdirAll(repoDir, 0o755)
	runGitIn(t, ctx, repoDir, "init")
	_ = os.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("line-1\nline-2\nline-3\n"), 0o644)

	t.Setenv("HOME", base)
	t.Setenv("APPDATA", base)
	t.Setenv("ORCA_USER_DATA", emptyOrca)
	t.Setenv("ORCA_USER_DATA_PATH", profileDir)

	bundle := stageVerifiedNativeBundle(t, resRoot)
	orcadBundleSHA := sha256FileHex(bundle.OrcadBinary)
	orcaBundleSHA := sha256FileHex(bundle.OrcaCLIBinary)
	t.Logf("STAGED_BUNDLE orcad=%s (%s) orca=%s (%s)",
		bundle.OrcadBinary, orcadBundleSHA[:16], bundle.OrcaCLIBinary, orcaBundleSHA[:16])

	// Boot via production Supervisor (RequireSignedManifest: true, GoCompanion + ResolveHelpers)
	// to exercise the exact packaged launcher dispatch path!
	sup := orcad.NewSupervisor(orcad.SupervisorOptions{
		UserDataDir:           profileDir,
		GoCompanion:           bundle.OrcadBinary,
		RequireSignedManifest: true,
		BindMode:              orcad.BindModeLoopback,
		ResolveHelpers: func(context.Context) (orcad.NativeOrcadBundle, error) {
			return orcad.NativeOrcadBundle{
				PtyHostBinary: bundle.PtyHostBinary,
				WatcherBinary: bundle.WatcherBinary,
			}, nil
		},
		Probe: func(pCtx context.Context, meta *orcad.RuntimeMetadata) error {
			lc, err := orcarpc.NewLocalClientFromMetadata(meta)
			if err != nil {
				return err
			}
			defer lc.Close()
			var st orcarpc.StatusResult
			return lc.Call(pCtx, "status.get", map[string]any{}, &st)
		},
	})
	rtInfo, err := sup.Start(ctx)
	if err != nil {
		t.Fatalf("Supervisor.Start: %v", err)
	}
	defer func() {
		_ = sup.Stop()
		cCtx, cCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cCancel()
		_, _ = orcad.RetireDetachedOrcadIfPresent(cCtx, profileDir)
		if host, hErr := ptyhost.Start(cCtx, bundle.PtyHostBinary, filepath.Join(profileDir, "native-pty")); hErr == nil {
			_, _ = ptyhost.RetireIdle(cCtx, host, host.Identity())
			_ = host.Close()
		}
	}()

	lc, err := orcarpc.NewLocalClientFromMetadata(rtInfo.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	defer lc.Close()

	var addRepoRes map[string]any
	if err := lc.Call(ctx, "repo.add", map[string]any{"path": repoDir}, &addRepoRes); err != nil {
		t.Fatalf("repo.add: %v", err)
	}
	var wtList struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := lc.Call(ctx, "worktree.list", map[string]any{}, &wtList); err != nil || len(wtList.Worktrees) == 0 {
		t.Fatalf("worktree.list: %v", err)
	}
	wtID := wtList.Worktrees[0].ID

	// Inspect installed profile CLI launcher target after Supervisor dispatch!
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	installedLauncher := filepath.Join(profileDir, "cli", "gorca-bin", "gorca"+ext)
	launcherTarget, launcherTargetSHA := inspectInstalledCLILauncherTarget(installedLauncher)
	t.Logf("ACTIVE_RUNTIME pid=%d runtimeImageSha256=%s launcherTarget=%s launcherTargetSha256=%s matchesStandaloneOrca=%v",
		rtInfo.PID, rtInfo.Metadata.RuntimeImageSHA256, launcherTarget, launcherTargetSHA, launcherTargetSHA == orcaBundleSHA)

	// Set up paired runtime offers (for --pairing-code and saved-remote online + offline)
	grantCtrl := true
	rtOffer, err := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:               "runtime",
		Address:             "127.0.0.1",
		Reach:               "this-computer",
		GrantDesktopControl: &grantCtrl,
	})
	if err != nil || !rtOffer.Available {
		t.Fatalf("CreatePairingOffer(runtime): %v (%+v)", err, rtOffer)
	}
	rtCode := mustDecodeOfferCodeJSON(t, rtOffer.PairingURL)
	pubB64 := fmt.Sprint(rtCode["publicKeyB64"])

	rtOffer2, err := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "runtime",
		Address: "127.0.0.1",
		Reach:   "this-computer",
	})
	if err != nil || !rtOffer2.Available {
		t.Fatalf("CreatePairingOffer(runtime2): %v", err)
	}

	closedLn, _ := net.Listen("tcp", "127.0.0.1:0")
	closedAddr := closedLn.Addr().String()
	_ = closedLn.Close()

	envDoc, _ := json.Marshal(map[string]any{
		"version": 1,
		"environments": []map[string]any{
			{
				"id":                  "env_online",
				"name":                "OnlineBench",
				"source":              "manual",
				"pairedDeviceId":      rtCode["pairedDeviceId"],
				"createdAt":           1700000000000,
				"pairingRevision":     1,
				"preferredEndpointId": "ep_1",
				"endpoints": []map[string]any{{
					"id":           "ep_1",
					"kind":         "websocket",
					"endpoint":     rtCode["endpoint"],
					"deviceToken":  rtCode["deviceToken"],
					"publicKeyB64": pubB64,
				}},
			},
			{
				"id":                  "env_offline",
				"name":                "OfflineBench",
				"source":              "manual",
				"pairedDeviceId":      rtCode["pairedDeviceId"],
				"createdAt":           1700000000000,
				"pairingRevision":     1,
				"preferredEndpointId": "ep_off",
				"endpoints": []map[string]any{{
					"id":           "ep_off",
					"kind":         "websocket",
					"endpoint":     "ws://" + closedAddr,
					"deviceToken":  rtCode["deviceToken"],
					"publicKeyB64": pubB64,
				}},
			},
		},
	})
	sidecarDoc, _ := json.Marshal(map[string]any{
		"version": 1,
		"entries": map[string]any{
			"env_online": map[string]any{
				"binding": map[string]any{"createdAt": 1700000000000, "pairingRevision": 1, "preferredEndpointId": "ep_1"},
			},
			"env_offline": map[string]any{
				"binding": map[string]any{"createdAt": 1700000000000, "pairingRevision": 1, "preferredEndpointId": "ep_off"},
			},
		},
	})
	_ = os.WriteFile(filepath.Join(profileDir, "orca-environments.json"), envDoc, 0o600)
	_ = os.WriteFile(filepath.Join(profileDir, "orca-environment-sidecar.json"), sidecarDoc, 0o600)

	// Set up loopback agent-hook receiver + owner-only discovery file for `--gorca-agent-hook claude`
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hookSrv.Close()
	hookDiscPath := filepath.Join(base, "hook-discovery.json")
	hookDiscRaw, _ := json.Marshal(map[string]any{"endpoint": hookSrv.URL + "/hook"})
	_ = os.WriteFile(hookDiscPath, hookDiscRaw, 0o600)

	baseEnv := append(os.Environ(),
		"ORCA_USER_DATA_PATH="+profileDir,
		"GORCA_AGENT_HOOK_DISCOVERY="+hookDiscPath,
		"GORCA_AGENT_HOOK_CAP=cap_bench_token",
	)
	hookStdin := []byte(`{"hook_event_name":"UserPromptSubmit","prompt":"hello benchmark"}`)

	const samples = 21
	var cliResults []cliBenchSummary
	// Arm A: Installed profile launcher (<profile>/cli/gorca-bin/gorca)
	cliResults = append(cliResults,
		runCLIBenchCase(t, "--version", "installed-launcher", installedLauncher, launcherTarget, launcherTargetSHA, []string{"--version"}, baseEnv, nil, samples),
		runCLIBenchCase(t, "--help", "installed-launcher", installedLauncher, launcherTarget, launcherTargetSHA, []string{"--help"}, baseEnv, nil, samples),
		runCLIBenchCase(t, "agent-hook(claude)", "installed-launcher", installedLauncher, launcherTarget, launcherTargetSHA, []string{"--gorca-agent-hook", "claude"}, baseEnv, hookStdin, samples),
		runCLIBenchCase(t, "local:status--json", "installed-launcher", installedLauncher, launcherTarget, launcherTargetSHA, []string{"status", "--json"}, baseEnv, nil, samples),
		runCLIBenchCase(t, "pair-code:status--json", "installed-launcher", installedLauncher, launcherTarget, launcherTargetSHA, []string{"status", "--json", "--pairing-code", rtOffer2.PairingURL}, baseEnv, nil, 11),
		runCLIBenchCase(t, "saved-online:status--json", "installed-launcher", installedLauncher, launcherTarget, launcherTargetSHA, []string{"status", "--json", "--environment", "env_online"}, baseEnv, nil, 11),
		runCLIBenchCase(t, "saved-offline:status--json", "installed-launcher", installedLauncher, launcherTarget, launcherTargetSHA, []string{"status", "--json", "--environment", "env_offline"}, baseEnv, nil, 5),
	)
	// Arm B: Standalone `orca` binary directly (attribution arm)
	cliResults = append(cliResults,
		runCLIBenchCase(t, "--version", "standalone-orca", bundle.OrcaCLIBinary, bundle.OrcaCLIBinary, orcaBundleSHA, []string{"--version"}, baseEnv, nil, samples),
		runCLIBenchCase(t, "--help", "standalone-orca", bundle.OrcaCLIBinary, bundle.OrcaCLIBinary, orcaBundleSHA, []string{"--help"}, baseEnv, nil, samples),
		runCLIBenchCase(t, "agent-hook(claude)", "standalone-orca", bundle.OrcaCLIBinary, bundle.OrcaCLIBinary, orcaBundleSHA, []string{"--gorca-agent-hook", "claude"}, baseEnv, hookStdin, samples),
		runCLIBenchCase(t, "local:status--json", "standalone-orca", bundle.OrcaCLIBinary, bundle.OrcaCLIBinary, orcaBundleSHA, []string{"status", "--json"}, baseEnv, nil, samples),
	)
	for _, r := range cliResults {
		raw, _ := json.Marshal(r)
		t.Logf("CLI_BENCH %s", string(raw))
	}

	// Transport harness: pair a Mobile E2EE v2 client directly and through a 40ms RTT proxy!
	mobOffer, err := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "mobile",
		Address: "127.0.0.1",
	})
	if err != nil || !mobOffer.Available {
		t.Fatalf("CreatePairingOffer(mobile): %v", err)
	}
	mobCode := mustDecodeOfferCodeJSON(t, mobOffer.PairingURL)
	mobPin, err := orcarpc.DecodeBase64Key32(fmt.Sprint(mobCode["publicKeyB64"]))
	if err != nil {
		t.Fatalf("DecodeBase64Key32(mobile): %v", err)
	}

	shellCmd := "/bin/sh"
	if runtime.GOOS == "windows" {
		shellCmd = "cmd.exe"
	}
	var createdTerm struct {
		Terminal orcarpc.TerminalInfo `json:"terminal"`
	}
	if err := lc.Call(ctx, "terminal.create", map[string]any{
		"worktree": "id:" + wtID,
		"shell":    shellCmd,
		"cols":     120,
		"rows":     36,
	}, &createdTerm); err != nil {
		t.Fatalf("terminal.create: %v", err)
	}
	handle := createdTerm.Terminal.Handle
	_ = lc.Call(ctx, "terminal.send", map[string]any{
		"terminal": handle,
		"text":     "echo PHASE1_SENTINEL_READY\r",
	}, nil)
	time.Sleep(250 * time.Millisecond)

	for _, route := range []struct {
		name   string
		oneWay time.Duration
	}{
		{name: "loopback-0ms", oneWay: 0},
		{name: "controlled-rtt-40ms", oneWay: 20 * time.Millisecond},
	} {
		proxy, proxyEndpoint := startRTTCountingProxy(t, fmt.Sprint(mobCode["endpoint"]), route.oneWay)
		t0 := time.Now()
		wsMob := orcarpc.NewWSClient(orcarpc.WSClientConfig{
			Endpoint:         proxyEndpoint,
			DeviceToken:      fmt.Sprint(mobCode["deviceToken"]),
			PinnedDesktopPub: mobPin,
			DisableReconnect: true,
		})
		if err := wsMob.Connect(ctx); err != nil {
			t.Fatalf("wsMob.Connect(%s): %v", route.name, err)
		}
		e2eeReadyUs := time.Since(t0).Microseconds()

		snapDone := make(chan time.Duration, 1)
		sentinelSeen := atomic.Bool{}
		subStreamID := atomic.Uint32{}
		wsMob.SetBinaryHandler(func(raw []byte) {
			f, fErr := orcarpc.DecodeTerminalStreamFrame(raw)
			if fErr != nil {
				return
			}
			if f.Opcode == orcarpc.OpSnapshotChunk || f.Opcode == orcarpc.OpOutput {
				if bytes.Contains(f.Payload, []byte("PHASE1_SENTINEL_READY")) {
					sentinelSeen.Store(true)
				}
			}
			if f.Opcode == orcarpc.OpSnapshotEnd {
				select {
				case snapDone <- time.Since(t0):
				default:
				}
			}
		})
		subCtx, cancelSub := context.WithCancel(ctx)
		subCh, err := wsMob.Subscribe(subCtx, "terminal.subscribe", map[string]any{
			"terminal":     handle,
			"cols":         120,
			"rows":         36,
			"client":       map[string]any{"id": "mob-bench"},
			"capabilities": map[string]any{"terminalBinaryStream": 1, "outputAck": 1},
		})
		if err != nil {
			cancelSub()
			t.Fatalf("Subscribe(terminal.subscribe): %v", err)
		}
		select {
		case msg := <-subCh:
			var subEvt struct {
				Type        string `json:"type"`
				StreamID    uint32 `json:"streamId"`
				StreamToken string `json:"streamToken"`
			}
			_ = json.Unmarshal(msg, &subEvt)
			subStreamID.Store(subEvt.StreamID)
		case <-time.After(5 * time.Second):
			cancelSub()
			t.Fatalf("timed out waiting for subscribed event on %s", route.name)
		}
		var firstPaintUs int64
		select {
		case d := <-snapDone:
			firstPaintUs = d.Microseconds()
		case <-time.After(5 * time.Second):
			cancelSub()
			t.Fatalf("timed out waiting for OpSnapshotEnd on %s", route.name)
		}
		cancelSub()
		_ = wsMob.Call(ctx, "terminal.unsubscribe", map[string]any{
			"subscriptionId": handle + ":mob-bench",
			"client":         map[string]any{"id": "mob-bench"},
		}, nil)
		_ = wsMob.Close()
		t.Logf("TRANSPORT_BENCH route=%s e2ee_ready_us=%d first_snapshot_end_us=%d sentinel=%v stream_id=%d tx_bytes=%d rx_bytes=%d",
			route.name, e2eeReadyUs, firstPaintUs, sentinelSeen.Load(), subStreamID.Load(), proxy.txBytes.Load(), proxy.rxBytes.Load())
	}
}
