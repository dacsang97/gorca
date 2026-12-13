package browserpane

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func zoomLabel(z float64) string {
	return strconv.Itoa(int(z*100+0.5)) + "%"
}

func renderFindBar(c *ui.Context, st *State, live Live, command func(Command), p theme.Palette) {
	ui.Row(c).FillWidth().Height(theme.ToolbarH).PaddingX(10).Gap(5).AlignItems(ui.Center).Background(p.BgPanel).Children(func() {
		inp := uikit.Input(c, &st.findQuery, p, uikit.InputProps{
			Variant:     uikit.FieldFilled,
			Size:        theme.SizeSM,
			Prefix:      icons.Search,
			Placeholder: "Find in page",
			Label:       "Find in page",
			Grow:        true,
		})
		if st.focusFind {
			st.focusFind = false
			inp.Focus()
		}
		if inp.Changed() {
			if st.findQuery == "" {
				command(Command{Kind: CmdStopFind})
			} else {
				command(Command{Kind: CmdFind, Text: st.findQuery})
			}
		}
		next := func(backward bool) {
			if st.findQuery != "" {
				command(Command{Kind: CmdFind, Text: st.findQuery, Next: true, Backward: backward})
			}
		}
		if inp.Submitted() {
			next(false)
		}
		if inp.Shortcut(ui.Shift, ui.KeyEnter) {
			next(true)
		}
		if st.findQuery != "" {
			label := "No results"
			if live.Find.Matches > 0 {
				label = fmt.Sprintf("%d of %d", live.Find.Active, live.Find.Matches)
			}
			ui.Text(c, label).FontSize(theme.FontSM).TextColor(p.TextMuted).Shrink(0)
		}
		if uikit.ActionIcon(c, icons.ChevronUp, p, uikit.ActionIconProps{
			BoxSize: theme.ControlXS, GlyphSize: 13.5, Title: "Previous Match", Disabled: live.Find.Matches == 0,
		}).Clicked() {
			next(true)
		}
		if uikit.ActionIcon(c, icons.ChevronDown, p, uikit.ActionIconProps{
			BoxSize: theme.ControlXS, GlyphSize: 13.5, Title: "Next Match", Disabled: live.Find.Matches == 0,
		}).Clicked() {
			next(false)
		}
		closeFind := uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{
			BoxSize: theme.ControlXS, GlyphSize: 13.5, Title: "Close Find",
		}).Clicked()
		if closeFind || inp.Shortcut(0, ui.KeyEscape) {
			st.findOpen = false
			command(Command{Kind: CmdStopFind})
			command(Command{Kind: CmdFocusPage})
		}
	})
	theme.HDivider(c, p.BorderSubtle)
}

var permissionNames = map[string]string{
	"camera":        "use your camera",
	"microphone":    "use your microphone",
	"geolocation":   "know your location",
	"notifications": "show notifications",
}

func renderPrompt(c *ui.Context, st *State, key string, pr Prompt, cb Callbacks) {
	p := cb.Palette
	if st.promptID != pr.ID {
		st.promptID = pr.ID
		st.authUser, st.authPass = "", ""
	}
	answer := func(allow bool) {
		if cb.OnAnswer != nil {
			cb.OnAnswer(key, PromptAnswer{ID: pr.ID, Allow: allow, Username: st.authUser, Password: st.authPass})
		}
		st.authUser, st.authPass = "", ""
	}
	buttons := func(allowLabel, denyLabel string, danger bool) func() {
		return func() {
			if uikit.Button(c, denyLabel, p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Clicked() {
				answer(false)
			}
			variant := uikit.BtnPrimary
			if danger {
				variant = uikit.BtnDanger
			}
			if uikit.Button(c, allowLabel, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM}).Clicked() {
				answer(true)
			}
		}
	}
	ui.Column(c).FillWidth().Padding(8, 10, 8, 10).Shrink(0).Children(func() {
		switch pr.Kind {
		case PromptAuth:
			title := pr.Host + " asks you to sign in"
			if pr.Proxy {
				title = "The proxy " + pr.Host + " asks you to sign in"
			}
			uikit.Alert(c, title, p, uikit.AlertProps{
				Tone:        uikit.ToneInfo,
				Description: realmText(pr.Realm),
				Actions: func() {
					uikit.Input(c.Key("auth-user"), &st.authUser, p, uikit.InputProps{Variant: uikit.FieldFilled, Size: theme.SizeSM, Placeholder: "User name", Label: "User name", Width: 150})
					pass := uikit.Input(c.Key("auth-pass"), &st.authPass, p, uikit.InputProps{Variant: uikit.FieldFilled, Size: theme.SizeSM, Placeholder: "Password", Label: "Password", Width: 150}).Password()
					if pass.Submitted() {
						answer(true)
						return
					}
					buttons("Sign In", "Cancel", false)()
				},
			})
		case PromptPermission:
			wants := make([]string, 0, len(pr.Permissions))
			for _, perm := range pr.Permissions {
				wants = append(wants, cmpOr(permissionNames[perm], perm))
			}
			uikit.Alert(c, siteName(pr.Origin)+" wants to "+strings.Join(wants, " and "), p, uikit.AlertProps{
				Tone:    uikit.ToneInfo,
				Actions: buttons("Allow", "Block", false),
			})
		case PromptCertificate:
			uikit.Alert(c, "The certificate of "+pr.Host+" is not trusted", p, uikit.AlertProps{
				Tone:        uikit.ToneDanger,
				Description: cmpOr(pr.Detail, "Someone may be impersonating the site.") + " Continue only for a server you run yourself.",
				Actions:     buttons("Continue Anyway", "Go Back", true),
			})
		case PromptExternalApp:
			uikit.Alert(c, "Open this link in another app?", p, uikit.AlertProps{
				Tone:        uikit.ToneWarning,
				Description: pr.URL,
				Actions:     buttons("Open", "Cancel", false),
			})
		}
	})
}

func realmText(realm string) string {
	if realm == "" {
		return ""
	}
	return "Realm: " + realm
}

func siteName(origin string) string {
	if i := strings.Index(origin, "://"); i >= 0 {
		return origin[i+3:]
	}
	return origin
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func renderDownloads(c *ui.Context, downloads []Download, command func(Command), p theme.Palette) {
	theme.HDivider(c, p.BorderSubtle)
	ui.Row(c).FillWidth().PaddingX(10).PaddingY(6).Gap(8).AlignItems(ui.Center).Background(p.BgPanel).Shrink(0).Children(func() {
		ui.Icon(c, icons.Download).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
		ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Clip().Children(func() {
			for i := len(downloads) - 1; i >= 0; i-- {
				d := downloads[i]
				ui.Row(c.Key(d.ID)).Gap(4).AlignItems(ui.Center).PaddingX(8).PaddingY(4).Radius(theme.RadiusSM).Background(p.BgSurface).MaxWidth(280).Children(func() {
					ui.Column(c).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, d.Name).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
						ui.Text(c, downloadStatus(d)).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
					})
					if !d.Done {
						if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{BoxSize: 20, GlyphSize: 11, Title: "Cancel Download"}).Clicked() {
							command(Command{Kind: CmdCancelDownload, Download: d.ID})
						}
						return
					}
					if d.Err == "" && uikit.ActionIcon(c, icons.Folder, p, uikit.ActionIconProps{BoxSize: 20, GlyphSize: 11, Title: "Show in Folder"}).Clicked() {
						command(Command{Kind: CmdShowDownload, Download: d.ID})
					}
					if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{BoxSize: 20, GlyphSize: 11, Title: "Remove from List"}).Clicked() {
						command(Command{Kind: CmdDismissDownload, Download: d.ID})
					}
				})
			}
		})
	})
}

func downloadStatus(d Download) string {
	switch {
	case d.Done && d.Err != "":
		return d.Err
	case d.Done:
		return "Saved · " + byteSize(d.Received)
	case d.Total > 0:
		return fmt.Sprintf("%d%% · %s of %s", d.Received*100/d.Total, byteSize(d.Received), byteSize(d.Total))
	default:
		return byteSize(d.Received)
	}
}

func byteSize(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
