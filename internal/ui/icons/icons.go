package icons

import (
	"embed"
	"strings"
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

//go:embed gorca-brand.svg si-cline.svg si-kimi.svg herdr/shell.svg herdr/cursor.svg orca/*.svg orca/*.png
var iconFS embed.FS

//go:embed gorca-brand.png
var BrandLogoPNG []byte

// BrandLogoSVG is the flat vector GOrca mark (Golang Gopher + Orca + terminal prompt).
var BrandLogoSVG = glyph("gorca-brand")

// BrandLogo returns the vector GOrca badge so it renders razor-sharp at any DPI.
func BrandLogo() ui.ImageSource {
	return BrandLogoSVG
}

func glyph(name string) *ui.SVG {
	b, err := iconFS.ReadFile(name + ".svg")
	if err != nil {
		panic("gorca/icons: missing " + name + ".svg: " + err.Error())
	}
	return ui.MustParseSVG(b)
}

const layersPaths = `<path d="M12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83z"/><path d="M2 12a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 12"/><path d="M2 17a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 17"/>`

const bellPaths = `<path d="M10.268 21a2 2 0 0 0 3.464 0"/><path d="M3.262 15.326A1 1 0 0 0 4 17h16a1 1 0 0 0 .74-1.673C19.41 13.956 18 12.499 18 8A6 6 0 0 0 6 8c0 4.499-1.411 5.956-2.738 7.326"/>`

const calendarClockPaths = `<path d="M16 14v2.2l1.6 1"/><path d="M16 2v4"/><path d="M21 7.5V6a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h3.5"/><path d="M3 10h5"/><path d="M8 2v4"/><circle cx="16" cy="16" r="6"/>`

const smartphonePaths = `<rect width="14" height="20" x="5" y="2" rx="2" ry="2"/><path d="M12 18h.01"/>`

const gearPaths = `<path d="M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915"/><circle cx="12" cy="12" r="3"/>`

var (
	// SidebarToggleIcon uses Orca's 16px grid.
	SidebarLeft    = glyph("orca/sidebar-left")
	PanelLeftClose = SidebarLeft
	PanelLeftOpen  = SidebarLeft
	SidebarRight   = glyph("orca/sidebar-right")

	// Lucide 0.577.0, matching Orca’s lucide-react lock.
	House    = lucideSVG(`<path d="M3 10 12 3l9 7v10a1 1 0 0 1-1 1h-5v-8H9v8H4a1 1 0 0 1-1-1z"/>`)
	Gear     = lucideSVG(gearPaths)
	RailGear = railSVG(gearPaths)
	Sliders  = lucideSVG(`<path d="M10 5H3"/><path d="M12 19H3"/><path d="M14 3v4"/><path d="M16 17v4"/><path d="M21 12h-9"/><path d="M21 19h-5"/><path d="M21 5h-7"/><path d="M8 10v4"/><path d="M8 12H3"/>`)
	Plus     = lucideSVG(`<path d="M5 12h14"/><path d="M12 5v14"/>`)
	Minus    = lucideSVG(`<path d="M5 12h14"/>`)
	Search   = lucideSVG(`<path d="m21 21-4.34-4.34"/><circle cx="11" cy="11" r="8"/>`)
	Close    = lucideSVG(`<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`)
	Rename   = lucideSVG(`<path d="M12 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/><path d="M18.375 2.625a1 1 0 0 1 3 3l-9.013 9.014a2 2 0 0 1-.853.505l-2.873.84a.5.5 0 0 1-.62-.62l.84-2.873a2 2 0 0 1 .506-.852z"/>`)
	Check    = lucideSVG(`<path d="M20 6 9 17l-5-5"/>`)
	Copy     = lucideSVG(`<rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>`)
	Trash    = lucideSVG(`<path d="M10 11v6"/><path d="M14 11v6"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/><path d="M3 6h18"/><path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/>`)

	ChevronRight = lucideSVG(`<path d="m9 18 6-6-6-6"/>`)
	ChevronLeft  = lucideSVG(`<path d="m15 18-6-6 6-6"/>`)
	ChevronDown  = lucideSVG(`<path d="m6 9 6 6 6-6"/>`)
	// ChevronsDownUp folds every row of a list; ChevronsUpDown unfolds them.
	ChevronsDownUp = lucideSVG(`<path d="m7 20 5-5 5 5"/><path d="m7 4 5 5 5-5"/>`)
	ChevronsUpDown = lucideSVG(`<path d="m7 15 5 5 5-5"/><path d="m7 9 5-5 5 5"/>`)
	ChevronUp      = lucideSVG(`<path d="m18 15-6-6-6 6"/>`)

	ArrowLeft    = lucideSVG(`<path d="m12 19-7-7 7-7"/><path d="M19 12H5"/>`)
	ArrowRight   = lucideSVG(`<path d="M5 12h14"/><path d="m12 5 7 7-7 7"/>`)
	ArrowUp      = lucideSVG(`<path d="m5 12 7-7 7 7"/><path d="M12 19V5"/>`)
	ArrowDown    = lucideSVG(`<path d="M12 5v14"/><path d="m19 12-7 7-7-7"/>`)
	ExternalLink = lucideSVG(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)
	Eye          = lucideSVG(`<path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"/><circle cx="12" cy="12" r="3"/>`)

	Folder     = lucideSVG(`<path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>`)
	FolderPlus = lucideSVG(`<path d="M12 10v6"/><path d="M9 13h6"/><path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>`)
	File       = lucideSVG(`<path d="M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z"/><path d="M14 2v5a1 1 0 0 0 1 1h5"/>`)
	FilePlus   = lucideSVG(`<path d="M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z"/><path d="M14 2v5a1 1 0 0 0 1 1h5"/><path d="M9 15h6"/><path d="M12 18v-6"/>`)
	Diff       = lucideSVG(`<circle cx="18" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><path d="M13 6h3a2 2 0 0 1 2 2v7"/><path d="M11 18H8a2 2 0 0 1-2-2V9"/>`)
	Branch     = lucideSVG(`<path d="M15 6a9 9 0 0 0-9 9V3"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/>`)
	GitCommit  = lucideSVG(`<circle cx="12" cy="12" r="3"/><line x1="3" x2="9" y1="12" y2="12"/><line x1="15" x2="21" y1="12" y2="12"/>`)
	Download   = lucideSVG(`<path d="M12 15V3"/><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m7 10 5 5 5-5"/>`)
	Upload     = lucideSVG(`<path d="M12 3v12"/><path d="m17 8-5-5-5 5"/><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/>`)
	RotateCcw  = lucideSVG(`<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/>`)
	Refresh    = lucideSVG(`<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M8 16H3v5"/>`)

	Terminal       = lucideSVG(`<path d="M12 19h8"/><path d="m4 17 6-6-6-6"/>`)
	Sparkles       = lucideSVG(`<path d="M11.017 2.814a1 1 0 0 1 1.966 0l1.051 5.558a2 2 0 0 0 1.594 1.594l5.558 1.051a1 1 0 0 1 0 1.966l-5.558 1.051a2 2 0 0 0-1.594 1.594l-1.051 5.558a1 1 0 0 1-1.966 0l-1.051-5.558a2 2 0 0 0-1.594-1.594l-5.558-1.051a1 1 0 0 1 0-1.966l5.558-1.051a2 2 0 0 0 1.594-1.594z"/><path d="M20 2v4"/><path d="M22 4h-4"/><circle cx="4" cy="20" r="2"/>`)
	Desktop        = lucideSVG(`<rect width="20" height="14" x="2" y="3" rx="2"/><line x1="8" x2="16" y1="21" y2="21"/><line x1="12" x2="12" y1="17" y2="21"/>`)
	Server         = lucideSVG(`<rect width="20" height="8" x="2" y="2" rx="2" ry="2"/><rect width="20" height="8" x="2" y="14" rx="2" ry="2"/><line x1="6" x2="6.01" y1="6" y2="6"/><line x1="6" x2="6.01" y1="18" y2="18"/>`)
	Smartphone     = lucideSVG(smartphonePaths)
	RailSmartphone = railSVG(smartphonePaths)
	QrCode         = lucideSVG(`<rect width="5" height="5" x="3" y="3" rx="1"/><rect width="5" height="5" x="16" y="3" rx="1"/><rect width="5" height="5" x="3" y="16" rx="1"/><path d="M21 16h-3a2 2 0 0 0-2 2v3"/><path d="M21 21v.01"/><path d="M12 7v3a2 2 0 0 1-2 2H7"/><path d="M3 12h.01"/><path d="M12 3h.01"/><path d="M12 16v.01"/><path d="M16 12h1"/><path d="M21 12v.01"/><path d="M12 21v-1"/>`)
	Globe          = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/>`)

	Grip       = lucideSVG(`<circle cx="12" cy="9" r="1"/><circle cx="19" cy="9" r="1"/><circle cx="5" cy="9" r="1"/><circle cx="12" cy="15" r="1"/><circle cx="19" cy="15" r="1"/><circle cx="5" cy="15" r="1"/>`)
	SplitRight = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M12 3v18"/>`)
	SplitDown  = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M3 12h18"/>`)
	Zoom       = lucideSVG(`<path d="M15 3h6v6"/><path d="m21 3-7 7"/><path d="m3 21 7-7"/><path d="M9 21H3v-6"/>`)
	Unzoom     = lucideSVG(`<path d="m14 10 7-7"/><path d="M20 10h-6V4"/><path d="m3 21 7-7"/><path d="M4 14h6v6"/>`)

	Paintbrush        = lucideSVG(`<path d="M12 22a1 1 0 0 1 0-20 10 9 0 0 1 10 9 5 5 0 0 1-5 5h-2.25a1.75 1.75 0 0 0-1.4 2.8l.3.4a1.75 1.75 0 0 1-1.4 2.8z"/><circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/>`)
	Keyboard          = lucideSVG(`<path d="M10 8h.01"/><path d="M12 12h.01"/><path d="M14 8h.01"/><path d="M16 12h.01"/><path d="M18 8h.01"/><path d="M6 8h.01"/><path d="M7 16h10"/><path d="M8 12h.01"/><rect width="20" height="16" x="2" y="4" rx="2"/>`)
	Users             = lucideSVG(`<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2M22 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75"/><circle cx="9" cy="7" r="4"/>`)
	Plug              = lucideSVG(`<path d="M12 22v-5M9 8V2M15 8V2M18 8v3a6 6 0 0 1-12 0V8ZM4 8h16"/>`)
	Hammer            = lucideSVG(`<path d="m15 12-9.373 9.373a1 1 0 0 1-3.001-3L12 9"/><path d="m18 15 4-4"/><path d="m21.5 11.5-1.914-1.914A2 2 0 0 1 19 8.172v-.344a2 2 0 0 0-.586-1.414l-1.657-1.657A6 6 0 0 0 12.516 3H9l1.243 1.243A6 6 0 0 1 12 8.485V10l2 2h1.172a2 2 0 0 1 1.414.586L18.5 14.5"/>`)
	Shield            = lucideSVG(`<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/>`)
	ShieldCheck       = lucideSVG(`<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/>`)
	ShieldAlert       = lucideSVG(`<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="M12 8v4"/><path d="M12 16h.01"/>`)
	Mail              = lucideSVG(`<rect width="20" height="16" x="2" y="4" rx="2"/><path d="m22 7-8.97 5.7a1.94 1.94 0 0 1-2.06 0L2 7"/>`)
	Hand              = lucideSVG(`<path d="M18 11V6a2 2 0 0 0-2-2a2 2 0 0 0-2 2"/><path d="M14 10V4a2 2 0 0 0-2-2a2 2 0 0 0-2 2v2"/><path d="M10 10.5V6a2 2 0 0 0-2-2a2 2 0 0 0-2 2v8"/><path d="M18 8a2 2 0 1 1 4 0v6a8 8 0 0 1-8 8h-2c-2.8 0-4.5-.86-5.99-2.34l-3.6-3.6a2 2 0 0 1 2.83-2.82L7 15"/>`)
	FilePenLine       = lucideSVG(`<path d="m18 5-2.414-2.414A2 2 0 0 0 14.172 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2"/><path d="M21.378 12.626a1 1 0 0 0-3.004-3.004l-4.01 4.012a2 2 0 0 0-.506.854l-.837 2.87a.5.5 0 0 0 .62.62l2.87-.837a2 2 0 0 0 .854-.506z"/><path d="M8 18h1"/>`)
	PencilRuler       = lucideSVG(`<path d="M13 7 8.7 2.7a2.41 2.41 0 0 0-3.4 0L2.7 5.3a2.41 2.41 0 0 0 0 3.4L7 13"/><path d="m8 6 2-2"/><path d="m18 16 2-2"/><path d="m17 11 4.3 4.3c.94.94.94 2.46 0 3.4l-2.6 2.6c-.94.94-2.46.94-3.4 0L11 17"/><path d="M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z"/><path d="m15 5 4 4"/>`)
	Clock             = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/>`)
	CalendarClock     = lucideSVG(calendarClockPaths)
	RailCalendarClock = railSVG(calendarClockPaths)
	Play              = lucideSVG(`<path d="M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z"/>`)
	Pause             = lucideSVG(`<rect x="14" y="3" width="5" height="18" rx="1"/><rect x="5" y="3" width="5" height="18" rx="1"/>`)
	MoreHorizontal    = lucideSVG(`<circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/><circle cx="5" cy="12" r="1"/>`)
	Bell              = lucideSVG(bellPaths)
	RailBell          = railSVG(bellPaths)
	BellFilled        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" fill-rule="evenodd" clip-rule="evenodd" d="M5.25 9A6.75 6.75 0 0 1 12 2.25 6.75 6.75 0 0 1 18.75 9v3.75c0 .526.214 1.03.594 1.407l.53.532a.75.75 0 0 1-.53 1.28H4.656a.75.75 0 0 1-.53-1.28l.53-.532A1.989 1.989 0 0 0 5.25 12.75V9Zm6.75 12a3 3 0 0 0 2.996-2.825.75.75 0 0 0-.748-.8h-4.5a.75.75 0 0 0-.748.8A3 3 0 0 0 12 21Z"/></svg>`))
	Pin               = lucideSVG(`<path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"/>`)
	Command           = lucideSVG(`<path d="M15 6v12a3 3 0 1 0 3-3H6a3 3 0 1 0 3 3V6a3 3 0 1 0-3 3h12a3 3 0 1 0-3-3"/>`)
	ListFilter        = lucideSVG(`<path d="M2 5h20"/><path d="M6 12h12"/><path d="M9 19h6"/>`)
	Activity          = lucideSVG(`<path d="M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2"/>`)
	Layers            = lucideSVG(layersPaths)
	RailLayers        = railSVG(layersPaths)

	Paperclip     = lucideSVG(`<path d="m16 6-8.414 8.586a2 2 0 0 0 2.829 2.829l8.414-8.586a4 4 0 1 0-5.657-5.657l-8.379 8.551a6 6 0 1 0 8.485 8.485l8.379-8.551"/>`)
	Send          = lucideSVG(`<path d="M14.536 21.686a.5.5 0 0 0 .937-.024l6.5-19a.496.496 0 0 0-.635-.635l-19 6.5a.5.5 0 0 0-.024.937l7.93 3.18a2 2 0 0 1 1.112 1.11z"/><path d="m21.854 2.147-10.94 10.939"/>`)
	StopSquare    = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/>`)
	MessageSquare = lucideSVG(`<path d="M22 17a2 2 0 0 1-2 2H6.828a2 2 0 0 0-1.414.586l-2.202 2.202A.71.71 0 0 1 2 21.286V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2z"/>`)

	LoaderCircle  = lucideSVG(`<path d="M21 12a9 9 0 1 1-6.219-8.56"/>`)
	CircleCheck   = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="m9 12 2 2 4-4"/>`)
	CircleX       = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="m15 9-6 6"/><path d="m9 9 6 6"/>`)
	TriangleAlert = lucideSVG(`<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3"/><path d="M12 9v4"/><path d="M12 17h.01"/>`)
	Info          = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="M12 16v-4"/><path d="M12 8h.01"/>`)

	// Apple / platform modifier keycap vector glyphs
	KeyCommand = Command
	KeyOption  = lucideSVG(`<path d="M3 3h6l6 18h6"/><path d="M14 3h7"/>`)
	KeyShift   = lucideSVG(`<path d="M9 13a1 1 0 0 0-1-1H5.061a1 1 0 0 1-.75-1.811l6.836-6.835a1.207 1.207 0 0 1 1.707 0l6.835 6.835a1 1 0 0 1-.75 1.811H16a1 1 0 0 0-1 1v6a1 1 0 0 1-1 1h-4a1 1 0 0 1-1-1z"/>`)
	KeyEnter   = lucideSVG(`<path d="M20 4v7a4 4 0 0 1-4 4H4"/><path d="m9 10-5 5 5 5"/>`)

	// Orca agent marks and vector fallbacks
	Claude      = glyph("orca/claude")
	OpenAI      = glyph("orca/openai")
	Gemini      = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><defs><linearGradient id="gorca-gemini" x1="0" y1="24" x2="24" y2="0" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#4796E3"/><stop offset="0.5" stop-color="#9177C7"/><stop offset="1" stop-color="#CA6673"/></linearGradient></defs><path fill="url(#gorca-gemini)" d="M11.04 19.32Q12 21.51 12 24q0-2.49.93-4.68.96-2.19 2.58-3.81t3.81-2.55Q21.51 12 24 12q-2.49 0-4.68-.93a12.3 12.3 0 0 1-3.81-2.58 12.3 12.3 0 0 1-2.58-3.81Q12 2.49 12 0q0 2.49-.96 4.68-.93 2.19-2.55 3.81a12.3 12.3 0 0 1-3.81 2.58Q2.49 12 0 12q2.49 0 4.68.96 2.19.93 3.81 2.55t2.55 3.81"/></svg>`))
	OpenCode    = glyph("orca/opencode")
	Copilot     = glyph("orca/copilot")
	Cursor      = glyph("herdr/cursor")
	OMP         = glyph("orca/omp")
	Pi          = glyph("orca/pi")
	Shell       = glyph("herdr/shell")
	Amp         = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="#F34E3F" d="M15.087 23.18L12.03 24l-2.097-7.823-5.738 5.738-2.251-2.251 5.718-5.719-7.769-2.082.82-3.057 11.294 3.08 3.08 11.295z"/><path fill="#F34E3F" d="M19.505 18.762l-3.057.82-2.564-9.573-9.572-2.564.819-3.057 11.295 3.079 3.08 11.295z"/><path fill="#F34E3F" d="M23.893 14.374l-3.057.82-2.565-9.572L8.7 3.057 9.52 0l11.295 3.08 3.079 11.294z"/></svg>`))
	Cline       = glyph("si-cline")
	Kimi        = glyph("si-kimi")
	Antigravity = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><defs><linearGradient id="gorca-agy" x1="2" y1="22" x2="22" y2="2" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#00B95C"/><stop offset="0.36" stop-color="#3186FF"/><stop offset="0.72" stop-color="#FC413D"/><stop offset="1" stop-color="#FBBC04"/></linearGradient></defs><path fill="url(#gorca-agy)" d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z"/></svg>`))
	Grok        = glyph("orca/grok")
	Goose       = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor" fill-rule="evenodd"><path d="M21.595 23.61c1.167-.254 2.405-.944 2.405-.944l-2.167-1.784a12.124 12.124 0 01-2.695-3.131 12.127 12.127 0 00-3.97-4.049l-.794-.462a1.115 1.115 0 01-.488-.815.844.844 0 01.154-.575c.413-.582 2.548-3.115 2.94-3.44.503-.416 1.065-.762 1.586-1.159.074-.056.148-.112.221-.17l.009-.007c.167-.131.325-.272.45-.438.453-.524.563-.988.59-1.193-.061-.197-.244-.639-.753-1.148.319.02.705.272 1.056.569.235-.376.481-.773.727-1.171.165-.266-.08-.465-.086-.471v-.002c-.007-.007-.206-.25-.471-.086-.567.35-1.134.702-1.639 1.021 0 0-.597-.012-1.305.599a2.464 2.464 0 00-.438.45l-.007.009-.17.221c-.397.521-.743 1.083-1.16 1.587-.323.391-2.857 2.526-3.44 2.94a.842.842 0 01-.574.153 1.115 1.115 0 01-.815-.488l-.462-.794a12.123 12.123 0 00-4.049-3.97 12.133 12.133 0 01-3.13-2.695L1.332 0S.643 1.238.39 2.405c.352.428 1.27 1.49 2.34 2.302C1.58 4.167.73 3.75.06 3.4c-.103.765-.063 1.92.043 2.816.726.317 1.961.806 3.219 1.066-1.006.236-2.11.278-2.961.262.15.554.358 1.119.64 1.688.119.263.25.52.39.77.452.125 2.222.383 3.164.171l-2.51.897a27.776 27.776 0 002.544 2.726c2.031-1.092 2.494-1.241 4.018-2.238-2.467 2.008-3.108 2.828-3.8 3.67l-.483.678a4.2 4.2 0 00-.65 1.117c-.61 1.31-1.47 4.1-1.47 4.1-.154.486.202.842.674.674 0 0 2.79-.861 4.1-1.47.392-.182.766-.4 1.118-.65l.677-.483.701-.586s1.705 2.02 3.458 3.349l.896-2.511c-.211.942.046 2.712.17 3.163.252.142.509.272.772.392.569.28 1.134.49 1.688.64-.016-.853.026-1.956.261-2.962.26 1.258.75 2.493 1.067 3.219.895.106 2.051.146 2.816.043a73.87 73.87 0 01-1.308-2.67c.811 1.07 1.874 1.988 2.302 2.34h-.001z"/></svg>`))
	Aider       = glyph("orca/aider")
	Droid       = glyph("orca/droid")
	Kilo        = glyph("orca/kilo")
	Kiro        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="1.5" y="1.5" width="21" height="21" rx="4.5" fill="#9046FF"/><path fill="#FFFFFF" d="M7.9 16.5c-1.5 3.3 1.7 4.2 4.1 2.2.7 2.2 3.3.6 4.3-1.1 2.1-3.8 1.3-7.6 1-8.4-1.5-5.4-8.9-5.4-10.2 0-.3 1-.3 2.1-.5 3.2-.2 1.2-.5 1.8-1 2.9-.4.7 0 2 2.3 1.2z"/><ellipse cx="12.5" cy="10" rx="0.9" ry="1.3" fill="#18191E"/><ellipse cx="15.2" cy="10" rx="0.9" ry="1.3" fill="#18191E"/></svg>`))
	Bot         = lucideSVG(`<path d="M12 8V4H8"/><rect width="16" height="12" x="4" y="8" rx="2"/><path d="M2 14h2"/><path d="M20 14h2"/><path d="M15 13v2"/><path d="M9 13v2"/>`)

	// Orca branded terminal shell tiles (PowerShell, CMD, WSL, Git Bash)
	ShellPowerShell = glyph("orca/powershell")
	ShellCmd        = glyph("orca/cmd")
	ShellWSL        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="1.5" y="3" width="21" height="18" rx="2.5" fill="#F4B400"/><path fill="none" stroke="#1B1B1E" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" d="M4.6 9.4l1.1 5.2 1.4-3.6 1.4 3.6 1.1-5.2M14.8 9.7c-.5-.3-1.9-.4-2.1.6-.2.9 2.4 1.1 2.2 2.4-.2 1.2-1.9 1.1-2.5.7M17.1 9.4v5.1h2.5"/></svg>`))
	ShellGitBash    = glyph("orca/git-bash")
)

// AgentSpec resolves the vector mark for a coding agent provider and reports
// whether it carries intrinsic brand colors (rendered via ui.Image rather than monochrome ui.Icon).
func AgentSpec(provider string) (svg *ui.SVG, fullColor bool) {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch {
	case p == "":
		return Shell, false
	case strings.Contains(p, "claude"):
		return Claude, true
	case strings.Contains(p, "codex"), strings.Contains(p, "openai"):
		return OpenAI, false
	case strings.Contains(p, "gemini"):
		return Gemini, true
	case strings.Contains(p, "opencode"):
		return OpenCode, false
	case strings.Contains(p, "copilot"):
		return Copilot, false
	case strings.Contains(p, "cursor"):
		return Cursor, false
	case strings.Contains(p, "amp"):
		return Amp, true
	case strings.Contains(p, "cline"), p == "roo":
		return Cline, false
	case strings.Contains(p, "kimi"):
		return Kimi, false
	case strings.Contains(p, "antigravity"), p == "agy":
		return Antigravity, true
	case p == "omp", strings.Contains(p, "oh-my-pi"):
		return OMP, true
	case p == "pi":
		return Pi, false
	case strings.Contains(p, "grok"):
		return Grok, false
	case strings.Contains(p, "goose"):
		return Goose, false
	case strings.Contains(p, "aider"):
		return Aider, false
	case strings.Contains(p, "droid"):
		return Droid, true
	case strings.Contains(p, "kilo"):
		return Kilo, true
	case strings.Contains(p, "kiro"):
		return Kiro, true
	default:
		return Bot, false
	}
}

// AgentSVG returns the vector mark for a coding agent provider.
func AgentSVG(provider string) *ui.SVG {
	svg, _ := AgentSpec(provider)
	return svg
}

// Orca ships local favicons for agents without a dedicated vector mark.
// Decode each once and avoid any filesystem or network dependency at runtime.
var agentBitmaps = sync.OnceValue(func() map[string]*ui.Bitmap {
	icons := make(map[string]*ui.Bitmap)
	entries, err := iconFS.ReadDir("orca")
	if err != nil {
		panic(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".png") {
			continue
		}
		data, err := iconFS.ReadFile("orca/" + name)
		if err != nil {
			panic(err)
		}
		bitmap, err := ui.DecodeBitmap(data)
		if err != nil {
			panic("gorca/icons: " + name + ": " + err.Error())
		}
		icons[strings.TrimSuffix(name, ".png")] = bitmap
	}
	icons["qoder-cn"] = icons["qoder"]
	return icons
})

// RenderAgent preserves intrinsic color and tints monochrome marks with the caller's ink.
func RenderAgent(provider string, size float32, tint style.Color) ui.Element {
	return RenderAgentWithOpacity(provider, size, tint, 1)
}

// RenderAgentWithOpacity renders an agent mark and dims full-color brand badges when opacity < 1
// (matching Herdr & Orca inactive tab icon dimming).
func RenderAgentWithOpacity(provider string, size float32, tint style.Color, opacity float32) ui.Element {
	if bitmap := agentBitmaps()[strings.ToLower(strings.TrimSpace(provider))]; bitmap != nil {
		return ui.Image(bitmap).Style(style.Width(size), style.Height(size), style.NoShrink(true), style.Opacity(opacity))
	}
	svg, fullColor := AgentSpec(provider)
	return renderMark(svg, fullColor, size, tint, opacity)
}

func renderMark(svg *ui.SVG, fullColor bool, size float32, tint style.Color, opacity float32) ui.Element {
	if fullColor {
		return ui.Image(svg).Style(style.Width(size), style.Height(size), style.NoShrink(true), style.Opacity(opacity))
	}
	return ui.Icon(svg).Style(style.Width(size), style.Height(size), style.TextColor(tint), style.NoShrink(true))
}

// ProviderSpec resolves the mark of a model provider as an agent names it
// (`anthropic`, `openai-codex`, `google-vertex`, …). A provider GOrca has no
// mark for gets the neutral server glyph rather than a look-alike.
func ProviderSpec(provider string) (svg *ui.SVG, fullColor bool) {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch {
	case strings.Contains(p, "anthropic"), strings.Contains(p, "claude"):
		return Claude, true
	case strings.Contains(p, "openai"), strings.Contains(p, "codex"):
		return OpenAI, true
	case strings.Contains(p, "google"), strings.Contains(p, "gemini"), strings.Contains(p, "vertex"):
		return Gemini, true
	case strings.Contains(p, "antigravity"):
		return Antigravity, true
	case strings.Contains(p, "copilot"):
		return Copilot, false
	case strings.Contains(p, "cursor"):
		return Cursor, false
	case p == "xai", strings.Contains(p, "grok"):
		return Grok, false
	case strings.Contains(p, "kimi"), strings.Contains(p, "moonshot"):
		return Kimi, false
	case strings.Contains(p, "opencode"):
		return OpenCode, false
	default:
		return Server, false
	}
}

// RenderProvider renders a model provider's mark, as RenderAgent does an agent's.
func RenderProvider(provider string, size float32, tint style.Color) ui.Element {
	svg, fullColor := ProviderSpec(provider)
	return renderMark(svg, fullColor, size, tint, 1)
}

// ShellSpec resolves a terminal shell identifier (e.g. pwsh, cmd.exe, wsl, git-bash, zsh)
// to its Orca-style branded tile or the clean default Terminal prompt glyph.
func ShellSpec(shell string) (svg *ui.SVG, fullColor bool) {
	s := strings.ToLower(strings.TrimSpace(shell))
	base := s
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
		base = s[idx+1:]
	}
	switch {
	case base == "pwsh", base == "pwsh.exe", base == "powershell", base == "powershell.exe":
		return ShellPowerShell, true
	case base == "cmd", base == "cmd.exe":
		return ShellCmd, true
	case base == "wsl", base == "wsl.exe", strings.HasPrefix(s, "wsl"):
		return ShellWSL, true
	case strings.Contains(s, "git") && (base == "bash.exe" || base == "sh.exe" || strings.Contains(s, "git-bash")),
		strings.Contains(s, "mingw"), base == "git-bash":
		return ShellGitBash, true
	default:
		return Terminal, false
	}
}

// RenderShell renders the leading icon for a non-agent terminal tab.
func RenderShell(shell string, size float32, tint style.Color, opacity float32) ui.Element {
	svg, fullColor := ShellSpec(shell)
	return renderMark(svg, fullColor, size, tint, opacity)
}

// InferAgentFromTitle conservatively extracts an agent provider ID when a raw or normalized
// terminal title explicitly carries an agent's prefix or identity banner (matching Orca's
// title-derived pane identity without misclassifying ordinary task prose or filenames).
func InferAgentFromTitle(raw string) string {
	trimmed := strings.TrimSpace(raw)
	for trimmed != "" {
		var advanced bool
		for _, pfx := range []string{"[ ! ] ", "[ . ] ", "[!] ", "[.] "} {
			if strings.HasPrefix(trimmed, pfx) {
				trimmed = strings.TrimSpace(trimmed[len(pfx):])
				advanced = true
			}
		}
		for _, r := range trimmed {
			if (r >= 0x2800 && r <= 0x28FF) || (r >= 0x25D0 && r <= 0x25D3) {
				trimmed = strings.TrimSpace(trimmed[len(string(r)):])
				advanced = true
			}
			break
		}
		if !advanced {
			break
		}
	}
	if trimmed == "" {
		return ""
	}
	for _, star := range []string{"\u2722", "\u2733", "\u2736", "\u273B", "\u273D"} {
		if trimmed == star || strings.HasPrefix(trimmed, star+" ") {
			return "claude"
		}
	}
	if trimmed == "π" || strings.HasPrefix(trimmed, "π ") {
		return "pi"
	}
	low := strings.ToLower(trimmed)
	for _, entry := range [...]struct {
		prefix, agent string
	}{
		{"claude code", "claude"},
		{"openclaude", "claude"},
		{"claude", "claude"},
		{"codex", "codex"},
		{"oh-my-pi", "omp"},
		{"omp", "omp"},
		{"opencode", "opencode"},
		{"antigravity", "antigravity"},
		{"agy", "antigravity"},
		{"gemini cli", "gemini"},
		{"gemini", "gemini"},
		{"cursor agent", "cursor"},
		{"github copilot", "copilot"},
		{"copilot", "copilot"},
		{"aider", "aider"},
		{"amp", "amp"},
		{"cline", "cline"},
		{"roo", "cline"},
		{"kimi", "kimi"},
		{"grok", "grok"},
		{"goose", "goose"},
		{"droid", "droid"},
		{"kilo", "kilo"},
		{"kiro", "kiro"},
		{"pi", "pi"},
	} {
		if low == entry.prefix {
			return entry.agent
		}
		if strings.HasPrefix(low, entry.prefix) {
			rest := low[len(entry.prefix):]
			if strings.HasPrefix(rest, " - ") || strings.HasPrefix(rest, " — ") ||
				strings.HasPrefix(rest, ": ") || strings.HasPrefix(rest, " · ") ||
				strings.HasPrefix(rest, " > ") ||
				rest == " working" || rest == " ready" || rest == " idle" ||
				rest == " done" || rest == " waiting" || rest == " running" ||
				rest == " thinking" || rest == " permission required" ||
				rest == " - action required" {
				return entry.agent
			}
		}
	}
	return ""
}

var (
	Cloud    = lucideSVG(`<path d="M6 18a5 5 0 0 1-.5-10 7 7 0 0 1 13.2 2A4 4 0 0 1 18 18Z"/>`)
	Webhook  = lucideSVG(`<path d="M18 9a5 5 0 1 0-9 1l-4 7M9 13a5 5 0 1 0 1 5h8M14 20a5 5 0 1 0 2-8l-4-6"/><circle cx="12" cy="6" r="1"/><circle cx="5" cy="17" r="1"/><circle cx="18" cy="18" r="1"/>`)
	GitHub   = lucideSVG(`<path d="M9 22v-3c-4 1.3-4-2-6-2.5M15 22v-4a3.4 3.4 0 0 0-1-2.5c3.3-.4 6.7-1.6 6.7-7A5.4 5.4 0 0 0 19.2 5 5.1 5.1 0 0 0 19 1.5S17.7 1.1 15 3a14 14 0 0 0-6 0C6.3 1.1 5 1.5 5 1.5A5.1 5.1 0 0 0 4.8 5a5.4 5.4 0 0 0-1.5 3.5c0 5.4 3.4 6.6 6.7 7a3.4 3.4 0 0 0-1 2.5v1"/>`)
	KeyRound = lucideSVG(`<circle cx="16" cy="8" r="1"/><path d="M10 11a6 6 0 1 1 3 3l-2 2H8v3H5v2H2v-4Z"/>`)
)
