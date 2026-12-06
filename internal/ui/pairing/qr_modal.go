package pairing

import (
	"fmt"
	"image"
	"image/color"
	"net"
	"net/url"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
	"rsc.io/qr"
)

const qrQuietZoneModules = 4 // matches ref/orca/src/main/runtime/rpc/server/pairing/mobile-pairing-qr.ts:5-17

// State holds transient Mobile Pairing QR state. Cleared automatically when the modal closes.
type State struct {
	Open            bool
	Loading         bool
	PairingURL      string
	Endpoint        string
	ConnectionMode  string
	ErrorMsg        string
	Guidance        string
	QRBitmap        *ui.Bitmap
	Devices         []orcarpc.SanitizedPairedDevice
	ConfirmLANOpen  bool
	ConfirmRemoveID string
}

func NewState() *State {
	return &State{}
}

// Clear scrubs sensitive pairing URL & QR image from memory on modal close.
func (s *State) Clear() {
	s.PairingURL = ""
	s.Endpoint = ""
	s.ConnectionMode = ""
	s.QRBitmap = nil
	s.ErrorMsg = ""
	s.Guidance = ""
	s.ConfirmLANOpen = false
	s.ConfirmRemoveID = ""
}

// SetOffer encodes offer.PairingURL into a crisp pure-Go QR bitmap (ECC level M, 4-module quiet zone).
func (s *State) SetOffer(offer *orcarpc.CreatePairingOfferResult) error {
	s.Clear()
	s.Loading = false
	if offer == nil {
		s.ErrorMsg = "Empty pairing offer"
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
	OnRemoveDevice   func(deviceID string)
	OnClose          func()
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
	uikit.Modal(c, &s.Open, p, uikit.ModalProps{
		Title:    "Pair Orca Mobile App",
		Subtitle: "Pair with this computer over Tailscale or LAN. Connections are end-to-end encrypted.",
		Width:    520,
		NoFooter: true,
		OnClose: func() {
			s.Clear()
			if cb.OnClose != nil {
				cb.OnClose()
			}
		},
	}, func() {
		endpoint, _ := url.Parse(s.Endpoint)
		tailnet := endpoint != nil && orcad.IsTailnetIPv4(net.ParseIP(endpoint.Hostname()))
		if tailnet && !s.Loading {
			uikit.Alert(c, "Tailscale Direct · Connect your phone to the same tailnet.", p, uikit.AlertProps{
				Tone: uikit.ToneSuccess,
			})
		}

		if s.ErrorMsg != "" {
			uikit.Alert(c, "Pairing unavailable: "+s.ErrorMsg, p, uikit.AlertProps{
				Tone:        uikit.ToneDanger,
				Description: s.Guidance,
				Actions: func() {
					if !s.Loading && cb.OnRequestOffer != nil {
						if uikit.Button(c, "Retry QR", p, uikit.ButtonProps{
							Variant: uikit.BtnDefault,
							Size:    theme.SizeSM,
							Icon:    icons.Refresh,
						}).Clicked() {
							s.ErrorMsg = ""
							s.Loading = true
							cb.OnRequestOffer(true, false)
						}
					}
				},
			})
		}

		if s.QRBitmap != nil && !s.Loading {
			ui.Row(c).FillWidth().Padding(14).Radius(theme.RadiusMD).
				Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(16).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Padding(4).Radius(theme.RadiusSM).Background(ui.Hex("#ffffff")).Border(1, p.BorderSubtle).Shrink(0).Children(func() {
					ui.Image(c, s.QRBitmap).Width(192).Height(192)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(8).Children(func() {
					ui.Text(c, "Scan with Orca Mobile").FontSize(theme.FontBase + 0.5).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
					if s.Endpoint != "" {
						ui.Text(c, "Endpoint: "+s.Endpoint).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
					}
					if s.ConnectionMode != "" {
						uikit.Tag(c, "Mode · "+s.ConnectionMode, p, uikit.TagProps{Tone: uikit.ToneNeutral})
					}
					ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						if uikit.Button(c, "Copy Pairing URL", p, uikit.ButtonProps{
							Variant: uikit.BtnPrimary,
							Size:    theme.SizeSM,
							Icon:    icons.Copy,
						}).Clicked() && cb.OnCopyURL != nil {
							cb.OnCopyURL(s.PairingURL)
						}
						if uikit.Button(c, "Rotate QR", p, uikit.ButtonProps{
							Variant: uikit.BtnDefault,
							Size:    theme.SizeSM,
							Icon:    icons.Refresh,
						}).Clicked() && cb.OnRequestOffer != nil {
							s.Loading = true
							cb.OnRequestOffer(true, true)
						}
					})
				})
			})
		} else if s.Loading {
			ui.Row(c).FillWidth().Padding(16).Radius(theme.RadiusMD).
				Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(8).AlignItems(ui.Center).Children(func() {
				uikit.Spinner(c, 14, p.TextMuted)
				ui.Text(c, "Generating E2EE v2 pairing offer via local socket…").FontSize(theme.FontSM).TextColor(p.TextMuted)
			})
		}

		if !tailnet && cb.OnEnableLAN != nil {
			if !s.ConfirmLANOpen {
				ui.Row(c).Children(func() {
					if uikit.Button(c, "Enable Direct LAN (requires restart on 0.0.0.0)…", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault,
						Size:    theme.SizeSM,
					}).Clicked() {
						s.ConfirmLANOpen = true
					}
				})
			} else {
				uikit.Alert(c, "Restart orcad bound to 0.0.0.0?", p, uikit.AlertProps{
					Tone:        uikit.ToneWarning,
					Description: "Allows direct mobile connections over the local network.",
					Actions: func() {
						if uikit.Button(c, "Cancel", p, uikit.ButtonProps{
							Variant: uikit.BtnDefault,
							Size:    theme.SizeSM,
						}).Clicked() {
							s.ConfirmLANOpen = false
						}
						if uikit.Button(c, "Confirm LAN Restart", p, uikit.ButtonProps{
							Variant: uikit.BtnPrimary,
							Size:    theme.SizeSM,
						}).Clicked() {
							s.ConfirmLANOpen = false
							cb.OnEnableLAN()
						}
					},
				})
			}
		}

		// Sanitized paired device roster (zero raw tokens in UI)
		uikit.SectionGroup(c, fmt.Sprintf("Paired Devices (%d)", len(s.Devices)), "", p, func() {
			uikit.SettingRow(c, "Device roster", "Active mobile and remote desktop sessions paired with this host.", nil, p, func() {
				if uikit.Button(c, "Refresh", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
					Icon:    icons.Refresh,
				}).Clicked() {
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
				theme.HDivider(c, p.Border)
				statusLabel := "Pending"
				tone := uikit.ToneWarning
				if d.LastSeenAt != nil && *d.LastSeenAt > 0 {
					statusLabel = "Paired"
					tone = uikit.ToneSuccess
				}
				uikit.SettingRow(c, d.Name, d.Scope, nil, p, func() {
					uikit.Tag(c, statusLabel, p, uikit.TagProps{Tone: tone})
					if cb.OnRemoveDevice != nil && d.DeviceID != "" {
						if s.ConfirmRemoveID == d.DeviceID {
							if uikit.Button(c, "Cancel", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Clicked() {
								s.ConfirmRemoveID = ""
							}
							if uikit.Button(c, "Confirm unpair", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM}).Clicked() {
								s.ConfirmRemoveID = ""
								cb.OnRemoveDevice(d.DeviceID)
							}
						} else if uikit.Button(c, "Unpair", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM}).Clicked() {
							s.ConfirmRemoveID = d.DeviceID
						}
					}
				})
			}
		})
	})
}
