package icons

import (
	"embed"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

//go:embed *.svg herdr/*.svg
var svgFS embed.FS

//go:embed gorca-brand.png
var BrandLogoPNG []byte

// BrandLogoSVG is the pure flat vector GOrca mark (Golang Gopher + Orca + terminal prompt).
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

func inline(shapes string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` + shapes + `</svg>`))
}

var (
	// Herdr-App Lucide workspace chrome icons
	SidebarLeft  = glyph("herdr/sidebar")
	SidebarRight = glyph("herdr/panel-right")
	Gear         = glyph("herdr/settings")
	Plus         = glyph("herdr/plus")
	Search       = glyph("herdr/search")
	Close        = glyph("herdr/x")
	Rename       = glyph("herdr/square-pen")
	ChevronRight = glyph("herdr/chevron-right")
	ChevronDown  = glyph("herdr/chevron-down")
	ChevronUp    = glyph("f7-chevron-up")
	Folder       = glyph("herdr/folder")
	File         = glyph("herdr/file-text")
	Diff         = glyph("herdr/git-compare")
	Terminal     = glyph("herdr/terminal")
	Sparkles     = glyph("f7-sparkles")
	Branch       = glyph("herdr/git-branch")
	Desktop      = glyph("herdr/monitor")
	Globe        = glyph("f7-globe")
	SplitRight   = glyph("f7-square-split-2x1")
	SplitDown    = glyph("f7-square-split-1x2")
	Zoom         = glyph("f7-arrow-up-left-arrow-down-right")
	Unzoom       = glyph("f7-arrow-down-right-arrow-up-left")
	Refresh      = glyph("f7-arrow-clockwise")
	Check        = glyph("herdr/check")
	Paintbrush   = glyph("f7-paintbrush")
	Keyboard     = glyph("f7-keyboard")
	Server       = glyph("herdr/server")

	// Herdr-App agent logos
	Claude   = glyph("herdr/claude")
	OpenAI   = glyph("herdr/codex")
	Gemini   = glyph("herdr/gemini")
	OpenCode = glyph("herdr/opencode")
	Copilot  = glyph("herdr/copilot")
	Cursor   = glyph("herdr/cursor")
	OMP      = glyph("herdr/omp")
	Pi       = glyph("herdr/pi")
	Shell    = glyph("herdr/shell")
	Amp      = glyph("si-amp")
	Cline    = glyph("si-cline")
	Kimi     = glyph("si-kimi")

	// Herdr Antigravity silhouette (clean vector path without SVG blur filters)
	Antigravity = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z"/></svg>`))

	StatusWaiting = inline(`<circle cx="8" cy="8" r="6"/><path d="M6.7 6.3a1.4 1.4 0 1 1 2 1.2c-.5.3-.7.6-.7 1.2v.3"/><circle cx="8" cy="11.4" r=".5" fill="currentColor" stroke="none"/>`)
	StatusDone    = inline(`<circle cx="8" cy="8" r="6"/><path d="M5.4 8.1 7.2 9.9 10.7 6.2"/>`)
	StatusWorking = inline(`<circle cx="8" cy="8" r="6"/><path d="M8 4.8v3.2l2.1 1.3"/>`)
)

// AgentSVG returns the Herdr-App vector icon for a coding agent provider.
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

// AgentBrandColor returns the brand accent color for an agent icon.
func AgentBrandColor(provider string, pal theme.Palette) ui.Color {
	return pal.TextSecondary
}
