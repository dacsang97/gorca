package chatpane

import (
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/linediff"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A paired host can use the opposite path separator from the renderer.
func botDiffPath(path string) (name, dir string) {
	at := strings.LastIndexAny(path, `/\`) + 1
	return path[at:], path[:at]
}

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

// renderDiff shows a diff row; a shortened one is read whole once it is open.
func (r item) renderDiff(openByDefault bool) {
	file := ui.NewMemo(func() *fileDiff {
		if files := r.s.derive(r.it.Get()).files; len(files) > 0 {
			return &files[0]
		}
		return nil
	})
	ui.Show(func() bool { return file.Get() != nil }, func() {
		// A diff on its way out still shows its last lines.
		last := &fileDiff{}
		r.renderFileDiff(r.id, func() *fileDiff {
			if f := file.Get(); f != nil {
				last = f
			}
			return last
		}, openByDefault, r.renderRest)
	})
}

// renderFileDiff shows a file's change as a card: its path and counts,
// and under them, once open, its lines. tail adds to the open card.
func (v *view) renderFileDiff(key string, file func() *fileDiff, openByDefault bool, tail func()) {
	s, p := v.s, v.p
	open := follow(s, func() bool { return s.open(key, openByDefault) })
	path := func() string { return file().path }
	bot := func() bool { return v.bot.Get() != "" }
	ui.Column().Style(style.Width(style.Fill), style.Radius(theme.RadiusMD), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Overflow(style.Clip),
		style.When(bot, style.Background(p.ChatCanvas), style.BorderColor(p.TextPrimary.Alpha(.07)))).Children(func() {
		lit := style.Background(p.FillTertiary)
		ui.ButtonBase().Style(style.Width(style.Fill), style.MinHeight(30), style.Padding(0, 10, 0, 10), style.Justify(style.Start), style.Cursor(style.CursorPointer), style.Hover(lit), style.Focused(lit), theme.ButtonTransition).
			Style(style.When(bot, style.MinHeight(36))).Label(func() string { return "Changes to " + path() }).
			Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
					ui.Icon(icons.File).Style(style.Width(13), style.Height(13), style.TextColor(p.TextMuted), style.NoShrink(true))
					ui.DynamicOn(bot, func(compact bool) {
						if !compact {
							ui.Text(path).Style(style.Font("monospace"), style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary), style.SingleLine(true), style.Grow(1), style.MinWidth(0)).TruncateStart()
							return
						}
						ui.Text(func() string { name, _ := botDiffPath(path()); return name }).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary), style.SingleLine(true), style.MinWidth(0), style.Ellipsis("…")).Tooltip(path)
						ui.Text(func() string { _, dir := botDiffPath(path()); return dir }).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.SingleLine(true), style.MinWidth(0), style.Grow(1), style.Ellipsis("…"))
					})
					diffStat(func() []*fileDiff { return []*fileDiff{file()} }, p)
					chevron(open, p)
				})
			}).
			OnClick(func() { s.toggle(key, openByDefault) })
		ui.Show(open, func() {
			theme.HDivider(p.BorderSubtle)
			ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(380), style.Background(p.BgPanel)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(4, 0, 4, 0)).Children(func() {
					ui.DynamicOn(file, func(f *fileDiff) { diffLines(f, p) })
				})
			})
			if tail != nil {
				tail()
			}
		})
	})
}

func diffLines(f *fileDiff, p theme.Palette) {
	shown, total := 0, 0
	for _, h := range f.hunks {
		total += len(h.Lines)
	}
	for hi, h := range f.hunks {
		switch {
		case !f.excerpt:
			ui.Textf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldLines, h.NewStart, h.NewLines).
				Style(style.Font("monospace"), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.SingleLine(true), style.Padding(3, 10))
		case hi > 0:
			ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Margin(4, 0, 4, 0), style.Background(p.BorderSubtle))
		}
		for _, line := range h.Lines {
			if shown == diffLineLimit {
				ui.Textf("… %d more lines", total-shown).Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextMuted), style.SingleLine(true), style.Padding(4, 10))
				return
			}
			diffLine(line, p)
			shown++
		}
	}
}

func diffLine(line linediff.Line, p theme.Palette) {
	fill, ink, markInk := style.Transparent, p.TextSecondary, p.TextMuted
	switch line.Op {
	case linediff.Add:
		fill, ink, markInk = p.SuccessSoft, p.TextPrimary, p.Success
	case linediff.Del:
		fill, ink, markInk = p.DangerSoft, p.TextPrimary, p.Danger
	}
	ui.RichText(func() {
		ui.Text(string(rune(line.Op)) + " ").Style(style.TextColor(markInk))
		ui.Text(line.Text).Style(style.TextColor(ink))
	}).Style(style.Font("monospace"), style.FontSize(theme.FontSM), style.LineHeight(1.5), style.TabSize(4), style.Width(style.Fill), style.Padding(0, 10, 0, 10), style.Background(fill)).PreserveSpaces()
}
