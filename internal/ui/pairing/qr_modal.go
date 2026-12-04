package pairing

import (
	"fmt"
	"image"
	"image/color"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
	"rsc.io/qr"
)

const qrQuietZoneModules = 4 // matches ref/orca/src/main/runtime/rpc/server/pairing/mobile-pairing-qr.ts:5-17

// State holds transient Mobile Pairing QR state. Cleared automatically when the modal closes.
type State struct {
	Open           bool
	Loading        bool
	PairingURL     string
	Endpoint       string
	ConnectionMode string
	TailscaleIP    string
	ErrorMsg       string
	Guidance       string
	QRBitmap       *ui.Bitmap
	Devices        []orcarpc.SanitizedPairedDevice
	ConfirmLANOpen bool
}

func NewState() *State {
	return &State{
		TailscaleIP: orcad.DetectTailscaleIPv4(),
	}
}

// Clear scrubs sensitive pairing URL & QR image from memory on modal close.
func (s *State) Clear() {
	s.PairingURL = ""
	s.Endpoint = ""
	s.QRBitmap = nil
	s.ErrorMsg = ""
	s.Guidance = ""
	s.ConfirmLANOpen = false
}

// SetOffer encodes offer.PairingURL into a crisp pure-Go QR bitmap (ECC level M, 4-module quiet zone).
func (s *State) SetOffer(offer *orcarpc.CreatePairingOfferResult) error {
	s.Loading = false
	if offer == nil {
		s.ErrorMsg = "Empty pairing offer"
		return nil
	}
	if !offer.Available {
		s.ErrorMsg = offer.Reason
		s.Guidance = offer.Guidance
		s.PairingURL = ""
		s.QRBitmap = nil
		return nil
	}
	img, err := EncodeQRImage(offer.PairingURL, 6)
	if err != nil {
		s.ErrorMsg = err.Error()
		return err
	}
	s.PairingURL = offer.PairingURL
	if offer.Endpoint != nil {
		s.Endpoint = *offer.Endpoint
	} else {
		s.Endpoint = "Orca Cloud Relay (E2EE v2)"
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

type Callbacks struct {
	Palette          theme.Palette
	OnRequestOffer   func(relay, rotate bool)
	OnRefreshDevices func()
	OnCopyURL        func(url string)
	OnEnableLAN      func()
}

func RenderModal(c *ui.Context, s *State, cb Callbacks) {
	if !s.Open {
		if s.PairingURL != "" || s.QRBitmap != nil {
			s.Clear()
		}
		return
	}
	p := cb.Palette
	ui.Modal(c, &s.Open, func() {
		ui.Column(c).
			Width(520).
			Padding(16).
			Gap(12).
			Background(p.BgPanel).
			Border(1, p.BorderStrong).
			Radius(10).
			Children(func() {
				ui.Row(c).FillWidth().Children(func() {
					ui.Text(c, "Pair Orca Mobile App").FontSize(16).FontWeight(600).TextColor(p.TextPrimary).FillWidth()
					if ui.Button(c, "Close").Clicked() {
						s.Open = false
						s.Clear()
					}
				})

				// Tailscale-first status notice
				if s.TailscaleIP != "" {
					ui.Text(c, fmt.Sprintf("Tailscale Direct (%s) + Cloud Relay Push active — zero 0.0.0.0 LAN exposure.", s.TailscaleIP)).
						FontSize(11).TextColor(p.Success)
				} else {
					ui.Text(c, "Loopback-pinned mode: pairing via Orca Cloud Relay (E2EE v2).").
						FontSize(11).TextColor(p.TextSecondary)
				}

				if s.ErrorMsg != "" {
					ui.Column(c).FillWidth().Padding(10).Radius(6).Background(p.BgSurfaceAlt).Border(1, p.Danger).Gap(6).Children(func() {
						ui.Text(c, "Pairing unavailable: "+s.ErrorMsg).FontSize(12).FontWeight(600).TextColor(p.Danger)
						if s.Guidance != "" {
							ui.Text(c, s.Guidance).FontSize(11).TextColor(p.TextSecondary)
						}
						if !s.Loading && cb.OnRequestOffer != nil {
							ui.Row(c).Children(func() {
								if ui.Button(c, "Retry QR").Clicked() {
									s.ErrorMsg = ""
									s.Loading = true
									cb.OnRequestOffer(true, false)
								}
							})
						}
					})
				}

				if s.QRBitmap != nil {
					ui.Row(c).FillWidth().Padding(12).Radius(8).Background(p.BgSurface).Gap(16).Children(func() {
						ui.Image(c, s.QRBitmap).Width(200).Height(200)
						ui.Column(c).FillWidth().Gap(8).Children(func() {
							ui.Text(c, "Scan with Orca Mobile").FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
							ui.Text(c, "Endpoint: "+s.Endpoint).FontSize(11).TextColor(p.TextSecondary)
							if s.ConnectionMode != "" {
								ui.Text(c, "Mode: "+s.ConnectionMode).FontSize(11).TextColor(p.TextMuted)
							}
							ui.Row(c).Gap(6).Children(func() {
								if ui.PrimaryButton(c, "Copy Pairing URL").Clicked() && cb.OnCopyURL != nil {
									cb.OnCopyURL(s.PairingURL)
								}
								if ui.Button(c, "Rotate QR").Clicked() && cb.OnRequestOffer != nil {
									s.Loading = true
									cb.OnRequestOffer(true, true)
								}
							})
						})
					})
				} else if s.Loading {
					ui.Text(c, "Generating E2EE v2 pairing offer via local socket...").FontSize(12).TextColor(p.TextMuted)
				}

				// Optional confirmed Direct LAN restart ONLY when Tailscale is absent
				if s.TailscaleIP == "" {
					if !s.ConfirmLANOpen {
						if ui.Button(c, "Enable Direct LAN (requires restart on 0.0.0.0)...").Clicked() {
							s.ConfirmLANOpen = true
						}
					} else {
						ui.Row(c).FillWidth().Padding(8).Radius(6).Background(p.BgSurfaceAlt).Border(1, p.Warning).Gap(8).Children(func() {
							ui.Text(c, "Restart orcad bound to 0.0.0.0?").FontSize(11).TextColor(p.Warning).FillWidth()
							if ui.Button(c, "Cancel").Clicked() {
								s.ConfirmLANOpen = false
							}
							if ui.PrimaryButton(c, "Confirm LAN Restart").Clicked() {
								s.ConfirmLANOpen = false
								if cb.OnEnableLAN != nil {
									cb.OnEnableLAN()
								}
							}
						})
					}
				}

				// Sanitized paired device roster (from pairing.listDevices — zero raw tokens in UI!)
				ui.Column(c).FillWidth().Padding(8).Radius(6).Background(p.BgSurface).Gap(4).Children(func() {
					ui.Row(c).FillWidth().Children(func() {
						ui.Text(c, fmt.Sprintf("Paired Devices (%d)", len(s.Devices))).FontSize(11).FontWeight(600).TextColor(p.TextMuted).FillWidth()
						if ui.Button(c, "Refresh").Clicked() {
							if cb.OnRefreshDevices != nil {
								cb.OnRefreshDevices()
							}
							if s.QRBitmap == nil && !s.Loading && cb.OnRequestOffer != nil {
								s.ErrorMsg = ""
								s.Loading = true
								cb.OnRequestOffer(true, false)
							}
						}
					})
					for _, d := range s.Devices {
						statusLabel := "pending"
						if d.LastSeenAt != nil && *d.LastSeenAt > 0 {
							statusLabel = "paired"
						}
						ui.Row(c).FillWidth().PaddingY(2).Children(func() {
							ui.Text(c, d.Name).FontSize(12).TextColor(p.TextPrimary).FillWidth()
							ui.Text(c, fmt.Sprintf("%s · %s", d.Scope, statusLabel)).FontSize(10).TextColor(p.TextMuted)
						})
					}
				})
			})
	})
}
