package chatpane

import (
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderPicker is the end of the composer's bar of choices, beside Send:
// the agent, model and effort the next message runs on, which open the
// picker that changes them.
func (v *view) renderPicker() {
	s := v.s
	ui.Show(follow(s, func() bool { return s.f.options != nil }), func() {
		pk := &s.picker
		chosen := follow(s, s.choice)
		tip := follow(s, func() string {
			ch := s.choice()
			tip := ch.model
			// An agent that names no model shows under its own name alone.
			if name := s.agentLabel(ch.agent); name != ch.model {
				tip += " · " + name
			}
			if ch.effort != "" {
				tip += " · " + ch.effort
			}
			if s.f.staged != nil {
				tip += "\n" + switchNotice(s.stagedName())
			}
			return tip
		})
		// A long name gives way before Send leaves the bar.
		glyph := func() choiceGlyph {
			svg, colored := icons.AgentSpec(chosen.Get().agent)
			return choiceGlyph{svg, colored}
		}
		if v.cb.bareModel {
			glyph = nil
		}
		trigger := v.barChoice(ui.ButtonBase(), choice{
			glyph: glyph,
			text:  func() string { return chosen.Get().model },
			detail: func() string {
				if ch := chosen.Get(); ch.fast {
					return strings.TrimSpace(ch.effort + " Fast")
				}
				return chosen.Get().effort
			},
			label:   func() string { return "Model: " + chosen.Get().model },
			tooltip: tip.Get,
			opens:   true,
			active:  pk.open.Get,
			// An agent that cannot run is a reason to pick another: the picker
			// opens whenever the host can hear of the pick.
			disabled: rx.Not(follow(s, func() bool { return s.f.reachable }).Get),
		}).Style(style.MaxWidth(pickerTriggerW), style.Shrink(1), style.MinWidth(0)).
			OnClick(func() {
				if pk.open.Peek() {
					pk.open.Set(false)
				} else {
					s.openPicker()
				}
			})
		trigger.OnKey(func(ev ui.KeyEvent) bool {
			if ev.Mods != 0 || ev.Key != ui.KeyDown || pk.open.Peek() {
				return false
			}
			s.openPicker()
			return true
		})
		size := v.root.Size()
		ui.PopoverBase(trigger, pk.open, func(panel ui.Element) {
			uikit.StyleMenuPopup(panel, pickerWidth, v.p)
			panel.Style(style.Padding(0), style.Overflow(style.Clip), style.Width(func() float32 {
				// The panel ends at its trigger: in a narrow pane it is as wide
				// as the pane leaves it on the other side.
				size.Get()
				pane, at := v.root.LayoutBounds(), trigger.LayoutBounds()
				if pane.W <= 0 || at.W <= 0 {
					return pickerWidth
				}
				return min(pickerWidth, at.X+at.W-pane.X-pickerEdge)
			}))
			v.renderPickerPanel()
		}, ui.Placement{Side: ui.SideTop, Align: style.End, Offset: 4})
	})
}

// pickerPanel is the open picker: what its parts share.
type pickerPanel struct {
	*view
	search *ui.TextInputElement
	// tiles are the buttons of the rail, by agent.
	tiles map[string]ui.Element

	agents    *ui.Memo[[]orcarpc.RegisteredAgent]
	browsed   *ui.Memo[string]
	searching *ui.Memo[bool]
	found     *ui.Memo[pickerFind]
	// on is the row the cursor is on, among those there are.
	on *ui.Memo[int]
}

// pickerFind is what the picker lists. note says why the list is missing or
// may be incomplete, and busy that the host is still listing.
type pickerFind struct {
	rows []pickerRow
	// matched are the agents a search found something of.
	matched map[string]bool
	note    string
	busy    bool
}

// renderPickerPanel fills the picker: the search field over the rail of
// agents and the list, then the footer and what the pick comes to.
func (v *view) renderPickerPanel() {
	s, p, cb := v.s, v.p, v.cb
	pk := &s.picker
	b := &pickerPanel{view: v, tiles: make(map[string]ui.Element)}
	b.agents = rx.DeriveDeep(func() []orcarpc.RegisteredAgent {
		agents, _ := s.railAgents(cb)
		return slices.Clone(agents)
	}, &s.shown)
	switches := follow(s, func() bool { _, switches := s.railAgents(cb); return switches })
	b.browsed = follow(s, func() string {
		if at := pk.browse.Get(); findAgent(b.agents.Get(), at) != nil {
			return at
		}
		return s.f.agentID
	})
	b.searching = ui.NewMemo(func() bool { return strings.TrimSpace(pk.search.Get()) != "" })
	b.found = rx.DeriveDeep(func() pickerFind {
		agents := b.agents.Get()
		if !b.searching.Get() {
			rows, note, busy := s.browseRows(findAgent(agents, b.browsed.Get()), cb)
			return pickerFind{rows: rows, note: note, busy: busy}
		}
		rows, matched := s.searchRows(agents, cb)
		if len(rows) == 0 {
			return pickerFind{matched: matched, note: "No models match your search."}
		}
		return pickerFind{rows: rows, matched: matched}
	}, &s.shown)
	b.on = ui.NewMemo(func() int { return max(0, min(pk.cursor.Get(), len(b.found.Get().rows)-1)) })

	placeholder := func() string {
		if switches.Get() {
			return "Search all models and agents…"
		}
		return "Search models…"
	}
	ui.Column().Style(style.Width(style.Fill)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(pickerSearchH), style.NoShrink(true), style.Padding(0, 1, 0, 1), style.Align(style.Center)).Children(func() {
			b.search = uikit.Input(pk.search, p, uikit.InputProps{Variant: uikit.FieldBorderless, Prefix: icons.Search, Clearable: true, AutoFocus: true})
			b.search.Placeholder(placeholder).Label(placeholder)
			b.search.OnChange(func() { pk.seat.Set(true) }).OnTextKey(b.searchKey)
		})
		theme.HDivider(p.BorderSubtle)
		notice := follow(s, func() bool { return s.f.targetErr != "" || s.f.staged != nil })
		ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Height(pickerBodyH), style.When(notice, style.Height(pickerBodyH-uikit.ModelRowFlushH))).Children(func() {
			if !v.cb.bareModel {
				b.renderRail()
				theme.VDivider(p.BorderSubtle)
			}
			b.renderList()
		})
		theme.HDivider(p.BorderSubtle)
		b.renderFooter()
		ui.Show(notice, b.renderNotice)
	})

	// The agent browsed left the host's list: the list starts over.
	ui.Watch(b.browsed.Get, func(at, _ string) {
		if at != pk.browse.Peek() {
			pk.browse.Set(at)
			pk.seat.Set(true)
		}
	})
	// A list still loading is seated once it came.
	ui.Watch(func() bool { return pk.seat.Get() && (b.searching.Get() || len(b.found.Get().rows) > 0) }, func(due, _ bool) {
		if !due {
			return
		}
		pk.seat.Set(false)
		at := 0
		if !b.searching.Peek() {
			at = max(0, slices.IndexFunc(b.found.Peek().rows, s.checked))
		}
		pk.moveTo(at)
	})
}

// checked reports whether the row is the choice in force.
func (s *SessionState) checked(row pickerRow) bool {
	picked, has := s.pickedModel(row.agent)
	return has && !row.isAgent && picked == row.id
}

// searchKey takes the keys that move through the rows and leaves the field
// those that edit its text.
func (b *pickerPanel) searchKey(k ui.TextKey) bool {
	pk := &b.s.picker
	if k.Key == ui.KeyTab && k.Mods == ui.Shift {
		if tile, ok := b.tiles[ui.Untrack(b.browsed.Get)]; ok {
			tile.Focus()
		}
		return true
	}
	if k.Mods != 0 {
		return false
	}
	rows, at := ui.Untrack(b.found.Get).rows, ui.Untrack(b.on.Get)
	switch k.Key {
	case ui.KeyEnter:
		if at < len(rows) {
			b.s.choose(rows[at], true, b.cb)
		}
		return true
	case ui.KeyUp:
		at--
	case ui.KeyDown:
		at++
	case ui.KeyHome:
		at = 0
	case ui.KeyEnd:
		at = len(rows) - 1
	default:
		return false
	}
	pk.moveTo(max(0, min(at, len(rows)-1)))
	return true
}

// railTile is an agent of the rail.
type railTile struct {
	id, label, tip string
	runs           bool
}

// renderRail makes a tile per agent, the browsed one filled.
func (b *pickerPanel) renderRail() {
	tiles := ui.NewMemoFunc(func() []railTile {
		var out []railTile
		for i := range b.agents.Get() {
			a := &b.agents.Get()[i]
			tile := railTile{id: a.Key(), label: a.Label(), tip: a.Label(), runs: a.Runnable()}
			if !tile.runs {
				tile.tip = unavailableReason(a)
			}
			out = append(out, tile)
		}
		return out
	}, slices.Equal)
	ui.ScrollView().Style(style.Width(pickerRailW), style.Height(style.Fill), style.NoShrink(true)).Scrollbars(false).Children(func() {
		ui.For(tiles, func(t railTile) string { return t.id }, func(t railTile) {
			// A tile sits in a slot as tall as a row, so both columns keep one pitch.
			ui.Row().Style(style.Width(style.Fill), style.Height(uikit.ModelRowFlushH), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() { b.renderTile(t) })
		})
	})
}

func (b *pickerPanel) renderTile(t railTile) {
	p := b.p
	browsed := func() bool { return b.browsed.Get() == t.id }
	missed := func() bool { return b.searching.Get() && !b.found.Get().matched[t.id] }
	lit, clear := style.Background(p.FillTertiary), style.Opacity(0.78)
	rest := float32(1)
	if !t.runs {
		rest = 0.4
	}
	// A click leaves the focus in the search field, which goes on filtering.
	tile := ui.ButtonBase().Style(style.Width(pickerTile), style.Height(pickerTile), style.Radius(theme.RadiusMD), style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
		style.Opacity(rest), style.Hover(lit), style.Focused(lit), style.Checked(style.Background(p.FillSecondary)),
		style.When(missed, style.Opacity(0.25), style.Hover(clear), style.Focused(clear)), theme.ButtonTransition).
		Label(t.label).Tooltip(t.tip).Checked(browsed).TabStop(false).KeepFocus().
		OnClick(func() { b.s.browseTo(t.id) }).
		OnKey(func(ev ui.KeyEvent) bool { return ev.Mods == 0 && b.tileKey(t.id, ev.Key) })
	tile.Children(func() {
		icons.RenderAgent(t.id, 18, p.TextPrimary)
		ui.Show(func() bool { return b.searching.Get() && b.found.Get().matched[t.id] }, func() {
			ui.Box().Style(style.Position(style.Absolute), style.Top(2), style.Right(2), style.Width(4), style.Height(4), style.Radius(theme.RadiusPill), style.Background(p.TextSecondary))
		})
	})
	b.tiles[t.id] = tile
	ui.OnCleanup(func() {
		if b.tiles[t.id] == tile {
			delete(b.tiles, t.id)
		}
	})
}

// tileKey moves from the tile of agent id through the rail, or back to the
// search field.
func (b *pickerPanel) tileKey(id string, key ui.Key) bool {
	agents := ui.Untrack(b.agents.Get)
	at := slices.IndexFunc(agents, func(a orcarpc.RegisteredAgent) bool { return a.Key() == id })
	last := len(agents) - 1
	if at < 0 {
		return false
	}
	switch key {
	case ui.KeyUp:
		at = (at + last) % len(agents)
	case ui.KeyDown:
		at = (at + 1) % len(agents)
	case ui.KeyHome:
		at = 0
	case ui.KeyEnd:
		at = last
	case ui.KeyRight, ui.KeyTab:
		b.search.Focus()
		return true
	default:
		return false
	}
	to := agents[at].Key()
	b.s.browseTo(to)
	if tile, ok := b.tiles[to]; ok {
		tile.Focus()
		tile.ScrollIntoView(ui.ScrollIntoViewOptions{})
	}
	return true
}

// pickerEntry is a line of the list: a provider's heading, or a row.
type pickerEntry struct {
	key, heading  string
	agent, id     string
	isAgent       bool
	label, detail string
}

func entriesOf(rows []pickerRow) []pickerEntry {
	out := make([]pickerEntry, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	add := func(e pickerEntry) {
		// A host may list a model twice.
		for seen[e.key] {
			e.key += "\x00"
		}
		seen[e.key] = true
		out = append(out, e)
	}
	for i, row := range rows {
		if row.group != "" && (i == 0 || rows[i-1].group != row.group) {
			add(pickerEntry{key: "provider:" + row.group, heading: row.group})
		}
		add(pickerEntry{key: row.key(), agent: row.agent, id: row.id, isAgent: row.isAgent, label: row.label, detail: row.detail})
	}
	return out
}

// renderList makes the rows, or says why there are none. Each agent's list,
// and the search's, scrolls on its own.
func (b *pickerPanel) renderList() {
	s, p := b.s, b.p
	pk := &s.picker
	status := func() {
		ui.Show(func() bool { return b.found.Get().busy }, func() { uikit.Spinner(12, p.TextMuted) })
		ui.Text(func() string { return b.found.Get().note }).Style(style.FontSize(theme.FontBase), style.LineHeight(1.5), style.TextColor(p.TextMuted), style.TextAlign(style.Center), style.Shrink(1), style.MinWidth(0))
	}
	type shown struct {
		empty, searching bool
		agent            string
	}
	ui.DynamicOn(func() shown {
		now := shown{empty: len(b.found.Get().rows) == 0, searching: b.searching.Get()}
		if !now.searching {
			now.agent = b.browsed.Get()
		}
		return now
	}, func(now shown) {
		if now.empty {
			ui.Row().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Height(style.Fill), style.Padding(0, theme.Space3, 0, theme.Space3), style.Gap(theme.Space2), style.Justify(style.Center), style.Align(style.Center)).Children(status)
			return
		}
		entries := ui.NewMemoFunc(func() []pickerEntry { return entriesOf(b.found.Get().rows) }, slices.Equal)
		// at is the entry the cursor is on, without the headings.
		at := ui.NewMemo(func() string {
			row := b.on.Get()
			for _, e := range entries.Get() {
				if e.heading != "" {
					continue
				}
				if row == 0 {
					return e.key
				}
				row--
			}
			return ""
		})
		ui.ScrollView().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Height(style.Fill)).Children(func() {
			ui.For(entries, func(e pickerEntry) string { return e.key }, func(e pickerEntry) {
				if e.heading != "" {
					uikit.ProviderHeading(e.heading, p)
					return
				}
				highlighted := func() bool { return at.Get() == e.key }
				props := uikit.ModelRowProps{
					Label: e.label, Detail: rx.Const(e.detail), Highlighted: highlighted, Flush: true,
					Checked: follow(s, func() bool { return s.checked(pickerRow{agent: e.agent, id: e.id, isAgent: e.isAgent}) }).Get,
				}
				if now.searching {
					props.Lead = func() { icons.RenderAgent(e.agent, 14, p.TextSecondary) }
				}
				// The focus stays in the search field, as the keys that move through the rows do.
				row := uikit.ModelRow(p, props).TabStop(false).KeepFocus().OnClick(func() {
					rows := ui.Untrack(b.found.Get).rows
					to := slices.IndexFunc(rows, func(row pickerRow) bool { return row.key() == strings.TrimRight(e.key, "\x00") })
					if to >= 0 {
						pk.reveal = false
						pk.cursor.Set(to)
						s.choose(rows[to], false, b.cb)
					}
				})
				ui.Watch(func() int {
					if !highlighted() {
						return 0
					}
					return pk.moves.Get()
				}, func(moves, _ int) {
					if moves > 0 && pk.reveal {
						row.ScrollIntoView(ui.ScrollIntoViewOptions{})
					}
				})
			})
			ui.Show(func() bool { return b.found.Get().note != "" }, func() {
				ui.Row().Style(style.Width(style.Fill), style.Padding(theme.Space2, 10), style.Gap(theme.Space2)).Children(status)
			})
		})
	})
}

// renderFooter shows the effort level and its slider, and Fast where the
// model offers it.
func (b *pickerPanel) renderFooter() {
	s, p := b.s, b.p
	ft := rx.DeriveDeep(func() footing { return s.footing(b.browsed.Get(), b.found.Get().rows, b.on.Get(), b.cb) }, &s.shown)
	levels := func() []orcarpc.ChatEffort {
		if m := ft.Get().model; m != nil {
			return m.Efforts
		}
		return nil
	}
	at := ui.NewMemo(func() int { return effortIndex(levels(), ft.Get().effort) })
	ui.Row().Style(style.Width(style.Fill), style.Height(pickerFooterH), style.NoShrink(true), style.Padding(0, 6, 0, 10), style.Gap(10), style.Align(style.Center)).Children(func() {
		ui.Text(func() string {
			all, at := levels(), at.Get()
			switch {
			case at >= 0 && at < len(all):
				return effortName(all[at])
			case len(all) > 0:
				// The agent decides until a level is picked.
				return "Default"
			}
			return "—"
		}).Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextMuted), style.When(func() bool { return at.Get() >= 0 }, style.TextColor(p.TextPrimary)),
			style.SingleLine(true), style.Width(pickerLevelW), style.NoShrink(true), style.Ellipsis("…"))
		uikit.StopSlider(p, uikit.StopSliderProps{
			Label: "Effort", Stops: func() int { return len(levels()) }, At: at.Get,
			Name: func(stop int) string {
				if all := levels(); stop >= 0 && stop < len(all) {
					return effortName(all[stop])
				}
				return ""
			},
			OnMove: func(stop int) {
				if all := ui.Untrack(levels); stop >= 0 && stop < len(all) {
					s.setFooting(ui.Untrack(ft.Get), "effort", all[stop].Value, b.cb)
				}
			},
		})
		fast := func() bool { return ft.Get().fast }
		ui.Show(func() bool { return ft.Get().offersFast }, func() {
			uikit.Button("Fast", p, uikit.ButtonProps{
				Variant: uikit.BtnGhost,
				Size:    theme.SizeSM,
				Icon:    icons.ChatFast,
				Active:  fast,
				Tooltip: "Fast mode: quicker replies",
			}).Checked(fast).Style(style.NoShrink(true)).OnClick(func() {
				now := ui.Untrack(ft.Get)
				s.setFooting(now, "fastMode", strconv.FormatBool(!now.fast), b.cb)
			})
		}, func() {
			// The slider keeps clear of the panel's edge as it does of Fast.
			ui.Box().Style(style.Width(theme.Space1), style.NoShrink(true))
		})
	})
}

// renderNotice is the line under the footer: the switch the next message
// makes, with the way out of it, or why the host refused the last pick.
func (b *pickerPanel) renderNotice() {
	s, p := b.s, b.p
	theme.HDivider(p.BorderSubtle)
	refusal := follow(s, func() string { return s.f.targetErr })
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(pickerNoticeH), style.NoShrink(true), style.Padding(5, 6, 5, 10), style.Gap(theme.Space2), style.Align(style.Center)).Children(func() {
		words := style.Of(style.FontSize(theme.FontSM), style.LineHeight(1.4), style.Grow(1), style.MinWidth(0))
		ui.Show(func() bool { return refusal.Get() != "" }, func() {
			ui.Text(refusal).Style(words, style.TextColor(p.Danger)).Selectable()
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 18, GlyphSize: 11, Title: "Dismiss message"}).OnClick(s.clearTargetErr)
		}, func() {
			ui.Text(follow(s, func() string {
				if s.f.staged == nil {
					return ""
				}
				return switchNotice(s.stagedName())
			})).Style(words, style.TextColor(p.TextMuted))
			uikit.Button("Cancel", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).OnClick(func() { s.pickTarget(nil, b.cb) })
		})
	})
}
