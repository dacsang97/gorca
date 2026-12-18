package icons

import (
	"embed"
	"strings"

	"github.com/egoist/mygo/ui"
)

//go:embed gorca-brand.svg si-amp.svg si-cline.svg si-kimi.svg herdr/*.svg
var svgFS embed.FS

//go:embed gorca-brand.png
var BrandLogoPNG []byte

// BrandLogoSVG is the flat vector GOrca mark (Golang Gopher + Orca + terminal prompt).
var BrandLogoSVG = glyph("gorca-brand")

// BrandLogo returns the vector GOrca badge so it renders razor-sharp at any DPI.
func BrandLogo() ui.ImageSource {
	return BrandLogoSVG
}

func glyph(name string) *ui.SVG {
	b, err := svgFS.ReadFile(name + ".svg")
	if err != nil {
		panic("gorca/icons: missing " + name + ".svg: " + err.Error())
	}
	return ui.MustParseSVG(b)
}

var (
	// Unified Lucide 24×24 stroke-width="2" workspace & UI kit icons (zero mixed icon families).
	SidebarLeft    = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M9 3v18"/>`)
	PanelLeftClose = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M9 3v18"/><path d="m16 15-3-3 3-3"/>`)
	PanelLeftOpen  = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M9 3v18"/><path d="m14 9 3 3-3 3"/>`)
	SidebarRight   = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M15 3v18"/>`)

	Gear    = lucideSVG(`<path d="M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915"/><circle cx="12" cy="12" r="3"/>`)
	Sliders = lucideSVG(`<path d="M10 5H3"/><path d="M12 19H3"/><path d="M14 3v4"/><path d="M16 17v4"/><path d="M21 12h-9"/><path d="M21 19h-5"/><path d="M21 5h-7"/><path d="M8 10v4"/><path d="M8 12H3"/>`)
	Plus    = lucideSVG(`<path d="M5 12h14"/><path d="M12 5v14"/>`)
	Minus   = lucideSVG(`<path d="M5 12h14"/>`)
	Search  = lucideSVG(`<path d="m21 21-4.34-4.34"/><circle cx="11" cy="11" r="8"/>`)
	Close   = lucideSVG(`<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`)
	Rename  = lucideSVG(`<path d="M12 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/><path d="M18.375 2.625a1 1 0 0 1 3 3l-9.013 9.014a2 2 0 0 1-.853.505l-2.873.84a.5.5 0 0 1-.62-.62l.84-2.873a2 2 0 0 1 .506-.852z"/>`)
	Check   = lucideSVG(`<path d="M20 6 9 17l-5-5"/>`)
	Copy    = lucideSVG(`<rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>`)
	Trash   = lucideSVG(`<path d="M10 11v6"/><path d="M14 11v6"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/><path d="M3 6h18"/><path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/>`)

	ChevronRight = lucideSVG(`<path d="m9 18 6-6-6-6"/>`)
	ChevronLeft  = lucideSVG(`<path d="m15 18-6-6 6-6"/>`)
	ChevronDown  = lucideSVG(`<path d="m6 9 6 6 6-6"/>`)
	ChevronUp    = lucideSVG(`<path d="m18 15-6-6-6 6"/>`)

	ArrowLeft    = lucideSVG(`<path d="m12 19-7-7 7-7"/><path d="M19 12H5"/>`)
	ArrowRight   = lucideSVG(`<path d="M5 12h14"/><path d="m12 5 7 7-7 7"/>`)
	ArrowUp      = lucideSVG(`<path d="m5 12 7-7 7 7"/><path d="M12 19V5"/>`)
	ArrowDown    = lucideSVG(`<path d="M12 5v14"/><path d="m19 12-7 7-7-7"/>`)
	ExternalLink = lucideSVG(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)

	Folder     = lucideSVG(`<path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>`)
	FolderPlus = lucideSVG(`<path d="M12 10v6"/><path d="M9 13h6"/><path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>`)
	File       = lucideSVG(`<path d="M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z"/><path d="M14 2v5a1 1 0 0 0 1 1h5"/><path d="M10 9H8"/><path d="M16 13H8"/><path d="M16 17H8"/>`)
	FilePlus   = lucideSVG(`<path d="M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z"/><path d="M14 2v5a1 1 0 0 0 1 1h5"/><path d="M9 15h6"/><path d="M12 18v-6"/>`)
	Diff       = lucideSVG(`<circle cx="18" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><path d="M13 6h3a2 2 0 0 1 2 2v7"/><path d="M11 18H8a2 2 0 0 1-2-2V9"/>`)
	Branch     = lucideSVG(`<path d="M15 6a9 9 0 0 0-9 9V3"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/>`)
	GitCommit  = lucideSVG(`<circle cx="12" cy="12" r="3"/><line x1="3" x2="9" y1="12" y2="12"/><line x1="15" x2="21" y1="12" y2="12"/>`)
	Download   = lucideSVG(`<path d="M12 15V3"/><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m7 10 5 5 5-5"/>`)
	Upload     = lucideSVG(`<path d="M12 3v12"/><path d="m17 8-5-5-5 5"/><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/>`)
	RotateCcw  = lucideSVG(`<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/>`)
	Refresh    = lucideSVG(`<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M8 16H3v5"/>`)

	Terminal   = lucideSVG(`<path d="M12 19h8"/><path d="m4 17 6-6-6-6"/>`)
	Sparkles   = lucideSVG(`<path d="M11.017 2.814a1 1 0 0 1 1.966 0l1.051 5.558a2 2 0 0 0 1.594 1.594l5.558 1.051a1 1 0 0 1 0 1.966l-5.558 1.051a2 2 0 0 0-1.594 1.594l-1.051 5.558a1 1 0 0 1-1.966 0l-1.051-5.558a2 2 0 0 0-1.594-1.594l-5.558-1.051a1 1 0 0 1 0-1.966l5.558-1.051a2 2 0 0 0 1.594-1.594z"/><path d="M20 2v4"/><path d="M22 4h-4"/><circle cx="4" cy="20" r="2"/>`)
	Desktop    = lucideSVG(`<rect width="20" height="14" x="2" y="3" rx="2"/><line x1="8" x2="16" y1="21" y2="21"/><line x1="12" x2="12" y1="17" y2="21"/>`)
	Server     = lucideSVG(`<rect width="20" height="8" x="2" y="2" rx="2" ry="2"/><rect width="20" height="8" x="2" y="14" rx="2" ry="2"/><line x1="6" x2="6.01" y1="6" y2="6"/><line x1="6" x2="6.01" y1="18" y2="18"/>`)
	Smartphone = lucideSVG(`<rect width="14" height="20" x="5" y="2" rx="2" ry="2"/><path d="M12 18h.01"/>`)
	QrCode     = lucideSVG(`<rect width="5" height="5" x="3" y="3" rx="1"/><rect width="5" height="5" x="16" y="3" rx="1"/><rect width="5" height="5" x="3" y="16" rx="1"/><path d="M21 16h-3a2 2 0 0 0-2 2v3"/><path d="M21 21v.01"/><path d="M12 7v3a2 2 0 0 1-2 2H7"/><path d="M3 12h.01"/><path d="M12 3h.01"/><path d="M12 16v.01"/><path d="M16 12h1"/><path d="M21 12v.01"/><path d="M12 21v-1"/>`)
	Globe      = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/>`)

	SplitRight = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M12 3v18"/>`)
	SplitDown  = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M3 12h18"/>`)
	Zoom       = lucideSVG(`<path d="M15 3h6v6"/><path d="m21 3-7 7"/><path d="m3 21 7-7"/><path d="M9 21H3v-6"/>`)
	Unzoom     = lucideSVG(`<path d="m14 10 7-7"/><path d="M20 10h-6V4"/><path d="m3 21 7-7"/><path d="M4 14h6v6"/>`)

	Paintbrush     = lucideSVG(`<path d="M12 22a1 1 0 0 1 0-20 10 9 0 0 1 10 9 5 5 0 0 1-5 5h-2.25a1.75 1.75 0 0 0-1.4 2.8l.3.4a1.75 1.75 0 0 1-1.4 2.8z"/><circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/>`)
	Keyboard       = lucideSVG(`<path d="M10 8h.01"/><path d="M12 12h.01"/><path d="M14 8h.01"/><path d="M16 12h.01"/><path d="M18 8h.01"/><path d="M6 8h.01"/><path d="M7 16h10"/><path d="M8 12h.01"/><rect width="20" height="16" x="2" y="4" rx="2"/>`)
	Hammer         = lucideSVG(`<path d="m15 12-9.373 9.373a1 1 0 0 1-3.001-3L12 9"/><path d="m18 15 4-4"/><path d="m21.5 11.5-1.914-1.914A2 2 0 0 1 19 8.172v-.344a2 2 0 0 0-.586-1.414l-1.657-1.657A6 6 0 0 0 12.516 3H9l1.243 1.243A6 6 0 0 1 12 8.485V10l2 2h1.172a2 2 0 0 1 1.414.586L18.5 14.5"/>`)
	Shield         = lucideSVG(`<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/>`)
	Clock          = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/>`)
	CalendarClock  = lucideSVG(`<path d="M21 7.5V6a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h3.5"/><path d="M16 2v4"/><path d="M8 2v4"/><path d="M3 10h5"/><path d="M17.5 17.5 16 16.3V14"/><circle cx="16" cy="16" r="6"/>`)
	Play           = lucideSVG(`<polygon points="7 3 21 12 7 21 7 3"/>`)
	Pause          = lucideSVG(`<rect x="14" y="4" width="4" height="16" rx="1"/><rect x="6" y="4" width="4" height="16" rx="1"/>`)
	MoreHorizontal = lucideSVG(`<circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/><circle cx="5" cy="12" r="1"/>`)
	Bell           = lucideSVG(`<path d="M10.268 21a2 2 0 0 0 3.464 0"/><path d="M3.262 15.326A1 1 0 0 0 4 17h16a1 1 0 0 0 .74-1.673C19.41 13.956 18 12.499 18 8A6 6 0 0 0 6 8c0 4.499-1.411 5.956-2.738 7.326"/>`)
	BellFilled     = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" fill-rule="evenodd" clip-rule="evenodd" d="M5.25 9A6.75 6.75 0 0 1 12 2.25 6.75 6.75 0 0 1 18.75 9v3.75c0 .526.214 1.03.594 1.407l.53.532a.75.75 0 0 1-.53 1.28H4.656a.75.75 0 0 1-.53-1.28l.53-.532A1.989 1.989 0 0 0 5.25 12.75V9Zm6.75 12a3 3 0 0 0 2.996-2.825.75.75 0 0 0-.748-.8h-4.5a.75.75 0 0 0-.748.8A3 3 0 0 0 12 21Z"/></svg>`))
	Pin            = lucideSVG(`<path d="M12 17v5"/><path d="M9 9.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 14.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-1.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 9.76V6h1a2 2 0 0 0 0-4H8a2 2 0 0 0 0 4h1z"/>`)
	Command        = lucideSVG(`<path d="M15 6v12a3 3 0 1 0 3-3H6a3 3 0 1 0 3 3V6a3 3 0 1 0-3 3h12a3 3 0 1 0-3-3"/>`)
	ListFilter     = lucideSVG(`<path d="M3 6h18"/><path d="M7 12h10"/><path d="M10 18h4"/>`)
	Activity       = lucideSVG(`<path d="M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2"/>`)
	Layers         = lucideSVG(`<path d="M12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83z"/><path d="M2 12a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 12"/><path d="M2 17a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 17"/>`)

	Link2          = lucideSVG(`<path d="M9 17H7A5 5 0 0 1 7 7h2"/><path d="M15 7h2a5 5 0 1 1 0 10h-2"/><line x1="8" x2="16" y1="12" y2="12"/>`)
	LayoutGrid     = lucideSVG(`<rect width="7" height="7" x="3" y="3" rx="1"/><rect width="7" height="7" x="14" y="3" rx="1"/><rect width="7" height="7" x="14" y="14" rx="1"/><rect width="7" height="7" x="3" y="14" rx="1"/>`)
	BadgeCheck     = lucideSVG(`<path d="M3.85 8.62a4 4 0 0 1 4.78-4.77 4 4 0 0 1 6.74 0 4 4 0 0 1 4.78 4.78 4 4 0 0 1 0 6.74 4 4 0 0 1-4.77 4.78 4 4 0 0 1-6.75 0 4 4 0 0 1-4.78-4.77 4 4 0 0 1 0-6.76Z"/><path d="m9 12 2 2 4-4"/>`)
	BookOpen       = lucideSVG(`<path d="M12 7v14"/><path d="M3 18a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h5a4 4 0 0 1 4 4 4 4 0 0 1 4-4h5a1 1 0 0 1 1 1v13a1 1 0 0 1-1 1h-6a3 3 0 0 0-3 3 3 3 0 0 0-3-3z"/>`)
	Zap            = lucideSVG(`<path d="M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z"/>`)
	Plug           = lucideSVG(`<path d="M12 22v-5"/><path d="M9 8V2"/><path d="M15 8V2"/><path d="M18 8v5a6 6 0 0 1-12 0V8Z"/>`)
	Rocket         = lucideSVG(`<path d="M4.5 16.5c-1.5 1.26-2 5-2 5s3.74-.5 5-2c.71-.84.7-2.13-.09-2.91a2.18 2.18 0 0 0-2.91-.09z"/><path d="m12 15-3-3a22 22 0 0 1 2-3.95A12.88 12.88 0 0 1 22 2c0 2.72-.78 7.5-6 11a22.35 22.35 0 0 1-4 2z"/><path d="M9 12H4s.55-3.03 2-4c1.62-1.08 5 0 5 0"/><path d="M12 15v5s3.03-.55 4-2c1.08-1.62 0-5 0-5"/>`)
	FileText       = lucideSVG(`<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/><path d="M10 9H8"/><path d="M16 13H8"/><path d="M16 17H8"/>`)
	CodeXml        = lucideSVG(`<path d="m18 16 4-4-4-4"/><path d="m6 8-4 4 4 4"/><path d="m14.5 4-5 16"/>`)
	Wrench         = lucideSVG(`<path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z"/>`)
	UserRoundCheck = lucideSVG(`<path d="M2 21a8 8 0 0 1 13.292-6"/><circle cx="10" cy="8" r="5"/><path d="m16 19 2 2 4-4"/>`)
	Share2         = lucideSVG(`<circle cx="18" cy="5" r="3"/><circle cx="6" cy="12" r="3"/><circle cx="18" cy="19" r="3"/><line x1="8.59" x2="15.42" y1="13.51" y2="17.49"/><line x1="15.41" x2="8.59" y1="6.51" y2="10.49"/>`)
	Moon           = lucideSVG(`<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>`)
	Smile          = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="M8 14s1.5 2 4 2 4-2 4-2"/><line x1="9" x2="9.01" y1="9" y2="9"/><line x1="15" x2="15.01" y1="9" y2="9"/>`)
	Brain          = lucideSVG(`<path d="M12 5a3 3 0 1 0-5.997.125 4 4 0 0 0-2.526 5.77 4 4 0 0 0 .556 6.588A4 4 0 1 0 12 18Z"/><path d="M12 5a3 3 0 1 1 5.997.125 4 4 0 0 1 2.526 5.77 4 4 0 0 1-.556 6.588A4 4 0 1 1 12 18Z"/><path d="M15 13a4.5 4.5 0 0 1-3-4 4.5 4.5 0 0 1-3 4"/><path d="M17.599 6.5a3 3 0 0 0 .399-1.375"/><path d="M6.003 5.125A3 3 0 0 0 6.401 6.5"/>`)
	Users          = lucideSVG(`<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>`)
	Laptop         = lucideSVG(`<path d="M20 16V7a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v9m16 0H4m16 0 1.28 2.55a1 1 0 0 1-.9 1.45H3.62a1 1 0 0 1-.9-1.45L4 16"/>`)
	Eye            = lucideSVG(`<path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"/><circle cx="12" cy="12" r="3"/>`)
	Paperclip      = lucideSVG(`<path d="m16 6-8.414 8.586a2 2 0 0 0 2.829 2.829l8.414-8.586a4 4 0 1 0-5.657-5.657l-8.379 8.551a6 6 0 1 0 8.485 8.485l8.379-8.551"/>`)
	Send           = lucideSVG(`<path d="M14.536 21.686a.5.5 0 0 0 .937-.024l6.5-19a.496.496 0 0 0-.635-.635l-19 6.5a.5.5 0 0 0-.024.937l7.93 3.18a2 2 0 0 1 1.112 1.11z"/><path d="m21.854 2.147-10.94 10.939"/>`)
	StopSquare     = lucideSVG(`<rect width="16" height="16" x="4" y="4" rx="2"/>`)
	MessageSquare  = lucideSVG(`<path d="M22 17a2 2 0 0 1-2 2H6.828a2 2 0 0 0-1.414.586l-2.202 2.202A.71.71 0 0 1 2 21.286V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2z"/>`)

	LoaderCircle  = lucideSVG(`<path d="M21 12a9 9 0 1 1-6.219-8.56"/>`)
	CircleCheck   = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="m16 9-5.5 5.5L8 12"/>`)
	CircleX       = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="m15 9-6 6"/><path d="m9 9 6 6"/>`)
	TriangleAlert = lucideSVG(`<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3"/><path d="M12 9v4"/><path d="M12 17h.01"/>`)
	Info          = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="M12 16v-4"/><path d="M12 8h.01"/>`)

	// Apple / platform modifier keycap vector glyphs (matching lobe-mygo Hotkey)
	KeyCommand = lucideSVG(`<path d="M15 6v12a3 3 0 1 0 3-3H6a3 3 0 1 0 3 3V6a3 3 0 1 0-3 3h12a3 3 0 1 0-3-3"/>`)
	KeyOption  = lucideSVG(`<path d="M14 3h7"/><path d="M3 3h5.28a1 1 0 0 1 .948.684l5.544 16.632a1 1 0 0 0 .949.684H21"/>`)
	KeyShift   = lucideSVG(`<path d="M9 19a1 1 0 0 0 1 1h4a1 1 0 0 0 1-1v-6a1 1 0 0 1 1-1h3.293a.707.707 0 0 0 .5-1.207l-7.086-7.086a1 1 0 0 0-1.414 0l-7.086 7.086a.707.707 0 0 0 .5 1.207H8a1 1 0 0 1 1 1z"/>`)
	KeyEnter   = lucideSVG(`<path d="M20 4v7a4 4 0 0 1-4 4H4"/><path d="m9 10-5 5 5 5"/>`)

	// Herdr-App & Orca agent brand marks
	Claude      = glyph("herdr/claude")
	OpenAI      = glyph("herdr/codex")
	Gemini      = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><defs><linearGradient id="gorca-gemini" x1="0" y1="24" x2="24" y2="0" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#4796E3"/><stop offset="0.5" stop-color="#9177C7"/><stop offset="1" stop-color="#CA6673"/></linearGradient></defs><path fill="url(#gorca-gemini)" d="M11.04 19.32Q12 21.51 12 24q0-2.49.93-4.68.96-2.19 2.58-3.81t3.81-2.55Q21.51 12 24 12q-2.49 0-4.68-.93a12.3 12.3 0 0 1-3.81-2.58 12.3 12.3 0 0 1-2.58-3.81Q12 2.49 12 0q0 2.49-.96 4.68-.93 2.19-2.55 3.81a12.3 12.3 0 0 1-3.81 2.58Q2.49 12 0 12q2.49 0 4.68.96 2.19.93 3.81 2.55t2.55 3.81"/></svg>`))
	OpenCode    = glyph("herdr/opencode")
	Copilot     = glyph("herdr/copilot")
	Cursor      = glyph("herdr/cursor")
	OMP         = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><defs><linearGradient id="gorca-omp" x1="10" y1="14" x2="54" y2="56" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#F04DB8"/><stop offset="0.5" stop-color="#9B6DFF"/><stop offset="1" stop-color="#4FD6F7"/></linearGradient></defs><path fill="url(#gorca-omp)" d="M10 14h44v9H43v33h-9V23h-9v22h-9V23H10z"/></svg>`))
	Pi          = glyph("herdr/pi")
	Shell       = glyph("herdr/shell")
	Amp         = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="#F34E3F" d="M15.087 23.18L12.03 24l-2.097-7.823-5.738 5.738-2.251-2.251 5.718-5.719-7.769-2.082.82-3.057 11.294 3.08 3.08 11.295z"/><path fill="#F34E3F" d="M19.505 18.762l-3.057.82-2.564-9.573-9.572-2.564.819-3.057 11.295 3.079 3.08 11.295z"/><path fill="#F34E3F" d="M23.893 14.374l-3.057.82-2.565-9.572L8.7 3.057 9.52 0l11.295 3.08 3.079 11.294z"/></svg>`))
	Cline       = glyph("si-cline")
	Kimi        = glyph("si-kimi")
	Antigravity = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><defs><linearGradient id="gorca-agy" x1="2" y1="22" x2="22" y2="2" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#00B95C"/><stop offset="0.36" stop-color="#3186FF"/><stop offset="0.72" stop-color="#FC413D"/><stop offset="1" stop-color="#FBBC04"/></linearGradient></defs><path fill="url(#gorca-agy)" d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z"/></svg>`))
	Grok        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor" fill-rule="evenodd"><path d="M9.27 15.29l7.978-5.897c.391-.29.95-.177 1.137.272.98 2.369.542 5.215-1.41 7.169-1.951 1.954-4.667 2.382-7.149 1.406l-2.711 1.257c3.889 2.661 8.611 2.003 11.562-.953 2.341-2.344 3.066-5.539 2.388-8.42l.006.007c-.983-4.232.242-5.924 2.75-9.383.06-.082.12-.164.179-.248l-3.301 3.305v-.01L9.267 15.292M7.623 16.723c-2.792-2.67-2.31-6.801.071-9.184 1.761-1.763 4.647-2.483 7.166-1.425l2.705-1.25a7.808 7.808 0 00-1.829-1A8.975 8.975 0 005.984 5.83c-2.533 2.536-3.33 6.436-1.962 9.764 1.022 2.487-.653 4.246-2.34 6.022-.599.63-1.199 1.259-1.682 1.925l7.62-6.815"/></svg>`))
	Goose       = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor" fill-rule="evenodd"><path d="M21.595 23.61c1.167-.254 2.405-.944 2.405-.944l-2.167-1.784a12.124 12.124 0 01-2.695-3.131 12.127 12.127 0 00-3.97-4.049l-.794-.462a1.115 1.115 0 01-.488-.815.844.844 0 01.154-.575c.413-.582 2.548-3.115 2.94-3.44.503-.416 1.065-.762 1.586-1.159.074-.056.148-.112.221-.17l.009-.007c.167-.131.325-.272.45-.438.453-.524.563-.988.59-1.193-.061-.197-.244-.639-.753-1.148.319.02.705.272 1.056.569.235-.376.481-.773.727-1.171.165-.266-.08-.465-.086-.471v-.002c-.007-.007-.206-.25-.471-.086-.567.35-1.134.702-1.639 1.021 0 0-.597-.012-1.305.599a2.464 2.464 0 00-.438.45l-.007.009-.17.221c-.397.521-.743 1.083-1.16 1.587-.323.391-2.857 2.526-3.44 2.94a.842.842 0 01-.574.153 1.115 1.115 0 01-.815-.488l-.462-.794a12.123 12.123 0 00-4.049-3.97 12.133 12.133 0 01-3.13-2.695L1.332 0S.643 1.238.39 2.405c.352.428 1.27 1.49 2.34 2.302C1.58 4.167.73 3.75.06 3.4c-.103.765-.063 1.92.043 2.816.726.317 1.961.806 3.219 1.066-1.006.236-2.11.278-2.961.262.15.554.358 1.119.64 1.688.119.263.25.52.39.77.452.125 2.222.383 3.164.171l-2.51.897a27.776 27.776 0 002.544 2.726c2.031-1.092 2.494-1.241 4.018-2.238-2.467 2.008-3.108 2.828-3.8 3.67l-.483.678a4.2 4.2 0 00-.65 1.117c-.61 1.31-1.47 4.1-1.47 4.1-.154.486.202.842.674.674 0 0 2.79-.861 4.1-1.47.392-.182.766-.4 1.118-.65l.677-.483.701-.586s1.705 2.02 3.458 3.349l.896-2.511c-.211.942.046 2.712.17 3.163.252.142.509.272.772.392.569.28 1.134.49 1.688.64-.016-.853.026-1.956.261-2.962.26 1.258.75 2.493 1.067 3.219.895.106 2.051.146 2.816.043a73.87 73.87 0 01-1.308-2.67c.811 1.07 1.874 1.988 2.302 2.34h-.001z"/></svg>`))
	Aider       = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><path d="M3 4a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v16a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V4zm4.8 13h2.3l.7-2.1h2.4l.7 2.1h2.3L13.1 7h-2.2L7.8 17zm3.6-4.2.6-2 .6 2h-1.2z"/></svg>`))
	Droid       = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="1.5" y="1.5" width="21" height="21" rx="4.5" fill="#18191E"/><circle cx="12" cy="12" r="2.2" fill="#FFFFFF"/><g stroke="#FFFFFF" stroke-width="1.8" stroke-linecap="round"><line x1="12" y1="4.8" x2="12" y2="8.1"/><line x1="12" y1="15.9" x2="12" y2="19.2"/><line x1="4.8" y1="12" x2="8.1" y2="12"/><line x1="15.9" y1="12" x2="19.2" y2="12"/><line x1="6.9" y1="6.9" x2="9.3" y2="9.3"/><line x1="14.7" y1="14.7" x2="17.1" y2="17.1"/><line x1="17.1" y1="6.9" x2="14.7" y2="9.3"/><line x1="9.3" y1="14.7" x2="6.9" y2="17.1"/></g></svg>`))
	Kilo        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512"><rect width="512" height="512" rx="96" fill="#18191E"/><path fill="#FAF74F" d="M322 377H377V421H307.857L278 391.143V322H322V377ZM421 307.857L391.143 278H322V322L377 322V377H421V307.857ZM234 278H190V322H234V278ZM91 391.143L120.857 421H234V377H135V278H91V391.143ZM371.172 189.999V120.856L341.315 90.9995H278V135H327.172V189.999H278V233.999H421V189.999H371.172ZM135 91H91V233.999H135V184.5H190V233.999H234V184.5L190 140.5H135V91ZM234 91H190V140.5H234V91Z"/></svg>`))
	Kiro        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="1.5" y="1.5" width="21" height="21" rx="4.5" fill="#9046FF"/><path fill="#FFFFFF" d="M7.9 16.5c-1.5 3.3 1.7 4.2 4.1 2.2.7 2.2 3.3.6 4.3-1.1 2.1-3.8 1.3-7.6 1-8.4-1.5-5.4-8.9-5.4-10.2 0-.3 1-.3 2.1-.5 3.2-.2 1.2-.5 1.8-1 2.9-.4.7 0 2 2.3 1.2z"/><ellipse cx="12.5" cy="10" rx="0.9" ry="1.3" fill="#18191E"/><ellipse cx="15.2" cy="10" rx="0.9" ry="1.3" fill="#18191E"/></svg>`))
	Bot         = lucideSVG(`<path d="M12 8V4H8"/><rect width="16" height="12" x="4" y="8" rx="2"/><path d="M2 14h2"/><path d="M20 14h2"/><path d="M15 13v2"/><path d="M9 13v2"/>`)

	// Orca branded terminal shell tiles (PowerShell, CMD, WSL, Git Bash)
	ShellPowerShell = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="1.5" y="3" width="21" height="18" rx="3" fill="#2E74B5"/><path d="M6.5 7.5l6 4.5-6 4.5-1.2-1.2 4.4-3.3-4.4-3.3z" fill="#FFFFFF"/><rect x="12.5" y="15.1" width="5.2" height="1.5" rx="0.5" fill="#FFFFFF"/></svg>`))
	ShellCmd        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="1.5" y="3" width="21" height="18" rx="3" fill="#26282E"/><path d="M6 8l4 4-4 4-1.2-1.2L7.6 12 4.8 9.2z" fill="#FFFFFF"/><rect x="10.8" y="15" width="7.2" height="1.5" rx="0.5" fill="#FFFFFF"/></svg>`))
	ShellWSL        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="1.5" y="3" width="21" height="18" rx="3" fill="#F4B400"/><path fill="none" stroke="#1B1B1E" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" d="M4.6 9.4l1.1 5.2 1.4-3.6 1.4 3.6 1.1-5.2M14.8 9.7c-.5-.3-1.9-.4-2.1.6-.2.9 2.4 1.1 2.2 2.4-.2 1.2-1.9 1.1-2.5.7M17.1 9.4v5.1h2.5"/></svg>`))
	ShellGitBash    = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="3.5" y="3.5" width="17" height="17" rx="3.2" transform="rotate(45 12 12)" fill="#F05032"/><path fill="none" stroke="#FFFFFF" stroke-width="1.7" stroke-linecap="round" d="M9.4 6.8L14.8 12.2M12 9.4v6.2"/><circle cx="12" cy="9.4" r="1.45" fill="#FFFFFF"/><circle cx="14.8" cy="12.2" r="1.45" fill="#FFFFFF"/><circle cx="12" cy="15.6" r="1.45" fill="#FFFFFF"/></svg>`))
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
		return OpenAI, true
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

// RenderAgent renders an agent mark cleanly: brand-colored SVGs (Claude, Codex, Gemini, OMP,
// Antigravity, Amp, Droid, Kilo, Kiro) render via ui.Image so their native fills & gradients
// stay intact, while silhouette marks tint via ui.Icon.
func RenderAgent(c *ui.Context, provider string, size float32, tint ui.Color) ui.Element {
	return RenderAgentWithOpacity(c, provider, size, tint, 1)
}

// RenderAgentWithOpacity renders an agent mark and dims full-color brand badges when opacity < 1
// (matching Herdr & Orca inactive tab icon dimming).
func RenderAgentWithOpacity(c *ui.Context, provider string, size float32, tint ui.Color, opacity float32) ui.Element {
	svg, fullColor := AgentSpec(provider)
	if fullColor {
		el := ui.Image(c, svg).Size(size, size).Shrink(0)
		if opacity > 0 && opacity < 1 {
			el.Opacity(opacity)
		}
		return el
	}
	return ui.Icon(c, svg).Size(size, size).TextColor(tint).Shrink(0)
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
func RenderShell(c *ui.Context, shell string, size float32, tint ui.Color, opacity float32) ui.Element {
	svg, fullColor := ShellSpec(shell)
	if fullColor {
		el := ui.Image(c, svg).Size(size, size).Shrink(0)
		if opacity > 0 && opacity < 1 {
			el.Opacity(opacity)
		}
		return el
	}
	return ui.Icon(c, svg).Size(size, size).TextColor(tint).Shrink(0)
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

// Settings panel glyphs.
var (
	FolderOpen = lucideSVG(`<path d="m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2"/>`)
	ListTodo   = lucideSVG(`<rect x="3" y="5" width="6" height="6" rx="1"/><path d="m3 17 2 2 4-4"/><path d="M13 6h8"/><path d="M13 12h8"/><path d="M13 18h8"/>`)
	PanelRight = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M15 3v18"/>`)
)
