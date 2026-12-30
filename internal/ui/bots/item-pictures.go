package bots

import (
	"bytes"
	"fmt"
	"image"
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp"
)

// Keep host reads and image decoding off the UI thread and bounded even for long histories.
var itemPictureReads = make(chan struct{}, 3)

func (v *view) itemPicture(machine, file string, side int, fit ui.Fit) {
	c, read := ui.Current(), v.cb.ReadItemPicture
	pic := ui.NewSignal[*ui.Bitmap](nil)
	failed := ui.NewSignal(false)
	gone := make(chan struct{})
	ui.OnCleanup(func() { close(gone) })
	go func() {
		select {
		case <-gone:
			return
		case itemPictureReads <- struct{}{}:
		}
		defer func() { <-itemPictureReads }()
		data, err := read(machine, file)
		var bitmap *ui.Bitmap
		if err == nil {
			cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
			if err == nil && cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= 100_000_000/cfg.Height {
				bitmap, _ = ui.DecodeBitmapScaled(data, side)
			}
		}
		c.Post(func() {
			select {
			case <-gone:
				return
			default:
			}
			if bitmap == nil {
				failed.Set(true)
			} else {
				pic.Set(bitmap)
			}
		})
	}()
	ui.DynamicOn(pic.Get, func(b *ui.Bitmap) {
		if b != nil {
			ui.Image(b).Fit(fit).Style(fill, style.Height(style.Fill))
			return
		}
		ui.Show(failed.Get, func() { ui.Text("Preview unavailable").Style(v.small(v.p.TextMuted)) }, func() { uikit.Spinner(16, v.p.TextMuted) })
	})
}

func (v *view) itemPictures(paths []string) {
	if len(paths) == 0 {
		return
	}
	if v.cb.ReadItemPicture == nil {
		v.renderTimelineCommentFiles(paths)
		return
	}
	p := v.p
	machine := ui.Untrack(v.bot).MachineID
	expanded := ui.NewSignal(false)
	selected := ui.NewSignal("")
	open := ui.NewSignal(false)
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		file := selected.Peek()
		backdrop.Style(style.Padding(theme.Space6), style.Background(p.BgMask))
		panel.Label("Image: "+filepath.Base(file)).Style(fill, style.Height(style.Fill), style.Direction(style.Vertical), style.Background(p.BgElevated), style.Radius(theme.RadiusLG), style.Padding(12))
		ui.Row().Style(fill, style.Align(style.Center)).Children(func() {
			ui.Text(filepath.Base(file)).Style(grow, oneLine, style.TextColor(p.TextPrimary))
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Close", BoxSize: 26, GlyphSize: 14}).OnClick(func() { open.Set(false) })
		})
		ui.Column().Style(fill, grow, centered, style.Cursor(style.CursorZoomOut)).OnClick(func() { open.Set(false) }).Children(func() { v.itemPicture(machine, file, 4096, ui.ScaleDown) })
	})
	size := float32(80)
	if len(paths) == 1 {
		size = 180
	} else if len(paths) == 2 {
		size = 120
	}
	ui.Row().Style(fill, style.Wrap(true), style.Gap(6)).Children(func() {
		for i, file := range paths {
			if i == 5 && len(paths) > 6 {
				ui.Show(func() bool { return !expanded.Get() }, func() {
					ui.ButtonBase().Label("Show all images").Style(square(size), centered, style.Background(p.FillTertiary), style.Radius(theme.RadiusMD)).OnClick(func() { expanded.Set(true) }).Children(func() { ui.Text(fmt.Sprintf("+%d", len(paths)-i)).Style(style.TextColor(p.TextPrimary)) })
				})
			}
			tile := func() {
				name := filepath.Base(strings.ReplaceAll(file, `\`, "/"))
				switch strings.ToLower(filepath.Ext(name)) {
				case ".png", ".jpg", ".jpeg", ".gif", ".webp":
				default:
					v.renderTimelineCommentFiles([]string{file})
					return
				}
				ui.Column().Style(style.Width(size), style.Gap(3)).Children(func() {
					ui.ButtonBase().Label("View image: "+name).Tooltip(name).Style(square(size), centered, style.Overflow(style.Clip), style.Radius(theme.RadiusMD), style.Background(p.FillTertiary), style.Cursor(style.CursorZoomIn)).OnClick(func() { selected.Set(file); open.Set(true) }).Children(func() {
						fit := ui.Cover
						if len(paths) == 1 {
							fit = ui.ScaleDown
						}
						v.itemPicture(machine, file, 384, fit)
					})
					if len(paths) <= 2 {
						ui.Text(name).Style(fill, oneLine, style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
					}
				})
			}
			if i >= 5 && len(paths) > 6 {
				ui.Show(expanded.Get, tile)
			} else {
				tile()
			}
		}
	})
}
