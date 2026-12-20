package chatpane

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/linediff"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// fileDiff is one file's change, ready to draw.
type fileDiff struct {
	path    string
	hunks   []linediff.Hunk
	added   int
	removed int
	// excerpt says the hunks come from the texts of an edit: their line
	// numbers count from the edited passage, not from the file.
	excerpt bool
}

func parsedDiff(path, patch string) fileDiff {
	hunks := linediff.Parse(patch)
	added, removed := linediff.Stat(hunks)
	return fileDiff{path: path, hunks: hunks, added: added, removed: removed}
}

// diffLineLimit bounds the lines one diff draws.
const diffLineLimit = 400

// foldKey names the fold of a diff that has no row of its own: the n-th
// diff read from the input of tool row id.
func foldKey(id string, n int) string { return id + "\x00" + strconv.Itoa(n) }

// foldRow is the row a fold key belongs to.
func foldRow(key string) string {
	id, _, _ := strings.Cut(key, "\x00")
	return id
}

// renderDiff draws a diff row; a shortened one is read whole once it is open.
func renderDiff(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, openByDefault bool, cb Callbacks) {
	d := s.derive(it)
	if len(d.files) == 0 {
		return
	}
	renderFileDiff(c, s, it.ItemID, &d.files[0], openByDefault, cb.Palette, func() {
		loadWhole(c, s, it, cb)
	})
}

// renderFileDiff draws a file's change as a card: its path and counts,
// and under them, once open, its lines. tail adds to the open card.
func renderFileDiff(c *ui.Context, s *SessionState, key string, f *fileDiff, openByDefault bool, p theme.Palette, tail func()) {
	open := s.open(key, openByDefault)
	ui.Column(c).FillWidth().Radius(theme.RadiusMD).Background(p.BgSurface).Border(1, p.BorderSubtle).Clip().Children(func() {
		hdr := ui.ButtonBase(c).FillWidth().MinHeight(30).PaddingX(10).Justify(ui.Start).
			Label("Changes to " + f.path).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
		if hdr.Hovered() || hdr.Focused() {
			hdr.Background(p.FillTertiary)
		}
		hdr.Children(func() {
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Icon(c, icons.File).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, f.path).Font("monospace").FontSize(theme.FontSM).TextColor(p.TextSecondary).
					SingleLine().TruncateStart().Grow(1).MinWidth(0)
				diffStat(c, []fileDiff{*f}, p)
				chevron(c, open, p)
			})
		})
		if hdr.Clicked() {
			s.toggle(key, openByDefault)
		}
		if !open {
			return
		}
		theme.HDivider(c, p.BorderSubtle)
		ui.Scroll(c).FillWidth().MaxHeight(380).Background(p.BgPanel).Children(func() {
			ui.Column(c).FillWidth().PaddingY(4).Children(func() {
				diffLines(c, f, p)
			})
		})
		if tail != nil {
			tail()
		}
	})
}

func diffLines(c *ui.Context, f *fileDiff, p theme.Palette) {
	shown, total := 0, 0
	for _, h := range f.hunks {
		total += len(h.Lines)
	}
	for hi, h := range f.hunks {
		switch {
		case !f.excerpt:
			ui.Text(c, fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldLines, h.NewStart, h.NewLines)).
				Font("monospace").FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Padding(3, 10)
		case hi > 0:
			ui.Box(c).FillWidth().Height(1).MarginY(4).Background(p.BorderSubtle)
		}
		for _, line := range h.Lines {
			if shown == diffLineLimit {
				ui.Text(c, fmt.Sprintf("… %d more lines", total-shown)).FontSize(theme.FontXS+0.5).
					TextColor(p.TextMuted).SingleLine().Padding(4, 10)
				return
			}
			diffLine(c, line, p)
			shown++
		}
	}
}

func diffLine(c *ui.Context, line linediff.Line, p theme.Palette) {
	fill, ink, markInk := ui.Transparent, p.TextSecondary, p.TextMuted
	switch line.Op {
	case linediff.Add:
		fill, ink, markInk = p.SuccessSoft, p.TextPrimary, p.Success
	case linediff.Del:
		fill, ink, markInk = p.DangerSoft, p.TextPrimary, p.Danger
	}
	ui.RichText(c,
		ui.Span{Text: string(rune(line.Op)) + " ", Color: markInk},
		ui.Span{Text: line.Text, Color: ink},
	).Font("monospace").FontSize(theme.FontSM).LineHeight(1.5).TabSize(4).
		FillWidth().PaddingX(10).Background(fill).PreserveSpaces()
}
