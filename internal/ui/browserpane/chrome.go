package browserpane

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func zoomLabel(z float64) string {
	return strconv.Itoa(int(z*100+0.5)) + "%"
}

func (v *paneView) findBar() {
	st, p := v.st, v.p
	result := ui.NewMemo(func() FindResult { return v.live.Get().Find })
	next := func(backward bool) {
		if query := st.findQuery.Peek(); query != "" {
			v.command(Command{Kind: CmdFind, Text: query, Next: true, Backward: backward})
		}
	}
	closeFind := func() {
		st.findOpen.Set(false)
		v.command(Command{Kind: CmdStopFind})
		v.command(Command{Kind: CmdFocusPage})
	}
	ui.Row().Style(barStyle).Children(func() {
		v.find = uikit.Input(st.findQuery, p, uikit.InputProps{
			Variant:     uikit.FieldFilled,
			Size:        theme.SizeSM,
			Prefix:      icons.Search,
			Placeholder: "Find in page",
			Label:       "Find in page",
			Grow:        true,
			AutoFocus:   v.focusFind,
		})
		v.focusFind = false
		ui.OnCleanup(func() { v.find = nil })
		v.find.OnChange(func() {
			if query := st.findQuery.Peek(); query == "" {
				v.command(Command{Kind: CmdStopFind})
			} else {
				v.command(Command{Kind: CmdFind, Text: query})
			}
		}).OnSubmit(func() { next(false) })
		v.find.OnShortcut(ui.Shift, ui.KeyEnter, func() { next(true) }).
			OnShortcut(0, ui.KeyEscape, closeFind)
		ui.Show(func() bool { return st.findQuery.Get() != "" }, func() {
			ui.Text(func() string {
				if r := result.Get(); r.Matches > 0 {
					return fmt.Sprintf("%d of %d", r.Active, r.Matches)
				}
				return "No results"
			}).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.NoShrink(true))
		})
		none := func() bool { return result.Get().Matches == 0 }
		v.icon(icons.ChevronUp, "Previous Match", none, func() { next(true) })
		v.icon(icons.ChevronDown, "Next Match", none, func() { next(false) })
		v.icon(icons.Close, "Close Find", nil, closeFind)
	})
	theme.HDivider(p.BorderSubtle)
}

var permissionNames = map[string]string{
	"camera":        "use your camera",
	"microphone":    "use your microphone",
	"geolocation":   "know your location",
	"notifications": "show notifications",
}

// prompt draws a question the page of key waits on.
func (v *paneView) prompt(key string, pr Prompt) {
	st, cb, p := v.st, v.cb, v.p
	clear := func() {
		st.authUser.Set("")
		st.authPass.Set("")
	}
	answer := func(allow bool) {
		if cb.OnAnswer != nil {
			cb.OnAnswer(key, PromptAnswer{ID: pr.ID, Allow: allow, Username: st.authUser.Peek(), Password: st.authPass.Peek()})
		}
		clear()
		st.Rev.Touch()
	}
	buttons := func(allowLabel, denyLabel string, danger bool) func() {
		return func() {
			uikit.Button(denyLabel, p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(func() { answer(false) })
			variant := uikit.BtnPrimary
			if danger {
				variant = uikit.BtnDanger
			}
			uikit.Button(allowLabel, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM}).OnClick(func() { answer(true) })
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10, 8, 10), s.NoShrink(true)).Children(func() {
		switch pr.Kind {
		case PromptAuth:
			title := pr.Host + " asks you to sign in"
			if pr.Proxy {
				title = "The proxy " + pr.Host + " asks you to sign in"
			}
			uikit.Alert(title, p, uikit.AlertProps{
				Tone:        uikit.ToneInfo,
				Description: rx.Const(realmText(pr.Realm)),
				Actions: func() {
					uikit.Input(st.authUser, p, uikit.InputProps{Variant: uikit.FieldFilled, Size: theme.SizeSM, Placeholder: "User name", Label: "User name", Width: 150})
					uikit.Input(st.authPass, p, uikit.InputProps{Variant: uikit.FieldFilled, Size: theme.SizeSM, Placeholder: "Password", Label: "Password", Width: 150}).
						Password(true).OnSubmit(func() { answer(true) })
					buttons("Sign In", "Cancel", false)()
				},
			})
		case PromptPermission:
			wants := make([]string, 0, len(pr.Permissions))
			for _, perm := range pr.Permissions {
				wants = append(wants, cmpOr(permissionNames[perm], perm))
			}
			uikit.Alert(siteName(pr.Origin)+" wants to "+strings.Join(wants, " and "), p, uikit.AlertProps{
				Tone:    uikit.ToneInfo,
				Actions: buttons("Allow", "Block", false),
			})
		case PromptCertificate:
			uikit.Alert("The certificate of "+pr.Host+" is not trusted", p, uikit.AlertProps{
				Tone:        uikit.ToneDanger,
				Description: rx.Const(cmpOr(pr.Detail, "Someone may be impersonating the site.") + " Continue only for a server you run yourself."),
				Actions:     buttons("Continue Anyway", "Go Back", true),
			})
		case PromptExternalApp:
			uikit.Alert("Open this link in another app?", p, uikit.AlertProps{
				Tone:        uikit.ToneWarning,
				Description: rx.Const(pr.URL),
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

func (v *paneView) downloads() {
	p := v.p
	// Newest first.
	ids := ui.NewMemoFunc(func() []uint64 {
		list := v.live.Get().Downloads
		ids := make([]uint64, len(list))
		for i, d := range list {
			ids[len(list)-1-i] = d.ID
		}
		return ids
	}, slices.Equal)
	theme.HDivider(p.BorderSubtle)
	ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10, 6, 10), s.Gap(8), s.Align(s.Center), s.Background(p.BgPanel), s.NoShrink(true)).Children(func() {
		ui.Icon(icons.Download).Style(s.Width(14), s.Height(14), s.TextColor(p.TextMuted), s.NoShrink(true))
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
			ui.For(ids, func(id uint64) uint64 { return id }, v.download)
		})
	})
}

func (v *paneView) download(id uint64) {
	p := v.p
	var last Download
	d := ui.NewMemo(func() Download {
		for _, d := range v.live.Get().Downloads {
			if d.ID == id {
				last = d
			}
		}
		return last
	})
	button := func(icon *ui.SVG, title string, kind CommandKind) {
		uikit.ActionIcon(icon, p, uikit.ActionIconProps{BoxSize: 20, GlyphSize: 11, Title: title}).
			OnClick(func() { v.command(Command{Kind: kind, Download: id}) })
	}
	ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Padding(4, 8, 4, 8), s.Radius(theme.RadiusSM), s.Background(p.BgSurface), s.MaxWidth(280)).Children(func() {
		ui.Column().Style(s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(func() string { return d.Get().Name }).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(func() string { return downloadStatus(d.Get()) }).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted), s.SingleLine(true))
		})
		ui.Show(func() bool { return d.Get().Done }, func() {
			ui.Show(func() bool { return d.Get().Err == "" }, func() { button(icons.Folder, "Show in Folder", CmdShowDownload) })
			button(icons.Close, "Remove from List", CmdDismissDownload)
		}, func() { button(icons.Close, "Cancel Download", CmdCancelDownload) })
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
