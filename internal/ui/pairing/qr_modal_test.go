package pairing

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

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

	tester := ui.NewTester(func(c *ui.Context) {
		RenderModal(c, st, Callbacks{Palette: theme.Dark})
	}, 720, 640)
	tester.Frame()

	// Closing modal must clear PairingURL & QRBitmap from memory
	st.Open = false
	tester.Frame()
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
	tester := ui.NewTester(func(c *ui.Context) {
		RenderModal(c, st, Callbacks{Palette: theme.Dark})
	}, 720, 640)
	tester.Frame()
	if !tester.HasText("Tailscale Direct · Connect your phone to the same tailnet.") {
		t.Fatal("missing tailnet guidance for the advertised endpoint")
	}
	const guidance = "Connect both devices to Tailscale and restart orcad."
	if err := st.SetOffer(&orcarpc.CreatePairingOfferResult{Reason: "loopback_only", Guidance: guidance}); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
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
	tester := ui.NewTester(func(c *ui.Context) {
		RenderModal(c, st, Callbacks{Palette: theme.Dark, OnRemoveDevice: func(id string) { removed = id }})
	}, 720, 640)
	tester.Frame()
	if err := tester.Click("Unpair"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if removed != "" || !tester.HasText("Confirm unpair") {
		t.Fatal("unpair must require confirmation")
	}
	if err := tester.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if removed != "" || tester.HasText("Confirm unpair") {
		t.Fatal("cancel must leave the device paired")
	}
	if err := tester.Click("Unpair"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Confirm unpair"); err != nil {
		t.Fatal(err)
	}
	if removed != "phone-1" {
		t.Fatalf("unpaired device %q, want phone-1", removed)
	}
}
