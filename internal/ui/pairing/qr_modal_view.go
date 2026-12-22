package pairing

import (
	"net"
	"net/url"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	qrInnerSize = float32(168)
	qrPad       = theme.Space1
	qrOuterSize = qrInnerSize + 2*qrPad
)

var qrPaper = style.Hex("#ffffff")

// view is one opening of the modal.
type view struct {
	s     *State
	p     theme.Palette
	cb    Callbacks
	offer *ui.Memo[offer]
}

// offer is what the modal shows of the State. It never holds the pairing URL.
type offer struct {
	loading, hasURL, copied   bool
	reach, endpoint, mode     string
	problem, guidance         string
	qr                        *ui.Bitmap
	tailnet, lan              bool // how the endpoint is reached
	canEnableLAN, confirmLAN  bool
	confirmRemove, cloudEmail string
}

// ready reports a code to scan.
func (o offer) ready() bool { return o.qr != nil && !o.loading }

func (s *State) offer(cb Callbacks) offer {
	o := offer{
		loading: s.Loading, hasURL: s.PairingURL != "", copied: s.Copied,
		reach: s.Reach, endpoint: s.Endpoint, mode: s.ConnectionMode,
		problem: s.ErrorMsg, guidance: s.Guidance, qr: s.QRBitmap,
		canEnableLAN: cb.OnEnableLAN != nil && (cb.CanEnableLAN == nil || cb.CanEnableLAN()),
		confirmLAN:   s.ConfirmLANOpen, confirmRemove: s.ConfirmRemoveID,
	}
	if cb.CloudEmail != nil {
		o.cloudEmail = cb.CloudEmail()
	}
	if endpoint, err := url.Parse(s.Endpoint); err == nil && !s.Loading {
		if host := endpoint.Hostname(); host != "" {
			o.tailnet = orcad.TailnetHost(host) != ""
			o.lan = !o.tailnet && !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback()
		}
	}
	return o
}

// RenderModal makes the pairing dialog, which shows while s.Open. It runs once
// per mount and follows s.Rev and the functions of cb.
func RenderModal(s *State, cb Callbacks) {
	open := rx.Mirror(func() bool { s.Rev.Track(); return s.Open })
	// An offer that arrives after the modal closed is scrubbed too.
	ui.Watch(func() bool {
		s.Rev.Track()
		return !s.Open && (s.PairingURL != "" || s.QRBitmap != nil)
	}, func(leftover, _ bool) {
		if leftover {
			s.Clear()
			s.Rev.Touch()
		}
	})
	uikit.Modal(open, cb.Palette, uikit.ModalProps{
		Title:    "Pair Orca Mobile App",
		Subtitle: "Connect over Orca Relay, Tailscale or Wi-Fi. Traffic is end-to-end encrypted.",
		Width:    556,
		NoFooter: true,
		OnClose: func() {
			s.Close()
			if cb.OnClose != nil {
				cb.OnClose()
			}
		},
	}, func() {
		v := &view{s: s, p: cb.Palette, cb: cb}
		// The dialog keeps its look while it fades out, when the State is
		// scrubbed already.
		var last offer
		v.offer = rx.Derive(func() offer {
			if now := s.offer(cb); s.Open {
				last = now
			}
			return last
		}, &s.Rev)
		if cb.OnChangeReach != nil || cb.OnRequestOffer != nil {
			v.routeSwitcher()
		}
		v.routeNotice()
		v.problemAlert()
		v.confirmLAN()
		ui.Show(v.is(func(o offer) bool { return (o.qr != nil || o.loading) && o.problem == "" }), v.passport)
		v.roster()
	})
}

func (v *view) is(cond func(offer) bool) func() bool {
	return func() bool { return cond(v.offer.Get()) }
}

func (v *view) text(get func(offer) string) func() string {
	return func() string { return get(v.offer.Get()) }
}

// do returns a handler that runs edit and tells the views of the State.
func (v *view) do(edit func()) func() {
	return func() {
		edit()
		v.s.Rev.Touch()
	}
}

func (v *view) button(text string, variant uikit.ButtonVariant, icon *ui.SVG, click func()) {
	uikit.Button(text, v.p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Icon: icon}).OnClick(v.do(click))
}

// requestOffer asks for a code anew, unless one is on its way.
func (v *view) requestOffer(rotate bool) {
	if v.s.Loading || v.cb.OnRequestOffer == nil {
		return
	}
	v.s.Loading = true
	v.cb.OnRequestOffer(true, rotate)
}

func (v *view) routeSwitcher() {
	s, p, cb := v.s, v.p, v.cb
	ui.Row().Style(style.Width(style.Fill), style.Gap(theme.Space3), style.Align(style.Center)).Children(func() {
		ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(theme.Space2), style.Align(style.Center)).Children(func() {
			ui.Text("Network route").Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextSecondary), style.SingleLine(true))
			ui.Show(v.is(func(o offer) bool { return o.tailnet }), func() { uikit.Tag("Tailscale", p, uikit.TagProps{Tone: uikit.ToneSuccess}) })
			ui.Show(v.is(func(o offer) bool { return o.lan }), func() { uikit.Tag("Local Wi-Fi", p, uikit.TagProps{Tone: uikit.ToneInfo}) })
		})
		route := rx.Mirror(func() int { return reachToIndex(v.offer.Get().reach) })
		uikit.Segmented(route, []string{"Automatic", "Tailscale", "LAN", "Orca Relay"}, p, uikit.SegmentedProps{
			Size: theme.SizeSM,
			OnChange: func(i int) {
				if s.Loading {
					// The route of the offer on its way stays.
					route.Set(reachToIndex(s.Reach))
					return
				}
				s.Reach = mobileReachValues[i]
				s.ErrorMsg, s.Guidance, s.Copied, s.Loading = "", "", false, true
				if cb.OnChangeReach != nil {
					cb.OnChangeReach(s.Reach)
				} else {
					cb.OnRequestOffer(true, false)
				}
				s.Rev.Touch()
			},
		})
	})
}

// routeNotice says what the route needs of the phone, or of the account.
func (v *view) routeNotice() {
	p, cb := v.p, v.cb
	ui.Show(v.is(func(o offer) bool { return o.reach == "relay" && cb.OnCloudSettings != nil }), func() {
		uikit.Button(v.text(func(o offer) string {
			if o.cloudEmail != "" {
				return "Account · " + o.cloudEmail
			}
			return "Sign in to Orca Cloud"
		}), p, uikit.ButtonProps{Size: theme.SizeSM}).OnClick(v.do(cb.OnCloudSettings))
	}, func() {
		ui.Show(v.is(func(o offer) bool { return o.tailnet }), func() {
			uikit.Alert("Tailscale Direct · Connect your phone to the same tailnet.", p, uikit.AlertProps{Tone: uikit.ToneSuccess})
		})
		ui.Show(v.is(func(o offer) bool { return o.lan }), func() {
			uikit.Alert("Local Wi-Fi · Connect your phone to the same network as this computer.", p, uikit.AlertProps{Tone: uikit.ToneInfo})
		})
	})
}

func (v *view) problemAlert() {
	s := v.s
	ui.Show(v.is(func(o offer) bool { return o.problem != "" }), func() {
		uikit.Alert(v.text(func(o offer) string { return humanErrorTitle(o.problem) }), v.p, uikit.AlertProps{
			Tone:        uikit.ToneDanger,
			Description: v.text(func(o offer) string { return o.guidance }),
			Actions: func() {
				ui.Show(v.is(func(o offer) bool { return o.problem == "loopback_only" && o.canEnableLAN && !o.confirmLAN }), func() {
					v.button("Listen on network…", uikit.BtnDefault, nil, func() { s.ConfirmLANOpen = true })
				})
				ui.Show(v.is(func(o offer) bool { return !o.loading && v.cb.OnRequestOffer != nil }), func() {
					v.button("Retry QR", uikit.BtnPrimary, icons.Refresh, func() {
						s.ErrorMsg = ""
						v.requestOffer(false)
					})
				})
			},
		})
	})
}

func (v *view) confirmLAN() {
	s := v.s
	ui.Show(v.is(func(o offer) bool { return o.confirmLAN && o.canEnableLAN }), func() {
		uikit.Alert("Restart local runtime on all network interfaces?", v.p, uikit.AlertProps{
			Tone:        uikit.ToneWarning,
			Description: rx.Const("Rebinds orcad to 0.0.0.0 so Orca Mobile can reach this computer over Tailscale or Wi-Fi."),
			Actions: func() {
				v.button("Cancel", uikit.BtnDefault, nil, func() { s.ConfirmLANOpen = false })
				v.button("Confirm LAN Restart", uikit.BtnPrimary, nil, func() {
					s.ConfirmLANOpen = false
					v.cb.OnEnableLAN()
				})
			},
		})
	})
}

// passport is the card with the code. Its plate has one size while the code
// loads and once it shows, so nothing below moves.
func (v *view) passport() {
	p := v.p
	plate := style.Of(style.Width(qrOuterSize), style.Height(qrOuterSize), style.Radius(theme.RadiusMD), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.NoShrink(true))
	ui.Row().Style(style.Width(style.Fill), style.Padding(theme.Space3, theme.Space4), style.Radius(theme.RadiusLG-2), style.Background(p.BgSurface),
		style.BorderWidth(1), style.BorderColor(p.Border), style.Gap(theme.Space4), style.Align(style.Center)).Children(func() {
		ui.DynamicOn(func() *ui.Bitmap {
			if o := v.offer.Get(); o.ready() {
				return o.qr
			}
			return nil
		}, func(code *ui.Bitmap) {
			if code != nil {
				ui.Box().Style(plate, style.Padding(qrPad), style.Background(qrPaper)).Children(func() {
					ui.Image(code).Style(style.Width(qrInnerSize), style.Height(qrInnerSize))
				})
				return
			}
			ui.Column().Style(plate, style.Background(p.FillTertiary), style.Align(style.Center), style.Justify(style.Center), style.Gap(theme.Space2)).Children(func() {
				uikit.Spinner(18, p.TextMuted)
				ui.Text("Preparing QR…").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.SingleLine(true))
			})
		})
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(theme.Space3)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Space1)).Children(func() {
				ui.Text(v.text(func(o offer) string {
					if o.ready() {
						return "Scan with Orca Mobile"
					}
					return "Preparing encrypted pairing code"
				})).Style(style.FontSize(theme.FontMD), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary))
				ui.Text(v.text(func(o offer) string {
					if o.ready() {
						return "Point the Orca Mobile scanner at this code, or copy the one-time pairing URL."
					}
					return "Verifying active network route on this computer…"
				})).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted))
			})
			v.endpointReadout()
			v.passportActions()
		})
	})
}

func (v *view) endpointReadout() {
	p := v.p
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(theme.Space2, theme.Space3), style.Radius(theme.RadiusSM), style.Background(p.FillQuaternary),
		style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Gap(theme.Space2), style.Align(style.Center)).Children(func() {
		ui.Icon(icons.Globe).Style(style.Width(13), style.Height(13), style.TextColor(p.TextMuted), style.NoShrink(true))
		ui.Text(v.text(func(o offer) string {
			switch {
			case o.loading:
			case o.reach == "relay":
				return "Orca Relay"
			case o.endpoint != "":
				return cleanEndpointHostPort(o.endpoint)
			}
			return "Resolving address…"
		})).Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), style.FontFeatures("tnum"), style.TextColor(p.TextPrimary),
			style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(v.text(func(o offer) string { return o.endpoint }))
		mode := v.text(func(o offer) string {
			if o.loading {
				return ""
			}
			return formatConnectionMode(o.mode)
		})
		ui.Show(func() bool { return mode() != "" }, func() { uikit.Tag(mode, p, uikit.TagProps{Tone: uikit.ToneNeutral}) })
	})
}

func (v *view) passportActions() {
	s, p, cb := v.s, v.p, v.cb
	canCopy := v.is(func(o offer) bool { return !o.loading && o.hasURL })
	ui.Row().Style(style.Width(style.Fill), style.Gap(theme.Space2), style.Align(style.Center)).Children(func() {
		ui.DynamicOn(canCopy, func(ready bool) {
			variant := uikit.BtnDefault
			if ready {
				variant = uikit.BtnPrimary
			}
			copied := v.is(func(o offer) bool { return o.copied })
			// The icon follows copied, which ButtonProps.Icon does not.
			uikit.Button(v.text(func(o offer) string {
				if o.copied {
					return "Copied URL"
				}
				return "Copy Pairing URL"
			}), p, uikit.ButtonProps{
				Variant: variant, Size: theme.SizeMD, Label: "Copy Pairing URL", Disabled: rx.Not(canCopy),
			}).Style(style.PaddingX(theme.Space3), style.Gap(theme.Space2)).OnClick(v.do(func() {
				if !s.Loading && s.PairingURL != "" && cb.OnCopyURL != nil {
					s.Copied = true
					cb.OnCopyURL(s.PairingURL)
				}
			})).Children(func() {
				ui.Icon(func() *ui.SVG {
					if copied() {
						return icons.Check
					}
					return icons.Copy
				}).Style(style.Width(16), style.Height(16), style.NoShrink(true), style.Order(-1))
			})
		})
		uikit.Button("Rotate QR", p, uikit.ButtonProps{
			Variant:  uikit.BtnDefault,
			Size:     theme.SizeMD,
			Icon:     icons.Refresh,
			Tooltip:  "Invalidate unused QR code and generate a fresh one",
			Disabled: v.is(func(o offer) bool { return o.loading }),
		}).OnClick(v.do(func() {
			if cb.OnRequestOffer != nil {
				s.Copied = false
				v.requestOffer(true)
			}
		}))
	})
}
