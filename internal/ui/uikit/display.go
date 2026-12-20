package uikit

import (
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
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
}

// Tag renders a compact semantic tag or closable attachment chip.
func Tag(c *ui.Context, label string, p theme.Palette, props TagProps) ui.Element {
	rad := theme.RadiusXS

	if props.Round {
		rad = theme.RadiusPill
	}
	bg, bdr, fg := toneColors(p, props.Tone, props.Outlined, props.Solid)

	el := ui.Row(c).Height(22).PaddingX(theme.Space2).Gap(theme.Space1).Radius(rad).
		AlignItems(ui.Center).Shrink(0).Background(bg)
	if bdr.A > 0 {
		el.Border(1, bdr)
	}
	el.Children(func() {
		if props.Icon != nil {
			ui.Icon(c, props.Icon).Size(12, 12).TextColor(fg).Shrink(0)
		}
		txt := ui.Text(c, label).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(fg).SingleLine()
		if props.Tabular {
			txt.FontFeatures("tnum")
		}
		if props.Closable {
			cls := ui.ButtonBase(c.Key("close-tag-"+label)).Size(14, 14).Radius(theme.RadiusXS).
				AlignItems(ui.Center).Justify(ui.Center).Label("Remove " + label).Cursor(ui.CursorPointer)
			clsCol := p.TextMuted
			if cls.Hovered() {
				cls.Background(p.FillSecondary)
				clsCol = p.TextPrimary
			}
			cls.Children(func() {
				ui.Icon(c, icons.Close).Size(10, 10).TextColor(clsCol)
			})
			if cls.Clicked() && props.OnClose != nil {
				props.OnClose()
			}
		}
	})
	return el
}

// StatusBadge is a concise shorthand for semantic status pills in Settings, Git, and Runtime views.
func StatusBadge(c *ui.Context, label string, tone Tone, p theme.Palette) ui.Element {
	return Tag(c, label, p, TagProps{Tone: tone, Round: true})
}

func toneColors(p theme.Palette, tone Tone, outlined, solid bool) (bg, border, fg ui.Color) {
	var base, soft, bdr ui.Color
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
		return ui.Transparent, bdr, base
	}
	return soft, ui.Transparent, base
}

// Hotkey renders platform-aware keyboard shortcut keycaps (e.g. "mod+shift+p" -> ⌘ ⇧ P on macOS, Ctrl+Shift+P elsewhere).
func Hotkey(c *ui.Context, keys string, compact bool, p theme.Palette) ui.Element {
	isMac := runtime.GOOS == "darwin"
	parts := parseHotkeyParts(keys)
	if len(parts) == 0 {
		return ui.Box(c)
	}

	if compact {
		capEl := ui.Row(c).Height(18).PaddingX(5).Gap(3).Radius(theme.RadiusXS).
			AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
			Background(p.FillTertiary).Border(1, p.BorderSubtle)
		capEl.Children(func() {
			for i, part := range parts {
				if i > 0 && !isMac {
					ui.Text(c, "+").FontSize(9.5).TextColor(p.TextMuted).SingleLine()
				}
				renderHotkeyPart(c.Key(i), part, isMac, p.TextSecondary)
			}
		})
		return capEl
	}

	row := ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0)
	row.Children(func() {
		for i, part := range parts {
			capEl := ui.Row(c.Key(i)).Height(21).MinWidth(21).PaddingX(6).Radius(theme.RadiusSM-1).
				AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
				Background(p.FillTertiary).Border(1, p.BorderSubtle)
			capEl.Children(func() {
				renderHotkeyPart(c, part, isMac, p.TextSecondary)
			})
		}
	})
	return row
}

func renderHotkeyPart(c *ui.Context, raw string, isMac bool, col ui.Color) {
	k := strings.ToLower(strings.TrimSpace(raw))
	switch k {
	case "mod", "cmd", "command", "meta":
		if isMac {
			ui.Icon(c, icons.KeyCommand).Size(10.5, 10.5).TextColor(col)
		} else {
			ui.Text(c, "Ctrl").FontSize(10.5).FontWeight(theme.WeightMedium).TextColor(col).SingleLine()
		}
	case "shift":
		if isMac {
			ui.Icon(c, icons.KeyShift).Size(11, 11).TextColor(col)
		} else {
			ui.Text(c, "Shift").FontSize(10.5).FontWeight(theme.WeightMedium).TextColor(col).SingleLine()
		}
	case "alt", "option", "opt":
		if isMac {
			ui.Icon(c, icons.KeyOption).Size(10.5, 10.5).TextColor(col)
		} else {
			ui.Text(c, "Alt").FontSize(10.5).FontWeight(theme.WeightMedium).TextColor(col).SingleLine()
		}
	case "enter", "return":
		if isMac {
			ui.Icon(c, icons.KeyEnter).Size(10.5, 10.5).TextColor(col)
		} else {
			ui.Text(c, "Enter").FontSize(10.5).FontWeight(theme.WeightMedium).TextColor(col).SingleLine()
		}
	case "esc", "escape":
		ui.Text(c, "Esc").FontSize(10.5).FontWeight(theme.WeightMedium).TextColor(col).SingleLine()
	case "backslash", `\`:
		ui.Text(c, `\`).FontSize(10.5).FontWeight(theme.WeightSemibold).TextColor(col).SingleLine()
	case "comma", ",":
		ui.Text(c, ",").FontSize(11).FontWeight(theme.WeightSemibold).TextColor(col).SingleLine()
	default:
		r := []rune(raw)
		if len(r) == 1 {
			r[0] = unicode.ToUpper(r[0])
		}
		ui.Text(c, string(r)).FontSize(10.5).FontWeight(theme.WeightSemibold).FontFeatures("tnum").TextColor(col).SingleLine()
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

var animationsActive atomic.Bool

func init() {
	animationsActive.Store(true)
}

// SetAnimationsActive controls whether continuous frame-loop animations (e.g. Spinner) run.
// When false (window/app unfocused), Spinner renders a static icon at 0 FPS.
func SetAnimationsActive(active bool) {
	animationsActive.Store(active)
}

// AnimationsActive reports whether continuous frame-loop animations are currently enabled.
func AnimationsActive() bool {
	return animationsActive.Load()
}

// Spinner renders a smooth GPU-rotated LoaderCircle indicator (900ms period) when focused,
// or a strictly static icon (0 FPS) when unfocused.
func Spinner(c *ui.Context, size float32, col ui.Color) ui.Element {
	ic := ui.Icon(c, icons.LoaderCircle).Size(size, size).TextColor(col).Shrink(0)
	if animationsActive.Load() && !c.Preferences().ReduceMotion {
		ic.Rotate(ic.Loop("gorca-spin", 900*time.Millisecond, ui.Linear) * 360)
	}
	return ic
}

// SpaceAvatar renders a workspace Space's color mark: a vivid rounded swatch
// centered in a size×size slot, so rows keep their alignment without a monogram.
func SpaceAvatar(c *ui.Context, fill ui.Color, size float32) ui.Element {
	if size <= 0 {
		size = 18
	}
	mark := size * 0.56
	slot := ui.Row(c).Size(size, size).Shrink(0).AlignItems(ui.Center).Justify(ui.Center)
	slot.Children(func() {
		ui.Box(c).Size(mark, mark).Radius(mark * 0.3).Shrink(0).Background(fill)
	})
	return slot
}

// AgentStatus renders the agent urgency indicator:
//   - Working: spinning LoaderCircle in UrgencyWorking
//   - Blocked: "Needs you" pill (or compact "!" chip) in DangerSoft + UrgencyBlocked
//   - Done:    7px solid dot in UrgencyDone
//   - Idle:    7px hollow 1.5px ring in UrgencyIdle
func AgentStatus(c *ui.Context, u state.Urgency, compact bool, p theme.Palette) {
	switch u {
	case state.UrgencyWorking:
		Spinner(c, 12, p.UrgencyWorking)
	case state.UrgencyBlocked:
		if compact {
			ui.Row(c).Size(15, 15).Radius(theme.RadiusXS).Shrink(0).
				Background(p.UrgencyBlocked.Alpha(.1)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(c, "!").FontSize(10).FontWeight(700).TextColor(p.UrgencyBlocked).SingleLine()
			})
		} else {
			ui.Row(c).Height(18).PaddingX(6).Radius(theme.RadiusXS + 1).Shrink(0).
				Background(p.UrgencyBlocked.Alpha(.1)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Needs you").FontSize(10.5).FontWeight(theme.WeightSemibold).TextColor(p.UrgencyBlocked).SingleLine()
			})
		}
	case state.UrgencyDone:
		ui.Icon(c, icons.Check).Size(12, 12).TextColor(p.UrgencyDone).Shrink(0)
	default:
		ui.Box(c).Size(7, 7).Radius(theme.RadiusPill).Shrink(0).Border(1.5, p.UrgencyIdle)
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
