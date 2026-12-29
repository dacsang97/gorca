package pairing

import (
	"fmt"
	"image"
	"image/color"
	"net/url"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
	"rsc.io/qr"
)

const qrQuietZoneModules = 4 // matches ref/orca/src/main/runtime/rpc/server/pairing/mobile-pairing-qr.ts:5-17

// State holds transient Mobile Pairing QR state. Cleared automatically when the modal closes.
// The app changes it on the UI thread and then touches Rev.
type State struct {
	Rev rx.Rev

	Open            bool
	Loading         bool
	Reach           string // "" (Automatic), "tailnet" (Tailscale), "lan" (LAN), "relay" (Orca Relay)
	PairingURL      string
	ExpiresAt       int64 // when the shown code ends, Unix ms; 0 when unknown
	Endpoint        string
	ConnectionMode  string
	ErrorMsg        string
	Guidance        string
	QRBitmap        *ui.Bitmap
	Devices         []orcarpc.SanitizedPairedDevice
	ConfirmLANOpen  bool
	ConfirmRemoveID string
	Copied          bool
	HostTailscaleIP string
	HostLANIP       string
}

func NewState() *State {
	return &State{}
}

// Clear scrubs sensitive pairing URL & QR image from memory on modal close.
func (s *State) Clear() {
	s.PairingURL = ""
	s.ExpiresAt = 0
	s.Endpoint = ""
	s.ConnectionMode = ""
	s.QRBitmap = nil
	s.ErrorMsg = ""
	s.Guidance = ""
	s.ConfirmLANOpen = false
	s.ConfirmRemoveID = ""
	s.Copied = false
}

// Close closes the modal and scrubs what it showed.
func (s *State) Close() {
	s.Open = false
	s.Clear()
	s.Rev.Touch()
}

// SetOffer encodes offer.PairingURL into a crisp pure-Go QR bitmap (ECC level M, 4-module quiet zone).
func (s *State) SetOffer(offer *orcarpc.CreatePairingOfferResult) error {
	s.Clear()
	s.Loading = false
	if offer == nil {
		s.ErrorMsg = "empty_offer"
		s.Guidance = "The local runtime returned an empty pairing response. Retry generating the QR code."
		return nil
	}
	if !offer.Available {
		s.ErrorMsg = offer.Reason
		s.Guidance = offer.Guidance
		return nil
	}
	img, err := EncodeQRImage(offer.PairingURL, 6)
	if err != nil {
		s.ErrorMsg = err.Error()
		return err
	}
	s.PairingURL = offer.PairingURL
	s.ExpiresAt = offer.ExpiresAt
	if offer.Endpoint != nil {
		s.Endpoint = *offer.Endpoint
	}
	if offer.ConnectionMode != nil {
		s.ConnectionMode = *offer.ConnectionMode
	}
	s.QRBitmap = ui.NewBitmap(img).Pixelated()
	s.ErrorMsg = ""
	s.Guidance = ""
	return nil
}

// EncodeQRImage generates a crisp black-on-white RGBA QR image with ECC level M and 4-module quiet zone.
// offerRefreshLead is how long before its end a shown code is replaced. The runtime reuses an offer
// only with more than this left, so the replacement is a fresh one.
const offerRefreshLead = time.Minute

// TakeRefresh reports, once for each code, that the one shown is about to end.
func (s *State) TakeRefresh(now time.Time) bool {
	if !s.Open || s.Loading || s.ExpiresAt == 0 || now.Before(time.UnixMilli(s.ExpiresAt).Add(-offerRefreshLead)) {
		return false
	}
	s.ExpiresAt = 0
	return true
}

func EncodeQRImage(content string, scale int) (*image.RGBA, error) {
	if scale <= 0 {
		scale = 6
	}
	code, err := qr.Encode(content, qr.M)
	if err != nil {
		return nil, fmt.Errorf("pairing: encode QR: %w", err)
	}
	modules := code.Size
	totalModules := modules + 2*qrQuietZoneModules
	px := totalModules * scale
	img := image.NewRGBA(image.Rect(0, 0, px, px))

	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	black := color.RGBA{R: 15, G: 17, B: 23, A: 255}

	for y := 0; y < px; y++ {
		for x := 0; x < px; x++ {
			img.SetRGBA(x, y, white)
		}
	}
	for my := 0; my < modules; my++ {
		for mx := 0; mx < modules; mx++ {
			if !code.Black(mx, my) {
				continue
			}
			x0 := (mx + qrQuietZoneModules) * scale
			y0 := (my + qrQuietZoneModules) * scale
			for dy := 0; dy < scale; dy++ {
				for dx := 0; dx < scale; dx++ {
					img.SetRGBA(x0+dx, y0+dy, black)
				}
			}
		}
	}
	return img, nil
}

// Callbacks are what the modal shows besides its State, and what it asks of
// the app. CloudEmail and CanEnableLAN are followed.
type Callbacks struct {
	CloudEmail       func() string // "" or nil while signed out
	OnCloudSettings  func()
	Palette          theme.Palette
	OnRequestOffer   func(relay, rotate bool)
	OnChangeReach    func(reach string)
	OnRefreshDevices func()
	OnRemoveDevice   func(deviceID string)
	// OnClose runs each time the modal closes, by the user or by the app.
	OnClose     func()
	OnCopyURL   func(url string)
	OnEnableLAN func()
	// CanEnableLAN tells whether OnEnableLAN is offered now; nil is always.
	CanEnableLAN func() bool
}

var mobileReachValues = [...]string{"", "tailnet", "lan", "relay"}

func reachToIndex(reach string) int {
	for i, v := range mobileReachValues {
		if v == reach {
			return i
		}
	}
	return 0
}

func humanErrorTitle(code string) string {
	switch strings.TrimSpace(code) {
	case "relay_offline":
		return "Orca Relay is offline"
	case "loopback_only":
		return "Pairing unavailable · Loopback listener only"
	case "tailnet_not_ready":
		return "Pairing unavailable · Tailscale is not connected"
	case "port_shadowed":
		return "Pairing unavailable · Local port conflict"
	case "pinned_bind_mismatch":
		return "Pairing unavailable · Listener pinned to another address"
	case "interface_unreachable":
		return "Pairing unavailable · Network interface unreachable"
	case "lan_unavailable":
		return "Pairing unavailable · No local Wi-Fi or LAN address"
	case "empty_offer":
		return "Pairing unavailable · Empty runtime response"
	default:
		return "Pairing unavailable: " + code
	}
}

func isLocalDesktopDevice(d orcarpc.SanitizedPairedDevice) bool {
	if d.DeviceID == "gorca-local" {
		return true
	}
	if d.Scope != "" && d.Scope != "mobile" {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(d.Name))
	return name == "local desktop client" || name == "gorca local desktop"
}

func formatDeviceSubtitle(d orcarpc.SanitizedPairedDevice) string {
	state := "Waiting for scan"
	ts := d.PairedAt
	if d.LastSeenAt != nil && *d.LastSeenAt > 0 {
		state = "Orca Mobile app"
		ts = *d.LastSeenAt
	}
	if ts > 0 {
		return state + " · " + time.UnixMilli(ts).Format("Jan 2, 2006")
	}
	return state
}

func cleanEndpointHostPort(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return strings.TrimPrefix(strings.TrimPrefix(raw, "wss://"), "ws://")
}

func formatConnectionMode(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" {
		return ""
	}
	return strings.ToUpper(low[:1]) + low[1:]
}
