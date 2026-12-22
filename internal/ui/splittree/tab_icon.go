package splittree

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TabIcon is the content icon of a tab, the same in the workspace strip and the
// pane header. Its functions are followed; Active, Agent and Shell may be nil.
type TabIcon struct {
	Palette theme.Palette
	Tab     func() Tab
	Ink     func() s.Color
	// Opacity dims brand and file icons.
	Opacity func() float32
	Active  func() bool
	Agent   func(Tab) string
	Shell   func(Tab) string
}

// tabMark is the picture of a TabIcon: an agent's, a shell's or a glyph.
type tabMark struct {
	agent, shell string
	glyph        *ui.SVG
	opacity      float32
}

func (i TabIcon) mark() tabMark {
	t := i.Tab()
	if t.Kind == TabTerminal || t.Kind == TabChat {
		provider := ""
		if i.Agent != nil {
			provider = strings.TrimSpace(i.Agent(t))
		}
		if provider == "" {
			provider = strings.TrimSpace(t.Agent)
		}
		if provider == "" {
			provider = icons.InferAgentFromTitle(t.Title)
		}
		if provider != "" {
			return tabMark{agent: provider, opacity: i.Opacity()}
		}
	}
	glyph, file := icons.File, ""
	switch t.Kind {
	case TabTerminal:
		m := tabMark{shell: t.Shell, opacity: 1}
		if i.Shell != nil {
			if resolved := i.Shell(t); resolved != "" {
				m.shell = resolved
			}
		}
		// The plain prompt glyph shows in ink alone; only brand tiles dim.
		if _, brand := icons.ShellSpec(m.shell); brand {
			m.opacity = i.Opacity()
		}
		return m
	case TabChat:
		glyph = icons.Sparkles
	case TabDiff:
		glyph = icons.Diff
	case TabBrowser:
		glyph, file = icons.Globe, t.DocFilePath
		if t.ActivePageID != "" {
			for _, page := range t.BrowserPages {
				if page.ID == t.ActivePageID {
					file = page.DocFilePath
					break
				}
			}
		}
	default:
		file = t.FilePath
	}
	if file != "" {
		return tabMark{glyph: icons.FileSVG(file, false), opacity: i.Opacity()}
	}
	return tabMark{glyph: glyph, opacity: 1}
}

func (i TabIcon) ink() s.Color {
	if rx.On(i.Active) {
		switch i.Tab().Kind {
		case TabDiff:
			return i.Palette.Accent
		case TabBrowser:
			return i.Palette.Info
		}
	}
	return i.Ink()
}

// Render makes the icon, and makes it anew when it is another picture.
func (i TabIcon) Render() {
	const size = 14
	ink := s.TextColor(i.ink)
	ui.DynamicOn(i.mark, func(m tabMark) {
		switch {
		case m.agent != "":
			icons.RenderAgentWithOpacity(m.agent, size, s.Color{}, m.opacity).Style(ink)
		case m.glyph != nil:
			ui.Icon(m.glyph).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Opacity(m.opacity), ink)
		default:
			icons.RenderShell(m.shell, size, s.Color{}, m.opacity).Style(ink)
		}
	})
}
