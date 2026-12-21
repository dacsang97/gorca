package chatpane

import (
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type promptOutline struct {
	open, focus bool
	key         ui.Key
	query       string
	index       int
	list        ui.ListState
}

func (s *SessionState) closeOutline() {
	s.outline.open = false
	s.FocusComposer()
}

func (s *SessionState) renderOutline(c *ui.Context, cb Callbacks) {
	o, p := &s.outline, cb.Palette
	if !o.open {
		if len(s.tl.prompts) > 1 {
			ui.Row(c.Key("prompt-toggle")).Absolute().Right(theme.Space1).Top(theme.Space2).Children(func() {
				b := uikit.ActionIcon(c, icons.ListFilter, p, uikit.ActionIconProps{Title: "Find prompts", Tooltip: "Find prompts", BoxSize: theme.ControlXS, GlyphSize: 14}).Radius(theme.RadiusPill).Background(p.BgElevated)
				if b.Clicked() {
					o.open, o.focus = true, true
				}
			})
		}
		return
	}
	ui.Column(c.Key("outline")).Absolute().Top(theme.Space2).Right(theme.Space3).Left(theme.Space3).AlignItems(ui.End).PassThrough().Children(func() {
		card := ui.Column(c).FillWidth().MaxWidth(380).Padding(theme.Space2).Gap(theme.Space1).Radius(theme.RadiusLG).Background(p.BgElevated).Border(1, p.BorderSubtle)
		p.Elevate(card, theme.ElevationCard)
		card.Children(func() {
			key := o.key
			o.key = 0
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.Space1).Children(func() {
				field := uikit.Input(c, &o.query, p, uikit.InputProps{Prefix: icons.Search, Label: "Search prompts", Placeholder: "Search prompts", Clearable: true, Grow: true})
				if o.focus {
					field.Focus()
					o.focus = false
				}
				field.OnTextKey(func(k ui.TextKey) bool {
					if k.Mods == 0 && (k.Key == ui.KeyUp || k.Key == ui.KeyDown || k.Key == ui.KeyEnter) {
						o.key = k.Key
						return true
					}
					return false
				})
				if field.Changed() {
					o.index = 0
					o.list.ScrollTo(0, ui.Start)
				}
				if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{Title: "Close prompt list"}).Clicked() {
					s.closeOutline()
				}
			})
			q := strings.ToLower(strings.TrimSpace(o.query))
			matches := s.tl.prompts
			if q != "" {
				matches = nil
				for _, i := range s.tl.prompts {
					_, words := splitReply(s.tl.rows[i].Body.MessageText())
					if strings.Contains(strings.ToLower(words), q) {
						matches = append(matches, i)
					}
				}
			}
			if len(matches) == 0 {
				ui.Text(c, "No matching prompts").Padding(theme.Space2).FontSize(theme.FontSM).TextColor(p.TextMuted)
			} else {
				o.index = min(o.index, len(matches)-1)
				jump := func(i int) { s.list.ScrollTo(i, ui.Start); s.closeOutline() }
				switch key {
				case ui.KeyUp:
					o.index = max(0, o.index-1)
				case ui.KeyDown:
					o.index = min(len(matches)-1, o.index+1)
				case ui.KeyEnter:
					jump(matches[o.index])
				}
				if key == ui.KeyUp || key == ui.KeyDown {
					o.list.ScrollIntoView(o.index)
				}
				o.list.Key = func(i int) any { return s.tl.rows[matches[i]].ItemID }
				ui.List(c, &o.list, len(matches), func(idx int) {
					i := matches[idx]
					it := s.tl.rows[i]
					label := messageLine(&it.Body)
					if q != "" && !strings.Contains(strings.ToLower(label), q) {
						_, words := splitReply(it.Body.MessageText())
						label = strings.Join(strings.Fields(words), " ")
					}
					row := ui.ButtonBase(c).FillWidth().Height(theme.ControlMD).PaddingX(theme.Space2).Gap(theme.Space2).Radius(theme.RadiusSM).Justify(ui.Start).Cursor(ui.CursorPointer).Label("Jump to " + label).Tooltip(label)
					if idx == o.index {
						row.Background(p.BgActive)
					} else if row.Hovered() || row.Focused() {
						row.Background(p.FillTertiary)
					}
					row.Children(func() {
						ui.Icon(c, icons.MessageSquare).Size(rowGlyph, rowGlyph).Shrink(0).TextColor(p.TextMuted)
						ui.Text(c, label).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TextColor(p.TextPrimary).FontSize(theme.FontBase)
						if it.ObservedAt > 0 {
							ui.Text(c, messageTime(time.UnixMilli(it.ObservedAt).In(c.Now().Location()), c.Now())).FontSize(theme.FontXS).TextColor(p.TextMuted).Shrink(0)
						}
					})
					if row.Clicked() {
						jump(i)
					}
				}).FillWidth().Height(min(float32(min(6, len(matches)))*theme.ControlMD, max(theme.ControlMD, s.bounds.H/3)))
			}
			ui.Row(c).FillWidth().PaddingX(theme.Space2).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("%d of %d prompts", len(matches), len(s.tl.prompts))).FontSize(theme.FontXS).TextColor(p.TextMuted).Grow(1)
				if s.f.hasOlder && cb.OnLoadOlder != nil && s.f.reachable {
					label := "Load earlier"
					if s.f.loadingOlder {
						label = "Loading…"
					} else if s.f.olderErr != "" {
						label = "Retry"
					}
					if uikit.Button(c, label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: s.f.loadingOlder}).Clicked() {
						s.loadOlder(cb)
					}
				}
			})
		})
	})
}
