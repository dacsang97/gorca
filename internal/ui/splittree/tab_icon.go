package splittree

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// RenderIcon draws the same content icon in the workspace strip and pane header.
func (t Tab) RenderIcon(c *ui.Context, p theme.Palette, ink ui.Color, opacity float32, active bool, agent, shell func(Tab) string) {
	const size = 14
	if t.Kind == TabTerminal || t.Kind == TabChat {
		provider := ""
		if agent != nil {
			provider = strings.TrimSpace(agent(t))
		}
		if provider == "" {
			provider = strings.TrimSpace(t.Agent)
		}
		if provider == "" {
			provider = icons.InferAgentFromTitle(t.Title)
		}
		if provider != "" {
			icons.RenderAgentWithOpacity(c, provider, size, ink, opacity)
			return
		}
	}
	glyph, file := icons.File, ""
	switch t.Kind {
	case TabTerminal:
		name := t.Shell
		if shell != nil {
			if resolved := shell(t); resolved != "" {
				name = resolved
			}
		}
		icons.RenderShell(c, name, size, ink, opacity)
		return
	case TabChat:
		glyph = icons.Sparkles
	case TabDiff:
		glyph = icons.Diff
		if active {
			ink = p.Accent
		}
	case TabBrowser:
		glyph, file = icons.Globe, t.DocFilePath
		if active {
			ink = p.Info
		}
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
		ui.Icon(c, icons.FileSVG(file, p.IsDark)).TextColor(ink).Size(size, size).Shrink(0).Opacity(opacity)
		return
	}
	ui.Icon(c, glyph).Size(size, size).TextColor(ink).Shrink(0)
}
