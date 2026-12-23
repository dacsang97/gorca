package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo/ui"
)

func TestMobilePairingWhileBrowsingRemoteMachine(t *testing.T) {
	root := privateTempDir(t)
	ln, kind, err := localrpc.Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	startedAt, ok := orcad.ProcessStartTimeMS(os.Getpid())
	if !ok {
		t.Fatal("could not read fixture process start time")
	}
	meta := orcad.RuntimeMetadata{
		RuntimeID: "local-pairing-test", PID: os.Getpid(), StartedAt: startedAt, AuthToken: "fixture-owner",
		Transports: []orcad.RuntimeTransport{{Kind: kind, Endpoint: ln.Addr().String()}},
	}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := orcad.WritePrivateFileAtomic(orcad.RuntimeMetadataPath(root), data); err != nil {
		t.Fatal(err)
	}
	if err := orcad.WritePrivateFileAtomic(filepath.Join(root, ".gorca-go-orcad"), []byte("gorca-go-orcad\n")); err != nil {
		t.Fatal(err)
	}

	var offered, revoked atomic.Bool
	go func() {
		_ = localrpc.Serve(t.Context(), ln, meta.RuntimeID, meta.AuthToken, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			switch req.Method {
			case "status.get":
				return orcarpc.StatusResult{RuntimeID: meta.RuntimeID, PID: meta.PID}, nil
			case "pairing.createOffer":
				var p orcarpc.CreatePairingOfferParams
				if json.Unmarshal(req.Params, &p) == nil && p.Scope == "mobile" && p.Relay != nil && *p.Relay && p.Rotate != nil {
					if !offered.Swap(true) {
						return orcarpc.CreatePairingOfferResult{Reason: "fixture_not_ready"}, nil
					}
					code := "initial"
					if *p.Rotate {
						code = "rotated"
					}
					return orcarpc.CreatePairingOfferResult{Available: true, PairingURL: "orca://pair?code=" + code}, nil
				}
			case "pairing.listDevices":
				if revoked.Load() {
					return orcarpc.ListDevicesResult{}, nil
				}
				return orcarpc.ListDevicesResult{Devices: []orcarpc.SanitizedPairedDevice{{DeviceID: "phone-1", Name: "Local test phone", Scope: "mobile", LastSeenAt: &startedAt}}}, nil
			case "pairing.revokeDevice":
				var p struct{ DeviceID string }
				if json.Unmarshal(req.Params, &p) == nil && p.DeviceID == "phone-1" {
					return map[string]bool{"revoked": !revoked.Swap(true)}, nil
				}
			}
			return nil, &orcarpc.RPCError{Code: "invalid_argument", Message: "unexpected fixture request: " + req.Method}
		})
	}()

	sup := orcad.NewSupervisor(orcad.SupervisorOptions{
		UserDataDir: root, AttachOnly: true, StartupTimeout: time.Second,
		Probe: func(ctx context.Context, meta *orcad.RuntimeMetadata) error {
			owner, err := orcarpc.NewLocalClientFromMetadata(meta)
			if err != nil {
				return err
			}
			defer owner.Close()
			return owner.Call(ctx, "status.get", nil, nil)
		},
	})
	app := NewApp(state.NewStore(nil), sup, "")
	remote := &orcarpc.Client{RuntimeID: "remote-workspace"}
	app.replaceClient(remote)
	t.Cleanup(func() {
		if app.pairingWatchCancel != nil {
			app.pairingWatchCancel()
		}
	})
	app.Store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: state.RuntimeStatus{Connected: true, BindMode: "paired", RuntimeID: remote.RuntimeID}})
	posted := make(chan func(), 16)
	app.PostUI = func(fn func()) { posted <- fn }
	app.Invalidate = func() { posted <- func() {} }
	tester := newAppTester(app, app.View, 1100, 1000)
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	await := func(ready func() bool) {
		t.Helper()
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case fn := <-posted:
				fn()
				tester.Frame()
				if app.Pairing.ErrorMsg != "" && app.Pairing.ErrorMsg != "fixture_not_ready" {
					t.Fatal(app.Pairing.ErrorMsg)
				}
				if ready() {
					return
				}
			case <-deadline.C:
				t.Fatal("pairing UI did not update")
			}
		}
	}

	click("Pair Orca Mobile")
	await(func() bool {
		return tester.HasText("Retry QR") && tester.HasText("Local test phone") && app.Store.Snapshot().Runtime.PairedMobiles == 1
	})
	click("Retry QR")
	await(func() bool { return tester.HasText("Scan with Orca Mobile") && app.Pairing.QRBitmap != nil })
	click("Rotate QR")
	await(func() bool {
		return app.Pairing.PairingURL == "orca://pair?code=rotated" && app.Pairing.QRBitmap != nil
	})
	tester.Scroll(ui.Point{X: 550, Y: 500}, 0, 500)
	tester.Frame()
	click("Unpair")
	click("Confirm unpair")
	await(func() bool {
		return tester.HasText("Paired Devices (0)") && !tester.HasText("Local test phone") && app.Store.Snapshot().Runtime.PairedMobiles == 0
	})
	if app.Client() != remote || app.Store.Snapshot().Runtime.RuntimeID != remote.RuntimeID {
		t.Fatal("local pairing must not switch the selected remote workspace")
	}
}
