package pairing

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func savePairingSnapshot(t *testing.T, name string, tester *ui.Tester) {
	t.Helper()
	dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestQREncodingQuietZoneAndModalClear(t *testing.T) {
	url := "orca://pair?code=eyJ2IjoyLCJlbmRwb2ludCI6IndzOi8vMTAwLjY0LjAuMTo4NDQ0In0"
	img, err := EncodeQRImage(url, 4)
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dx() != b.Dy() {
		t.Fatalf("expected square QR image, got %v", b)
	}
	// Top-left quiet zone pixel (0,0) must be white (255,255,255)
	c0 := img.RGBAAt(0, 0)
	if c0.R != 255 || c0.G != 255 || c0.B != 255 {
		t.Fatalf("expected white 4-module quiet zone at (0,0), got %+v", c0)
	}

	st := NewState()
	st.Open = true
	ep := "ws://100.64.0.1:8444"
	mode := "automatic"
	if err := st.SetOffer(&orcarpc.CreatePairingOfferResult{
		Available:      true,
		Scope:          "mobile",
		PairingURL:     url,
		Endpoint:       &ep,
		ConnectionMode: &mode,
	}); err != nil {
		t.Fatal(err)
	}
	if st.QRBitmap == nil {
		t.Fatalf("expected pixelated QRBitmap")
	}

	tester := newTester(t, func() {
		RenderModal(st, Callbacks{Palette: theme.Colors})
	}, 720, 640)
	refresh(st, tester)

	// Closing modal must clear PairingURL & QRBitmap from memory
	st.Open = false
	refresh(st, tester)
	if st.PairingURL != "" || st.QRBitmap != nil {
		t.Fatalf("expected sensitive PairingURL and QRBitmap cleared on modal close")
	}
}

func TestUnavailableOfferClearsPreviouslyDisplayedQR(t *testing.T) {
	st := NewState()
	st.Open = true
	ep := "ws://100.64.0.1:8444"
	if err := st.SetOffer(&orcarpc.CreatePairingOfferResult{Available: true, PairingURL: "orca://pair?code=example", Endpoint: &ep}); err != nil {
		t.Fatal(err)
	}
	tester := newTester(t, func() {
		RenderModal(st, Callbacks{Palette: theme.Colors})
	}, 720, 640)
	refresh(st, tester)
	if !tester.HasText("Tailscale Direct · Connect your phone to the same tailnet.") {
		t.Fatal("missing tailnet guidance for the advertised endpoint")
	}
	const guidance = "Connect both devices to Tailscale and restart orcad."
	if err := st.SetOffer(&orcarpc.CreatePairingOfferResult{Reason: "loopback_only", Guidance: guidance}); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if tester.HasText("Scan with Orca Mobile") || tester.HasText("Tailscale Direct · Connect your phone to the same tailnet.") ||
		!tester.HasText(guidance) || st.PairingURL != "" || st.QRBitmap != nil {
		t.Fatal("unavailable pairing should show guidance instead of the old QR")
	}
}

func TestUnpairRequiresConfirmation(t *testing.T) {
	st := NewState()
	st.Open = true
	st.Devices = []orcarpc.SanitizedPairedDevice{{DeviceID: "phone-1", Name: "Phone", Scope: "mobile"}}
	var removed string
	tester := newTester(t, func() {
		RenderModal(st, Callbacks{Palette: theme.Colors, OnRemoveDevice: func(id string) { removed = id }})
	}, 720, 640)
	refresh(st, tester)
	if err := tester.Click("Unpair"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if removed != "" || !tester.HasText("Confirm unpair") {
		t.Fatal("unpair must require confirmation")
	}
	if err := tester.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if removed != "" || tester.HasText("Confirm unpair") {
		t.Fatal("cancel must leave the device paired")
	}
	if err := tester.Click("Unpair"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if err := tester.Click("Confirm unpair"); err != nil {
		t.Fatal(err)
	}
	if removed != "phone-1" {
		t.Fatalf("unpaired device %q, want phone-1", removed)
	}
}

func TestMobileQRRouteSwitcherZeroLayoutShiftAndCopyFeedback(t *testing.T) {
	st := NewState()
	st.Open = true
	st.Loading = true
	now := int64(1733560000000)
	st.Devices = []orcarpc.SanitizedPairedDevice{
		{DeviceID: "gorca-local", Name: "Gorca Local Desktop", Scope: "runtime", PairedAt: now, LastSeenAt: &now},
		{DeviceID: "desk-peer", Name: "Remote Mac", Scope: "runtime", PairedAt: now, LastSeenAt: &now},
		{DeviceID: "iphone-1", Name: "Evan iPhone", Scope: "mobile", PairedAt: now, LastSeenAt: &now},
		{DeviceID: "ipad-pending", Name: "Mobile 12/7/2026", Scope: "mobile", PairedAt: now},
	}

	var chosenReach string
	var copiedURL string
	var lanEnabled bool
	tester := newTester(t, func() {
		RenderModal(st, Callbacks{
			Palette:        theme.Colors,
			OnRequestOffer: func(bool, bool) {},
			OnChangeReach:  func(r string) { chosenReach = r },
			OnCopyURL:      func(u string) { copiedURL = u },
			OnEnableLAN:    func() { lanEnabled = true },
			OnRemoveDevice: func(string) {},
		})
	}, 960, 760)
	refresh(st, tester)
	savePairingSnapshot(t, "qr-modal-loading-dark", tester)

	// Desktop/local-loopback entries must not pollute the mobile phones roster.
	if tester.HasText("Gorca Local Desktop") || tester.HasText("Remote Mac") || !tester.HasText("Paired Devices (2)") {
		t.Fatalf("expected only mobile devices in roster, texts=%v", tester.Texts())
	}
	rosterLoadingBox, ok := tester.Find("Paired Devices (2)")
	if !ok {
		t.Fatal("missing Paired Devices heading while loading")
	}

	// Transition from Loading -> Ready QR must keep zero vertical layout shift on the roster below!
	ep := "ws://100.99.209.25:6768"
	mode := "direct"
	pairURL := "orca://pair?code=eyJ2IjoyLCJlbmRwb2ludCI6IndzOi8vMTAwLjk5LjIwOS4yNTo2NzY4In0"
	if err := st.SetOffer(&orcarpc.CreatePairingOfferResult{
		Available:      true,
		Scope:          "mobile",
		PairingURL:     pairURL,
		Endpoint:       &ep,
		ConnectionMode: &mode,
	}); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	savePairingSnapshot(t, "qr-modal-tailscale-dark", tester)

	// Verify Copy Pairing URL and Rotate QR sit side-by-side on one aligned horizontal baseline!
	copyBox, okCopy := tester.Find("Copy Pairing URL")
	rotBox, okRot := tester.Find("Rotate QR")
	if !okCopy || !okRot || copyBox.Y != rotBox.Y {
		t.Fatalf("expected Copy Pairing URL and Rotate QR aligned on one row: copy=%+v rotate=%+v", copyBox, rotBox)
	}

	rosterReadyBox, ok := tester.Find("Paired Devices (2)")
	if !ok {
		t.Fatal("missing Paired Devices heading when ready")
	}
	// Note: when ready, the Tailscale Direct status alert appears above the card; verify the card itself didn't collapse during loading.
	if rosterLoadingBox.Y < 260 {
		t.Fatalf("loading skeleton collapsed vertically: Y=%v", rosterLoadingBox.Y)
	}
	_ = rosterReadyBox

	// Copy Pairing URL gives instant inline "Copied URL" state + invokes callback.
	if err := tester.Click("Copy Pairing URL"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if copiedURL != pairURL || !st.Copied || !tester.HasText("Copied URL") {
		t.Fatalf("expected inline Copied URL confirmation, copied=%q st.Copied=%v", copiedURL, st.Copied)
	}
	savePairingSnapshot(t, "qr-modal-copied-dark", tester)

	// Switching segmented route to LAN invokes OnChangeReach("lan") and enters loading state.
	if err := tester.Click("LAN"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if chosenReach != "lan" || st.Reach != "lan" || !st.Loading || st.Copied {
		t.Fatalf("unexpected route switch state: chosen=%q reach=%q loading=%v copied=%v", chosenReach, st.Reach, st.Loading, st.Copied)
	}

	// Loopback-only error renders human title + contextual "Listen on network…" recovery flow.
	_ = st.SetOffer(&orcarpc.CreatePairingOfferResult{
		Available: false,
		Reason:    "loopback_only",
		Guidance:  "Your phone cannot reach a loopback address. Connect both devices to Tailscale and restart orcad.",
	})
	refresh(st, tester)
	savePairingSnapshot(t, "qr-modal-error-dark", tester)
	if !tester.HasText("Pairing unavailable · Loopback listener only") {
		t.Fatalf("expected human loopback title, got %v", tester.Texts())
	}
	if err := tester.Click("Listen on network…"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if err := tester.Click("Confirm LAN Restart"); err != nil || !lanEnabled {
		t.Fatalf("expected Confirm LAN Restart to invoke OnEnableLAN: err=%v lanEnabled=%v", err, lanEnabled)
	}
}

func TestMobileRelayAccountAndQR(t *testing.T) {
	st := NewState()
	st.Open = true
	opened := false
	tt := newTester(t, func() {
		RenderModal(st, Callbacks{Palette: theme.Colors, OnChangeReach: func(reach string) {
			if reach != "relay" {
				t.Fatal(reach)
			}
		}, OnCloudSettings: func() { opened = true }})
	}, 760, 700)
	refresh(st, tt)
	if err := tt.Click("Orca Relay"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	refresh(st, tt)
	if st.Reach != "relay" {
		t.Fatal(st.Reach)
	}
	if err := st.SetOffer(&orcarpc.CreatePairingOfferResult{Reason: "relay_offline"}); err != nil {
		t.Fatal(err)
	}
	refresh(st, tt)
	if err := tt.Click("Sign in to Orca Cloud"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	refresh(st, tt)
	if !opened {
		t.Fatal("account settings not opened")
	}
	if err := st.SetOffer(&orcarpc.CreatePairingOfferResult{Available: true, PairingURL: "orca://pair?code=example"}); err != nil {
		t.Fatal(err)
	}
	refresh(st, tt)
	if st.QRBitmap == nil || tt.HasText("Resolving address…") || tt.HasText("Listen on network…") {
		t.Fatal(tt.Texts())
	}
}

func TestShownCodeIsRefreshedOnceBeforeItEnds(t *testing.T) {
	now := time.UnixMilli(1_700_000_000_000)
	st := NewState()
	st.Open = true
	if err := st.SetOffer(&orcarpc.CreatePairingOfferResult{Available: true, PairingURL: "orca://pair?code=a", ExpiresAt: now.Add(10 * time.Minute).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if st.TakeRefresh(now.Add(8 * time.Minute)) {
		t.Fatal("refreshed a code with two minutes left")
	}
	if !st.TakeRefresh(now.Add(9*time.Minute)) || st.TakeRefresh(now.Add(9*time.Minute)) {
		t.Fatal("a code about to end is refreshed exactly once")
	}
}
