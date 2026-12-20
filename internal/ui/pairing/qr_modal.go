package pairing

import (
	"fmt"
	"image"
	"image/color"
	"net"
	"net/url"
	"strings"
	"time"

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
	Reach           string // "" (Automatic), "tailnet" (Tailscale), "lan" (LAN), "relay" (Orca Relay)
	PairingURL      string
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
	s.Endpoint = ""
	s.ConnectionMode = ""
	s.QRBitmap = nil
	s.ErrorMsg = ""
	s.Guidance = ""
	s.ConfirmLANOpen = false
	s.ConfirmRemoveID = ""
	s.Copied = false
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
	CloudEmail       string
	OnCloudSettings  func()
	Palette          theme.Palette
	OnRequestOffer   func(relay, rotate bool)
	OnChangeReach    func(reach string)
	OnRefreshDevices func()
	OnRemoveDevice   func(deviceID string)
	OnClose          func()
	OnCopyURL        func(url string)
	OnEnableLAN      func()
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

func RenderModal(c *ui.Context, s *State, cb Callbacks) {
	if !s.Open {
		if s.PairingURL != "" || s.QRBitmap != nil {
			s.Clear()
		}
		return
	}
	p := cb.Palette
	const qrInnerSize float32 = 168
	const qrPad float32 = theme.Space1
	const qrOuterSize = qrInnerSize + 2*qrPad

	uikit.Modal(c, &s.Open, p, uikit.ModalProps{
		Title:    "Pair Orca Mobile App",
		Subtitle: "Connect over Orca Relay, Tailscale or Wi-Fi. Traffic is end-to-end encrypted.",
		Width:    556,
		NoFooter: true,
		OnClose: func() {
			s.Clear()
			if cb.OnClose != nil {
				cb.OnClose()
			}
		},
	}, func() {
		endpoint, _ := url.Parse(s.Endpoint)
		epHost := ""
		if endpoint != nil {
			epHost = endpoint.Hostname()
		}
		tailnet := epHost != "" && orcad.TailnetHost(epHost) != ""
		lanDirect := !tailnet && epHost != "" && !strings.EqualFold(epHost, "localhost") && !net.ParseIP(epHost).IsLoopback()

		// Network route switcher
		if cb.OnChangeReach != nil || cb.OnRequestOffer != nil {
			ui.Row(c).FillWidth().Gap(theme.Space3).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Gap(theme.Space2).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Network route").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary).SingleLine()
					switch {
					case tailnet && !s.Loading:
						uikit.Tag(c, "Tailscale", p, uikit.TagProps{Tone: uikit.ToneSuccess})
					case lanDirect && !s.Loading:
						uikit.Tag(c, "Local Wi-Fi", p, uikit.TagProps{Tone: uikit.ToneInfo})
					}
				})
				idx := reachToIndex(s.Reach)
				prevIdx := idx
				uikit.Segmented(c.Key("mobile-reach"), &idx, []string{"Automatic", "Tailscale", "LAN", "Orca Relay"}, p, uikit.SegmentedProps{
					Size: theme.SizeSM,
				})
				if idx != prevIdx && idx >= 0 && idx < len(mobileReachValues) && !s.Loading {
					s.Reach = mobileReachValues[idx]
					s.ErrorMsg = ""
					s.Guidance = ""
					s.Copied = false
					s.Loading = true
					if cb.OnChangeReach != nil {
						cb.OnChangeReach(s.Reach)
					} else if cb.OnRequestOffer != nil {
						cb.OnRequestOffer(true, false)
					}
				}
			})
		}

		// 2. Route trust or actionable error banner
		if s.Reach == "relay" && cb.OnCloudSettings != nil {
			label := "Sign in to Orca Cloud"
			if cb.CloudEmail != "" {
				label = "Account · " + cb.CloudEmail
			}
			if uikit.Button(c, label, p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
				cb.OnCloudSettings()
				return
			}
		} else if tailnet && !s.Loading {
			uikit.Alert(c, "Tailscale Direct · Connect your phone to the same tailnet.", p, uikit.AlertProps{
				Tone: uikit.ToneSuccess,
			})
		} else if lanDirect && !s.Loading {
			uikit.Alert(c, "Local Wi-Fi · Connect your phone to the same network as this computer.", p, uikit.AlertProps{
				Tone: uikit.ToneInfo,
			})
		}

		if s.ErrorMsg != "" {
			uikit.Alert(c, humanErrorTitle(s.ErrorMsg), p, uikit.AlertProps{
				Tone:        uikit.ToneDanger,
				Description: s.Guidance,
				Actions: func() {
					if s.ErrorMsg == "loopback_only" && cb.OnEnableLAN != nil && !s.ConfirmLANOpen {
						if uikit.Button(c, "Listen on network…", p, uikit.ButtonProps{
							Variant: uikit.BtnDefault,
							Size:    theme.SizeSM,
						}).Clicked() {
							s.ConfirmLANOpen = true
						}
					}
					if !s.Loading && cb.OnRequestOffer != nil {
						if uikit.Button(c, "Retry QR", p, uikit.ButtonProps{
							Variant: uikit.BtnPrimary,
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

		if s.ConfirmLANOpen && cb.OnEnableLAN != nil {
			uikit.Alert(c, "Restart local runtime on all network interfaces?", p, uikit.AlertProps{
				Tone:        uikit.ToneWarning,
				Description: "Rebinds orcad to 0.0.0.0 so Orca Mobile can reach this computer over Tailscale or Wi-Fi.",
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

		// 3. Signature Zero-Shift Pairing Passport Card (fixed 176x176 QR plate across Loading & Ready)
		if (s.QRBitmap != nil || s.Loading) && s.ErrorMsg == "" {
			ui.Row(c).FillWidth().Padding(theme.Space3, theme.Space4).Radius(theme.RadiusLG-2).
				Background(p.BgSurface).Border(1, p.Border).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
				if s.QRBitmap != nil && !s.Loading {
					ui.Box(c).Size(qrOuterSize, qrOuterSize).Padding(qrPad).Radius(theme.RadiusMD).
						Background(ui.Hex("#ffffff")).Border(1, p.BorderSubtle).Shrink(0).Children(func() {
						ui.Image(c, s.QRBitmap).Width(qrInnerSize).Height(qrInnerSize)
					})
				} else {
					ui.Column(c).Size(qrOuterSize, qrOuterSize).Radius(theme.RadiusMD).
						Background(p.FillTertiary).Border(1, p.BorderSubtle).Shrink(0).
						AlignItems(ui.Center).Justify(ui.Center).Gap(theme.Space2).Children(func() {
						uikit.Spinner(c, 18, p.TextMuted)
						ui.Text(c, "Preparing QR…").FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
					})
				}

				ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space3).Children(func() {
					ui.Column(c).FillWidth().Gap(theme.Space1).Children(func() {
						title := "Preparing encrypted pairing code"
						sub := "Verifying active network route on this computer…"
						if s.QRBitmap != nil && !s.Loading {
							title = "Scan with Orca Mobile"
							sub = "Point the Orca Mobile scanner at this code, or copy the one-time pairing URL."
						}
						ui.Text(c, title).FontSize(theme.FontMD).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
						ui.Text(c, sub).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
					})

					// Structured endpoint readout (tabular numerals, single-line ellipsis + full tooltip)
					ui.Row(c).FillWidth().MinHeight(32).Padding(theme.Space2, theme.Space3).Radius(theme.RadiusSM).
						Background(p.FillQuaternary).Border(1, p.BorderSubtle).Gap(theme.Space2).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.Globe).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
						epText := "Resolving address…"
						if s.Reach == "relay" && !s.Loading {
							epText = "Orca Relay"
						} else if !s.Loading && s.Endpoint != "" {
							epText = cleanEndpointHostPort(s.Endpoint)
						}
						ui.Text(c, epText).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).
							FontFeatures("tnum").TextColor(p.TextPrimary).Grow(1).MinWidth(0).
							SingleLine().Ellipsis("…").Tooltip(s.Endpoint)
						if !s.Loading && s.ConnectionMode != "" {
							uikit.Tag(c, formatConnectionMode(s.ConnectionMode), p, uikit.TagProps{Tone: uikit.ToneNeutral})
						}
					})

					// Single Primary CTA + Secondary Rotate action aligned on one horizontal row
					ui.Row(c).FillWidth().Gap(theme.Space2).AlignItems(ui.Center).Children(func() {
						copyText := "Copy Pairing URL"
						copyIcon := icons.Copy
						if s.Copied {
							copyText = "Copied URL"
							copyIcon = icons.Check
						}
						copyVariant := uikit.BtnPrimary
						if s.Loading || s.PairingURL == "" {
							copyVariant = uikit.BtnDefault
						}
						if uikit.Button(c, copyText, p, uikit.ButtonProps{
							Variant:  copyVariant,
							Size:     theme.SizeMD,
							Icon:     copyIcon,
							Label:    "Copy Pairing URL",
							Disabled: s.Loading || s.PairingURL == "",
						}).Clicked() && !s.Loading && s.PairingURL != "" && cb.OnCopyURL != nil {
							s.Copied = true
							cb.OnCopyURL(s.PairingURL)
						}
						if uikit.Button(c, "Rotate QR", p, uikit.ButtonProps{
							Variant:  uikit.BtnDefault,
							Size:     theme.SizeMD,
							Icon:     icons.Refresh,
							Tooltip:  "Invalidate unused QR code and generate a fresh one",
							Disabled: s.Loading,
						}).Clicked() && !s.Loading && cb.OnRequestOffer != nil {
							s.Copied = false
							s.Loading = true
							cb.OnRequestOffer(true, true)
						}
					})
				})
			})
		}

		// 4. Sanitized paired mobile device roster (zero raw tokens, excludes desktop/local-loopback rows)
		var mobileDevices []orcarpc.SanitizedPairedDevice
		for _, d := range s.Devices {
			if !isLocalDesktopDevice(d) {
				mobileDevices = append(mobileDevices, d)
			}
		}

		uikit.SectionGroup(c, fmt.Sprintf("Paired Devices (%d)", len(mobileDevices)), "", p, func() {
			uikit.SettingRow(c, "Authorized mobile devices", "Revoking a phone disconnects its live session immediately.", nil, p, func() {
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
			if len(mobileDevices) == 0 {
				theme.HDivider(c, p.BorderSubtle)
				uikit.SettingRow(c, "No phones paired yet", "Scan the QR code above in Orca Mobile to link your phone.", icons.Smartphone, p, nil)
			}
			for _, d := range mobileDevices {
				theme.HDivider(c, p.BorderSubtle)
				statusLabel := "Pending"
				tone := uikit.ToneWarning
				if d.LastSeenAt != nil && *d.LastSeenAt > 0 {
					statusLabel = "Paired"
					tone = uikit.ToneSuccess
				}
				name := d.Name
				if strings.TrimSpace(name) == "" {
					name = "Orca Mobile"
				}
				uikit.SettingRow(c.Key("mob-dev-"+d.DeviceID), name, formatDeviceSubtitle(d), icons.Smartphone, p, func() {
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
						} else if uikit.Button(c, "Unpair", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Clicked() {
							s.ConfirmRemoveID = d.DeviceID
						}
					}
				})
			}
		})
	})
}
