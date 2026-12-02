package theme

import (
	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo/ui"
)

type Mode string

const (
	ModeDark   Mode = "dark"
	ModeLight  Mode = "light"
	ModeSystem Mode = "system"
)

// Palette defines Gorca's layered, high-craft workstation color tokens inspired by Zed, Linear, and Herdr.
type Palette struct {
	Mode Mode

	BgBase       ui.Color
	BgChrome     ui.Color
	BgSidebar    ui.Color
	BgPanel      ui.Color
	BgSurface    ui.Color
	BgSurfaceAlt ui.Color
	BgHover      ui.Color
	BgActive     ui.Color
	BgBadge      ui.Color

	Border       ui.Color
	BorderSubtle ui.Color
	BorderStrong ui.Color
	BorderFocus  ui.Color

	TextPrimary   ui.Color
	TextSecondary ui.Color
	TextMuted     ui.Color

	Accent      ui.Color
	AccentSoft  ui.Color
	AccentMuted ui.Color

	UrgencyBlocked ui.Color
	UrgencyDone    ui.Color
	UrgencyWorking ui.Color
	UrgencyIdle    ui.Color

	Danger      ui.Color
	DangerSoft  ui.Color
	Success     ui.Color
	SuccessSoft ui.Color
	Warning     ui.Color
	WarningSoft ui.Color
}

var Dark = Palette{
	Mode: ModeDark,

	BgBase:       ui.Hex("#0b0d12"),
	BgChrome:     ui.Hex("#10131a"),
	BgSidebar:    ui.Hex("#11141c"),
	BgPanel:      ui.Hex("#141821"),
	BgSurface:    ui.Hex("#191e2a"),
	BgSurfaceAlt: ui.Hex("#1f2534"),
	BgHover:      ui.Hex("#222838"),
	BgActive:     ui.Hex("#263047"),
	BgBadge:      ui.Hex("#232a3b"),

	Border:       ui.Hex("#232938"),
	BorderSubtle: ui.Hex("#1b202d"),
	BorderStrong: ui.Hex("#323b4f"),
	BorderFocus:  ui.Hex("#6699ff"),

	TextPrimary:   ui.Hex("#edf1f7"),
	TextSecondary: ui.Hex("#9aa5b8"),
	TextMuted:     ui.Hex("#636e82"),

	Accent:      ui.Hex("#6699ff"),
	AccentSoft:  ui.RGBA(102, 153, 255, 0.14),
	AccentMuted: ui.Hex("#22345c"),

	UrgencyBlocked: ui.Hex("#ff5c72"),
	UrgencyDone:    ui.Hex("#38d996"),
	UrgencyWorking: ui.Hex("#f5b841"),
	UrgencyIdle:    ui.Hex("#586378"),

	Danger:      ui.Hex("#ff5c72"),
	DangerSoft:  ui.RGBA(255, 92, 114, 0.14),
	Success:     ui.Hex("#38d996"),
	SuccessSoft: ui.RGBA(56, 217, 150, 0.14),
	Warning:     ui.Hex("#f5b841"),
	WarningSoft: ui.RGBA(245, 184, 65, 0.14),
}

var Light = Palette{
	Mode: ModeLight,

	BgBase:       ui.Hex("#f4f5f8"),
	BgChrome:     ui.Hex("#eceef3"),
	BgSidebar:    ui.Hex("#f0f2f6"),
	BgPanel:      ui.Hex("#ffffff"),
	BgSurface:    ui.Hex("#f5f7fa"),
	BgSurfaceAlt: ui.Hex("#eaedf4"),
	BgHover:      ui.Hex("#e4e8f1"),
	BgActive:     ui.Hex("#dce6fb"),
	BgBadge:      ui.Hex("#e5e9f2"),

	Border:       ui.Hex("#d8dee8"),
	BorderSubtle: ui.Hex("#e5e9f0"),
	BorderStrong: ui.Hex("#bcc5d6"),
	BorderFocus:  ui.Hex("#2d63eb"),

	TextPrimary:   ui.Hex("#111622"),
	TextSecondary: ui.Hex("#475368"),
	TextMuted:     ui.Hex("#7a869c"),

	Accent:      ui.Hex("#2d63eb"),
	AccentSoft:  ui.RGBA(45, 99, 235, 0.12),
	AccentMuted: ui.Hex("#dbe6ff"),

	UrgencyBlocked: ui.Hex("#dc2626"),
	UrgencyDone:    ui.Hex("#16a34a"),
	UrgencyWorking: ui.Hex("#d97706"),
	UrgencyIdle:    ui.Hex("#94a3b8"),

	Danger:      ui.Hex("#dc2626"),
	DangerSoft:  ui.RGBA(220, 38, 38, 0.10),
	Success:     ui.Hex("#16a34a"),
	SuccessSoft: ui.RGBA(22, 163, 74, 0.10),
	Warning:     ui.Hex("#d97706"),
	WarningSoft: ui.RGBA(217, 119, 6, 0.12),
}

func ForMode(m Mode, systemDark bool) Palette {
	switch m {
	case ModeLight:
		return Light
	case ModeDark:
		return Dark
	default:
		if systemDark {
			return Dark
		}
		return Light
	}
}

func (p Palette) UrgencyColor(u state.Urgency) ui.Color {
	switch u {
	case state.UrgencyBlocked:
		return p.UrgencyBlocked
	case state.UrgencyDone:
		return p.UrgencyDone
	case state.UrgencyWorking:
		return p.UrgencyWorking
	default:
		return p.UrgencyIdle
	}
}

// HDivider draws a crisp 1px horizontal hairline divider (no clunky 4-sided box borders).
func HDivider(c *ui.Context, col ui.Color) {
	ui.Box(c).FillWidth().Height(1).Background(col)
}

// VDivider draws a crisp 1px vertical hairline divider.
func VDivider(c *ui.Context, col ui.Color) {
	ui.Box(c).Width(1).FillHeight().Background(col)
}
