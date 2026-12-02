package icons

import (
	"embed"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

//go:embed *.svg
var svgFS embed.FS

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
	SidebarLeft  = glyph("f7-sidebar-left")
	SidebarRight = glyph("f7-sidebar-right")
	Gear         = glyph("f7-gear-alt")
	Plus         = glyph("f7-plus")
	Search       = glyph("f7-search")
	Close        = glyph("f7-xmark")
	ChevronRight = glyph("f7-chevron-right")
	ChevronDown  = glyph("f7-chevron-down")
	ChevronUp    = glyph("f7-chevron-up")
	Folder       = glyph("f7-folder")
	File         = glyph("f7-doc")
	Diff         = glyph("octicon-file-diff-16")
	Terminal     = glyph("meteor-terminal")
	Sparkles     = glyph("f7-sparkles")
	Branch       = glyph("f7-arrow-branch")
	Desktop      = glyph("f7-desktopcomputer")
	Globe        = glyph("f7-globe")
	SplitRight   = glyph("f7-square-split-2x1")
	SplitDown    = glyph("f7-square-split-1x2")
	Zoom         = glyph("f7-arrow-up-left-arrow-down-right")
	Unzoom       = glyph("f7-arrow-down-right-arrow-up-left")
	Refresh      = glyph("f7-arrow-clockwise")
	Check        = glyph("lucide-check")

	// Agent brand logos
	Claude   = glyph("si-claude")
	OpenAI   = glyph("si-openai")
	Gemini   = glyph("si-googlegemini")
	OpenCode = glyph("si-opencode")
	Copilot  = glyph("si-githubcopilot")
	Cursor   = glyph("si-cursor")
	Amp      = glyph("si-amp")
	Cline    = glyph("si-cline")
	Kimi     = glyph("si-kimi")

	// Crisp vector glyphs for Antigravity, OMP/Pi, and status rings
	Antigravity = inline(`<path d="M8 2.2 3.2 13.5h2.1l1.1-2.7h3.2l1.1 2.7h2.1L8 2.2Zm-.9 6.7L8 6.4l.9 2.5H7.1Z"/>`)
	OMP         = inline(`<path d="M3.2 4.5h9.6M5.8 4.5v7.5c0 .9-.4 1.5-1 1.7M10.2 4.5v5.8c0 1.1.5 1.7 1.4 1.7.4 0 .8-.1 1.1-.3"/>`)

	StatusWaiting = inline(`<circle cx="8" cy="8" r="6"/><path d="M6.7 6.3a1.4 1.4 0 1 1 2 1.2c-.5.3-.7.6-.7 1.2v.3"/><circle cx="8" cy="11.4" r=".5" fill="currentColor" stroke="none"/>`)
	StatusDone    = inline(`<circle cx="8" cy="8" r="6"/><path d="M5.4 8.1 7.2 9.9 10.7 6.2"/>`)
	StatusWorking = inline(`<circle cx="8" cy="8" r="6"/><path d="M8 4.8v3.2l2.1 1.3"/>`)
)

// AgentSVG returns the vector logo for a coding agent provider.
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
	case p == "omp", p == "pi", strings.Contains(p, "oh-my-pi"):
		return OMP
	default:
		return Terminal
	}
}

// AgentBrandColor returns the brand accent color for an agent icon.
func AgentBrandColor(provider string, pal theme.Palette) ui.Color {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch {
	case strings.Contains(p, "claude"):
		return ui.Hex("#d97757")
	case strings.Contains(p, "gemini"):
		return ui.Hex("#3186ff")
	case strings.Contains(p, "antigravity"), p == "agy":
		return pal.Accent
	case p == "omp", p == "pi", strings.Contains(p, "oh-my-pi"):
		return ui.Hex("#c084fc")
	default:
		return pal.TextSecondary
	}
}
