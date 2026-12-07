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

	Paintbrush = lucideSVG(`<path d="M12 22a1 1 0 0 1 0-20 10 9 0 0 1 10 9 5 5 0 0 1-5 5h-2.25a1.75 1.75 0 0 0-1.4 2.8l.3.4a1.75 1.75 0 0 1-1.4 2.8z"/><circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/>`)
	Keyboard   = lucideSVG(`<path d="M10 8h.01"/><path d="M12 12h.01"/><path d="M14 8h.01"/><path d="M16 12h.01"/><path d="M18 8h.01"/><path d="M6 8h.01"/><path d="M7 16h10"/><path d="M8 12h.01"/><rect width="20" height="16" x="2" y="4" rx="2"/>`)
	Shield     = lucideSVG(`<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/>`)
	Clock      = lucideSVG(`<circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/>`)
	Bell       = lucideSVG(`<path d="M10.268 21a2 2 0 0 0 3.464 0"/><path d="M3.262 15.326A1 1 0 0 0 4 17h16a1 1 0 0 0 .74-1.673C19.41 13.956 18 12.499 18 8A6 6 0 0 0 6 8c0 4.499-1.411 5.956-2.738 7.326"/>`)
	BellFilled = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" fill-rule="evenodd" clip-rule="evenodd" d="M5.25 9A6.75 6.75 0 0 1 12 2.25 6.75 6.75 0 0 1 18.75 9v3.75c0 .526.214 1.03.594 1.407l.53.532a.75.75 0 0 1-.53 1.28H4.656a.75.75 0 0 1-.53-1.28l.53-.532A1.989 1.989 0 0 0 5.25 12.75V9Zm6.75 12a3 3 0 0 0 2.996-2.825.75.75 0 0 0-.748-.8h-4.5a.75.75 0 0 0-.748.8A3 3 0 0 0 12 21Z"/></svg>`))
	Pin        = lucideSVG(`<path d="M12 17v5"/><path d="M9 9.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 14.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-1.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 9.76V6h1a2 2 0 0 0 0-4H8a2 2 0 0 0 0 4h1z"/>`)
	Command    = lucideSVG(`<path d="M15 6v12a3 3 0 1 0 3-3H6a3 3 0 1 0 3 3V6a3 3 0 1 0-3 3h12a3 3 0 1 0-3-3"/>`)
	ListFilter = lucideSVG(`<path d="M3 6h18"/><path d="M7 12h10"/><path d="M10 18h4"/>`)
	Activity   = lucideSVG(`<path d="M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2"/>`)
	Layers     = lucideSVG(`<path d="M12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83z"/><path d="M2 12a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 12"/><path d="M2 17a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 17"/>`)

	Paperclip     = lucideSVG(`<path d="m16 6-8.414 8.586a2 2 0 0 0 2.829 2.829l8.414-8.586a4 4 0 1 0-5.657-5.657l-8.379 8.551a6 6 0 1 0 8.485 8.485l8.379-8.551"/>`)
	Send          = lucideSVG(`<path d="M14.536 21.686a.5.5 0 0 0 .937-.024l6.5-19a.496.496 0 0 0-.635-.635l-19 6.5a.5.5 0 0 0-.024.937l7.93 3.18a2 2 0 0 1 1.112 1.11z"/><path d="m21.854 2.147-10.94 10.939"/>`)
	StopSquare    = lucideSVG(`<rect width="16" height="16" x="4" y="4" rx="2"/>`)
	MessageSquare = lucideSVG(`<path d="M22 17a2 2 0 0 1-2 2H6.828a2 2 0 0 0-1.414.586l-2.202 2.202A.71.71 0 0 1 2 21.286V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2z"/>`)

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

	// Herdr-App agent brand marks
	Claude      = glyph("herdr/claude")
	OpenAI      = glyph("herdr/codex")
	Gemini      = glyph("herdr/gemini")
	OpenCode    = glyph("herdr/opencode")
	Copilot     = glyph("herdr/copilot")
	Cursor      = glyph("herdr/cursor")
	OMP         = glyph("herdr/omp")
	Pi          = glyph("herdr/pi")
	Shell       = glyph("herdr/shell")
	Amp         = glyph("si-amp")
	Cline       = glyph("si-cline")
	Kimi        = glyph("si-kimi")
	Antigravity = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z"/></svg>`))
)

// AgentSVG returns the vector mark for a coding agent provider.
func AgentSVG(provider string) *ui.SVG {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch {
	case strings.Contains(p, "claude"):
		return Claude
	case strings.Contains(p, "codex"), strings.Contains(p, "openai"):
		return OpenAI
	case strings.Contains(p, "gemini"):
		return Gemini
	case strings.Contains(p, "opencode"):
		return OpenCode
	case strings.Contains(p, "copilot"):
		return Copilot
	case strings.Contains(p, "cursor"):
		return Cursor
	case strings.Contains(p, "amp"):
		return Amp
	case strings.Contains(p, "cline"):
		return Cline
	case strings.Contains(p, "kimi"):
		return Kimi
	case strings.Contains(p, "antigravity"), p == "agy":
		return Antigravity
	case p == "omp", strings.Contains(p, "oh-my-pi"):
		return OMP
	case p == "pi":
		return Pi
	default:
		return Shell
	}
}

// RenderAgent renders an agent mark cleanly: full-color SVGs (Codex) render via ui.Image so their
// white badge background never collapses into a solid monochrome square, while silhouette marks tint via ui.Icon.
func RenderAgent(c *ui.Context, provider string, size float32, tint ui.Color) ui.Element {
	svg := AgentSVG(provider)
	if svg == OpenAI {
		return ui.Image(c, svg).Size(size, size).Shrink(0)
	}
	return ui.Icon(c, svg).Size(size, size).TextColor(tint).Shrink(0)
}
