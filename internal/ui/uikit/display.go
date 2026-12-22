package uikit

import (
	"fmt"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Tone enumerates semantic color roles for Tags, Badges, and Alerts.
type Tone int

const (
	ToneNeutral Tone = iota
	ToneAccent
	ToneInfo
	ToneSuccess
	ToneWarning
	ToneDanger
)

// TagProps configures a Tag or status pill.
type TagProps struct {
	Tone     Tone
	Outlined bool
	Solid    bool
	Round    bool
	Tabular  bool
	Icon     *ui.SVG
	Closable bool
	OnClose  func()
	// CloseLabel names what the close button removes.
	CloseLabel string
}

// Tag renders a compact semantic tag or closable attachment chip.
func Tag[S ui.StringValue](label S, p theme.Palette, props TagProps) ui.Element {
	rad := theme.RadiusXS

	if props.Round {
		rad = theme.RadiusPill
	}
	bg, bdr, fg := toneColors(p, props.Tone, props.Outlined, props.Solid)

	el := ui.Row().Style(s.Height(22), s.Padding(0, theme.Space2, 0, theme.Space2), s.Gap(theme.Space1), s.Radius(rad), s.Align(s.Center), s.NoShrink(true), s.Background(bg))
	if outlined := props.Outlined || props.Solid; outlined {
		el.Style(s.BorderWidth(1), s.BorderColor(bdr))
	}
	el.Children(func() {
		if props.Icon != nil {
			ui.Icon(props.Icon).Style(s.Width(12), s.Height(12), s.TextColor(fg), s.NoShrink(true))
		}
		txt := ui.Text(label).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(fg), s.SingleLine(true))
		if props.Tabular {
			txt.Style(s.FontFeatures("tnum"))
		}
		if props.Closable {
			cls := ui.ButtonBase().Style(s.Width(14), s.Height(14), s.Radius(theme.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				s.TextColor(p.TextMuted), s.Hover(s.Background(p.FillSecondary), s.TextColor(p.TextPrimary)))
			cls.Label("Remove " + props.CloseLabel)
			cls.Children(func() { ui.Icon(icons.Close).Style(s.Width(10), s.Height(10)) })
			cls.OnClick(func() {
				if props.OnClose != nil {
					props.OnClose()
				}
			})
		}
	})
	return el
}

// StatusBadge is a concise shorthand for semantic status pills in Settings, Git, and Runtime views.
func StatusBadge[S ui.StringValue](label S, tone Tone, p theme.Palette) ui.Element {
	return Tag(label, p, TagProps{Tone: tone, Round: true})
}

func toneColors(p theme.Palette, tone Tone, outlined, solid bool) (bg, border, fg s.Color) {
	var base, soft, bdr s.Color
	switch tone {
	case ToneAccent:
		base, soft, bdr = p.Accent, p.AccentSoft, p.Accent.Alpha(0.3)
	case ToneInfo:
		base, soft, bdr = p.Info, p.InfoSoft, p.InfoBorder
	case ToneSuccess:
		base, soft, bdr = p.Success, p.SuccessSoft, p.SuccessBorder
	case ToneWarning:
		base, soft, bdr = p.Warning, p.WarningSoft, p.WarningBorder
	case ToneDanger:
		base, soft, bdr = p.Danger, p.DangerSoft, p.DangerBorder
	default:
		base, soft, bdr = p.TextSecondary, p.FillTertiary, p.BorderSubtle
	}
	if solid {
		if tone == ToneDanger {
			return base, base, p.DangerText
		}
		return base, base, p.SolidText
	}
	if outlined {
		return s.Transparent, bdr, base
	}
	return soft, s.Transparent, base
}

// Hotkey renders platform-aware keyboard shortcut keycaps (e.g. "mod+shift+p" -> ⌘ ⇧ P on macOS, Ctrl+Shift+P elsewhere).
func Hotkey(keys string, compact bool, p theme.Palette) ui.Element {
	isMac := runtime.GOOS == "darwin"
	parts := parseHotkeyParts(keys)
	if len(parts) == 0 {
		return ui.Box()
	}

	if compact {
		capEl := ui.Row().Style(s.Height(18), s.Padding(0, 5, 0, 5), s.Gap(3), s.Radius(theme.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.FillTertiary), s.BorderWidth(1), s.BorderColor(p.BorderSubtle))
		capEl.Children(func() {
			for i, part := range parts {
				if i > 0 && !isMac {
					ui.Text("+").Style(s.FontSize(9.5), s.TextColor(p.TextMuted), s.SingleLine(true))
				}
				renderHotkeyPart(part, isMac, p.TextSecondary)
			}
		})
		return capEl
	}

	row := ui.Row().Style(s.Gap(3), s.Align(s.Center), s.NoShrink(true))
	row.Children(func() {
		for _, part := range parts {
			capEl := ui.Row().Style(s.Height(21), s.MinWidth(21), s.Padding(0, 6, 0, 6), s.Radius(theme.RadiusSM-1), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.FillTertiary), s.BorderWidth(1), s.BorderColor(p.BorderSubtle))
			capEl.Children(func() {
				renderHotkeyPart(part, isMac, p.TextSecondary)
			})
		}
	})
	return row
}

func renderHotkeyPart(raw string, isMac bool, col s.Color) {
	k := strings.ToLower(strings.TrimSpace(raw))
	switch k {
	case "mod", "cmd", "command", "meta":
		if isMac {
			ui.Icon(icons.KeyCommand).Style(s.Width(10.5), s.Height(10.5), s.TextColor(col))
		} else {
			ui.Text("Ctrl").Style(s.FontSize(10.5), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(col), s.SingleLine(true))
		}
	case "shift":
		if isMac {
			ui.Icon(icons.KeyShift).Style(s.Width(11), s.Height(11), s.TextColor(col))
		} else {
			ui.Text("Shift").Style(s.FontSize(10.5), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(col), s.SingleLine(true))
		}
	case "alt", "option", "opt":
		if isMac {
			ui.Icon(icons.KeyOption).Style(s.Width(10.5), s.Height(10.5), s.TextColor(col))
		} else {
			ui.Text("Alt").Style(s.FontSize(10.5), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(col), s.SingleLine(true))
		}
	case "enter", "return":
		if isMac {
			ui.Icon(icons.KeyEnter).Style(s.Width(10.5), s.Height(10.5), s.TextColor(col))
		} else {
			ui.Text("Enter").Style(s.FontSize(10.5), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(col), s.SingleLine(true))
		}
	case "esc", "escape":
		ui.Text("Esc").Style(s.FontSize(10.5), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(col), s.SingleLine(true))
	case "backslash", `\`:
		ui.Text(`\`).Style(s.FontSize(10.5), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(col), s.SingleLine(true))
	case "comma", ",":
		ui.Text(",").Style(s.FontSize(11), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(col), s.SingleLine(true))
	default:
		r := []rune(raw)
		if len(r) == 1 {
			r[0] = unicode.ToUpper(r[0])
		}
		ui.Text(string(r)).Style(s.FontSize(10.5), s.FontWeight(s.Weight(theme.WeightSemibold)), s.FontFeatures("tnum"), s.TextColor(col), s.SingleLine(true))
	}
}

func parseHotkeyParts(keys string) []string {
	raw := strings.ReplaceAll(keys, "++", "+plus")
	var out []string
	for _, seg := range strings.Split(raw, "+") {
		seg = strings.TrimSpace(seg)
		switch seg {
		case "":
		case "plus":
			out = append(out, "+")
		default:
			out = append(out, seg)
		}
	}
	return out
}

// SpaceAvatar renders a workspace Space's color mark: a vivid rounded swatch
// centered in a size×size slot, so rows keep their alignment without a monogram.
func SpaceAvatar(fill s.Color, size float32) ui.Element {
	if size <= 0 {
		size = 18
	}
	mark := size * 0.56
	slot := ui.Row().Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center))
	slot.Children(func() {
		ui.Box().Style(s.Width(mark), s.Height(mark), s.Radius(mark*0.3), s.NoShrink(true), s.Background(fill))
	})
	return slot
}

// AgentStatus renders the agent urgency indicator:
//   - Working: spinning LoaderCircle in UrgencyWorking
//   - Blocked: "Needs you" pill (or compact "!" chip) in DangerSoft + UrgencyBlocked
//   - Done:    7px solid dot in UrgencyDone
//   - Idle:    7px hollow 1.5px ring in UrgencyIdle
//
// It follows u.
func AgentStatus(u func() state.Urgency, compact bool, p theme.Palette) {
	ui.DynamicOn(u, func(u state.Urgency) { agentStatus(u, compact, p) })
}

func agentStatus(u state.Urgency, compact bool, p theme.Palette) {
	switch u {
	case state.UrgencyWorking:
		Spinner(12, p.UrgencyWorking)
	case state.UrgencyBlocked:
		if compact {
			ui.Row().Style(s.Width(15), s.Height(15), s.Radius(theme.RadiusXS), s.NoShrink(true), s.Background(p.UrgencyBlocked.Alpha(.1)), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("!").Style(s.FontSize(10), s.FontWeight(700), s.TextColor(p.UrgencyBlocked), s.SingleLine(true))
			})
		} else {
			ui.Row().Style(s.Height(18), s.Padding(0, 6, 0, 6), s.Radius(theme.RadiusXS+1), s.NoShrink(true), s.Background(p.UrgencyBlocked.Alpha(.1)), s.Align(s.Center)).Children(func() {
				ui.Text("Needs you").Style(s.FontSize(10.5), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.UrgencyBlocked), s.SingleLine(true))
			})
		}
	case state.UrgencyDone:
		ui.Icon(icons.Check).Style(s.Width(12), s.Height(12), s.TextColor(p.UrgencyDone), s.NoShrink(true))
	default:
		ui.Box().Style(s.Width(7), s.Height(7), s.Radius(theme.RadiusPill), s.NoShrink(true), s.BorderWidth(1.5), s.BorderColor(p.UrgencyIdle))
	}
}

// FormatElapsed shows a compact age for sidebar activity.
func FormatElapsed(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		return ""
	}
	if d < time.Minute {
		return "<1m"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
