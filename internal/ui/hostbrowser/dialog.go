package hostbrowser

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const listHeight = 270

// Render makes the dialog. Call it once, after the dialogs it opens over.
func (b *Browser) Render(p theme.Palette) {
	uikit.Modal(b.open, p, uikit.ModalProps{
		Title:        "Browse host filesystem",
		SubtitleFunc: func() string { b.rev.Track(); return "Open a folder on " + b.req.Host + " and select it." },
		Width:        520,
		OkText:       "Select folder",
		OkDisabled:   func() bool { return b.chosen() == "" },
		OnOk:         b.pick,
		OnClose: func() {
			b.gen++
			if b.req.OnClose != nil {
				b.req.OnClose()
			}
		},
	}, func() { b.content(p) })
}

func (b *Browser) content(p theme.Palette) {
	rows := ui.NewMemoFunc(b.rows, slices.Equal)
	problem := func() string { b.rev.Track(); return b.problem }
	loading := func() bool { b.rev.Track(); return b.loading }
	var (
		field *ui.TextInputElement
		list  *ui.ListElement[Folder, string]
	)
	open := func(path string) {
		b.navigate(path)
		field.Focus()
	}
	b.breadcrumbs(p, loading, open)

	field = uikit.Input(b.query, p, uikit.InputProps{
		Label: "Filter or path", Placeholder: "Type to filter or enter a path…", Prefix: icons.Search, AutoFocus: true,
		Invalid: func() bool { return problem() != "" },
	})
	field.OnChange(b.edited)
	move := func(by int) {
		n := len(ui.Untrack(rows.Get))
		if n == 0 {
			return
		}
		to := max(0, min(n-1, b.cursor.Peek()+by))
		b.cursor.Set(to)
		if list != nil {
			list.ScrollTo(to, 0)
		}
	}
	field.OnTextKey(func(k ui.TextKey) bool {
		if k.Key == ui.KeyEnter && k.Mods == ui.Cmd {
			b.pick()
			return true
		}
		if k.Mods != 0 {
			return false
		}
		switch k.Key {
		case ui.KeyUp:
			move(-1)
		case ui.KeyDown:
			move(1)
		case ui.KeyEnter:
			b.enter()
		case ui.KeyEscape:
			if k.Text() == "" {
				return false // closes the dialog
			}
			k.SetText("")
			b.edited()
		case ui.KeyBackspace:
			if k.Text() != "" {
				return false
			}
			b.up()
		default:
			return false
		}
		return true
	})
	ui.Show(func() bool { return problem() != "" }, func() {
		ui.Text(problem).Style(s.FontSize(theme.FontSM), s.TextColor(p.Danger), s.Pretty(true))
	})

	ui.Column().Style(s.Width(s.Fill), s.Height(listHeight), s.Radius(theme.RadiusMD), s.BorderWidth(1), s.BorderColor(p.BorderSubtle), s.Background(p.BgSurface), s.Overflow(s.Clip)).Children(func() {
		ui.Show(func() bool { return len(rows.Get()) > 0 }, func() {
			list = ui.List(rows, func(f Folder) string { return f.Path }, func(f Folder, _ ui.ListRow) {
				at := func() bool {
					rows, i := rows.Get(), b.cursor.Get()
					return i >= 0 && i < len(rows) && rows[i].Path == f.Path
				}
				folderRow(f, at, p).OnClick(func() { open(f.Path) })
			}).RowHeight(theme.ControlMD)
			list.Style(s.Width(s.Fill), s.Height(s.Fill))
			ui.OnCleanup(func() { list = nil })
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(10), s.Padding(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Show(loading, func() { uikit.Spinner(16, p.TextMuted) })
				ui.Text(func() string { return b.emptyText() }).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.Pretty(true))
				ui.Show(func() bool { return problem() != "" && b.shown().Path == "" && b.query.Get() == "" }, func() {
					uikit.Button("Try again", p, uikit.ButtonProps{Size: theme.SizeSM}).OnClick(b.start)
				})
			})
		})
	})
	ui.Text(b.footnote).Style(s.Width(s.Fill), s.FontSize(theme.FontXS), s.TextColor(p.TextMuted), s.Pretty(true))
}

func (b *Browser) emptyText() string {
	b.rev.Track()
	switch {
	case b.loading:
		return "Reading folders…"
	case b.problem != "":
		return "No folder to show."
	case len(b.shown().Folders) > 0:
		return "No folders match."
	}
	return "This folder has no folders in it."
}

func (b *Browser) footnote() string {
	at := b.shown()
	switch {
	case at.Path == "":
		return ""
	case listsDrives(at):
		return "Open a drive to select a folder."
	case at.Truncated:
		return "Opens as a project on this host · " + at.Path + " · Not every folder is listed; type a path to open one."
	}
	return "Opens as a project on this host · " + at.Path
}

func (b *Browser) breadcrumbs(p theme.Palette, loading func() bool, open func(string)) {
	path := func() string { return b.shown().Path }
	icon := uikit.ActionIconProps{BoxSize: 24, GlyphSize: 14}
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(24), s.Gap(4), s.Align(s.Center)).Children(func() {
		up, home := icon, icon
		up.Title, up.Disabled = "Parent folder", func() bool { at := path(); return at == "" || at == "/" }
		uikit.ActionIcon(icons.ArrowUp, p, up).OnClick(func() { open(parent(ui.Untrack(path))) })
		home.Title = "Home folder"
		uikit.ActionIcon(icons.House, p, home).OnClick(func() { open("") })
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Wrap(true), s.Align(s.Center)).Children(func() {
			ui.For(func() []crumb { return crumbs(path()) }, func(c crumb) string { return c.Path }, func(c crumb) {
				ui.Row().Style(s.Align(s.Center)).Children(func() {
					last := func() bool { return path() == c.Path }
					ui.ButtonBase().Label("Open "+c.Path).Style(s.Padding(2, 5), s.Radius(theme.RadiusSM), s.Cursor(s.CursorPointer), theme.ButtonTransition,
						s.Hover(s.Background(p.BgHover)), s.Focused(s.Background(p.BgHover))).Children(func() {
						ui.Text(c.Name).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.When(last, s.TextColor(p.TextPrimary)))
					}).OnClick(func() { open(c.Path) })
					ui.Show(func() bool { return !last() }, func() {
						ui.Icon(icons.ChevronRight).Style(s.Width(11), s.Height(11), s.TextColor(p.TextMuted), s.NoShrink(true))
					})
				})
			})
		})
		ui.Show(loading, func() { uikit.Spinner(13, p.TextMuted) })
	})
}

func folderRow(f Folder, at func() bool, p theme.Palette) ui.Element {
	return ui.ButtonBase().Label("Open folder "+f.Name).Style(s.Width(s.Fill), s.Height(s.Fill), s.PaddingX(10), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(p.FillTertiary)), s.When(at, s.Background(p.BgHover))).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Icon(icons.Folder).Style(s.Width(14), s.Height(14), s.TextColor(p.TextMuted), s.NoShrink(true))
			ui.Text(f.Name).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			if f.Repo {
				uikit.Tag("Git", p, uikit.TagProps{})
			}
			ui.Icon(icons.ChevronRight).Style(s.Width(13), s.Height(13), s.TextColor(p.TextMuted), s.NoShrink(true))
		})
	})
}
