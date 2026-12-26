package uikit

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/text/unicode/norm"
)

// MentionCandidate is one row of the @ picker.
type MentionCandidate struct {
	ID, Name string
	// Detail tells rows apart, or says why one cannot be picked.
	Detail   string
	Disabled bool
	Face     func(size float32)
}

// MentionSource is what an @ picker reads from and writes to its message field.
type MentionSource struct {
	Candidates func() []MentionCandidate
	Text       func() string
	// Selection is in runes, as Replace's offsets are.
	Selection func() (start, end int)
	Composing func() bool
	Replace   func(start, end int, s string)
	// Picked hears a pick after it was written: where its "@" is, in runes. It may be nil.
	Picked func(start int, c MentionCandidate)
	// Done says the mention from the "@" at start to the caret is a pick already made, so the
	// list stays down and Enter sends. It may be nil.
	Done func(start, caret int) bool
	// Typed says a name typed in full counts as picked here. It may be nil.
	Typed func() bool
}

// MentionPicker completes "@Name" in a message field. Its owner tells it of changes (Refresh),
// offers it each key (Key) and makes its list (Render).
type MentionPicker struct {
	source MentionSource
	menu   *ui.Signal[mentionMenu]
	// dismissed is the "@" Escape closed the list at, -1 for none.
	dismissed, version int
	// focused says the field has the keyboard, set by Follow.
	focused func() bool
}

type mentionMenu struct {
	// start and end are the runes a pick replaces; at is the highlighted row, -1 when none
	// can be picked.
	start, end, at, version int
	items                   []MentionCandidate
}

// NewMentionPicker makes a closed picker.
func NewMentionPicker(source MentionSource) *MentionPicker {
	return &MentionPicker{
		source:    source,
		menu:      ui.NewSignalFunc(mentionMenu{}, func(a, b mentionMenu) bool { return a.version == b.version }),
		dismissed: -1,
	}
}

// Open reports whether the list shows. It is followed as a binding is.
func (m *MentionPicker) Open() bool { return len(m.menu.Get().items) > 0 }

// Close takes the list down until the field next changes.
func (m *MentionPicker) Close() { m.show(mentionMenu{}) }

// Refresh reads the field again: its text and caret decide what the list offers.
func (m *MentionPicker) Refresh() {
	var next mentionMenu
	from, to := m.source.Selection()
	// A field nobody is in offers nothing, however its text changes.
	if from == to && !m.source.Composing() && (m.focused == nil || m.focused()) {
		start, query, ok := mentionQuery(m.source.Text(), to)
		if !ok || start != m.dismissed {
			m.dismissed = -1
		}
		if ok && start != m.dismissed && (m.source.Done == nil || !m.source.Done(start, to)) {
			all := m.source.Candidates()
			items := matchMentions(all, query)
			if m.source.Typed != nil && m.source.Typed() && namesOne(all, query) {
				items = nil
			}
			if len(items) > 0 {
				next = mentionMenu{start: start, end: to, items: items}
				next.at = slices.IndexFunc(items, func(c MentionCandidate) bool { return !c.Disabled })
				if old := m.menu.Peek(); old.at >= 0 && old.at < len(old.items) {
					id := old.items[old.at].ID
					if i := slices.IndexFunc(items, func(c MentionCandidate) bool { return c.ID == id && !c.Disabled }); i >= 0 {
						next.at = i
					}
				}
			}
		}
	}
	m.show(next)
}

// show makes next the list, unless it is the one showing.
func (m *MentionPicker) show(next mentionMenu) {
	old := m.menu.Peek()
	if len(old.items) == 0 && len(next.items) == 0 {
		return
	}
	if old.start == next.start && old.end == next.end && old.at == next.at && slices.EqualFunc(old.items, next.items, func(a, b MentionCandidate) bool {
		return a.ID == b.ID && a.Name == b.Name && a.Detail == b.Detail && a.Disabled == b.Disabled
	}) {
		return
	}
	m.version++
	next.version = m.version
	m.menu.Set(next)
}

// Key takes the keys of an open list: Up and Down move, Enter and Tab pick, Escape closes. It
// reports whether it took the key; a closed list takes none.
func (m *MentionPicker) Key(key ui.Key, mods ui.Modifiers) bool {
	if mods != 0 {
		return false
	}
	switch key {
	case ui.KeyUp, ui.KeyDown, ui.KeyEnter, ui.KeyTab, ui.KeyEscape:
	default:
		return false
	}
	// Read again: the caret may have moved since the list was made.
	m.Refresh()
	menu := m.menu.Peek()
	if len(menu.items) == 0 {
		return false
	}
	switch key {
	case ui.KeyEscape:
		m.dismissed = menu.start
		m.Close()
	case ui.KeyEnter, ui.KeyTab:
		if menu.at < 0 {
			return false
		}
		m.pick(menu, menu.at)
	default:
		if menu.at < 0 {
			return true
		}
		step := 1
		if key == ui.KeyUp {
			step = len(menu.items) - 1
		}
		at := (menu.at + step) % len(menu.items)
		for menu.items[at].Disabled {
			at = (at + step) % len(menu.items)
		}
		menu.at = at
		m.show(menu)
	}
	return true
}

func (m *MentionPicker) pick(menu mentionMenu, at int) {
	c := menu.items[at]
	m.source.Replace(menu.start, menu.end, "@"+c.Name+" ")
	if m.source.Picked != nil {
		m.source.Picked(menu.start, c)
	}
	m.Close()
}

// Follow has the list read field again as its caret moves without an edit, by a press or a
// navigation key, and closes it as the field loses the focus or scrolls out of sight.
func (m *MentionPicker) Follow(field ui.Element) {
	m.focused = field.Focused
	// The list is kept inside the window, so it would stay over a field that left it.
	ui.Watch(field.InView(ui.InViewOptions{Amount: .5}).Get, func(shown, _ bool) {
		if !shown {
			m.Close()
		}
	})
	field.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerUp {
			m.Refresh()
		}
	})
	field.OnKeyUp(func(ev ui.KeyEvent) bool {
		switch ev.Key {
		case ui.KeyLeft, ui.KeyRight, ui.KeyHome, ui.KeyEnd:
			m.Refresh()
		}
		return false
	})
	field.OnFocus(func(on bool) {
		if !on {
			m.Close()
		}
	})
}

// Render makes the list over field while it is open.
func (m *MentionPicker) Render(field ui.Element, p theme.Palette) {
	ui.Show(m.Open, func() {
		ui.AttachTo(field, ui.Placement{Side: ui.SideTop, Offset: 8}, func(panel ui.Element) {
			panelScroll := ui.NewScrollState()
			StyleMenuPopup(panel, 320, p)
			panel.Role(ui.RoleListBox).Label("Mention suggestions").
				TrackScroll(panelScroll).
				OnScroll(func(ui.ScrollEvent) bool {
					if panelScroll.MaxY() <= 0 {
						m.Close()
					}
					return false
				}).
				Style(style.MaxHeight(264), style.Overflow(style.Scroll), style.BorderWidth(1), style.BorderColor(p.BorderSubtle))
			panel.Children(func() {
				ui.DynamicOn(func() int { return m.menu.Get().version }, func(int) {
					menu := m.menu.Peek()
					for i, c := range menu.items {
						m.row(menu, i, c, p)
					}
				})
			})
		})
	})
}

func (m *MentionPicker) row(menu mentionMenu, i int, c MentionCandidate, p theme.Palette) {
	label := c.Name
	if c.Detail != "" {
		label += ", " + c.Detail
	}
	lit := style.Background(p.BgMenuHover)
	row := ui.ButtonBase().Key(c.ID).Role(ui.RoleOption).Label(label).KeepFocus().Checked(i == menu.at).
		Style(style.Height(theme.ControlMD), style.PaddingX(10), style.Gap(8), style.Radius(theme.RadiusMD), style.NoShrink(true),
			style.Align(style.Center), style.AlignSelf(style.Stretch), style.Justify(style.Start), style.Cursor(style.CursorPointer), style.Hover(lit),
			style.Disabled(style.Opacity(.4), style.Background(style.Transparent))).
		OnClick(func() { m.pick(menu, i) })
	if i == menu.at {
		row.Style(lit).ScrollIntoView(ui.ScrollIntoViewOptions{})
	}
	if c.Disabled {
		row.Disabled(true)
	}
	row.Children(func() {
		if c.Face != nil {
			c.Face(18)
		}
		ui.Text(c.Name).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
		if c.Detail != "" {
			ui.Text(c.Detail).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.Shrink(1), style.MinWidth(0))
		}
	})
}

// MentionRange styles the runes of a field that read as a mention.
func MentionRange(start, end int, p theme.Palette) ui.TextRange {
	return ui.TextRange{Start: start, End: end, Color: p.Accent, Background: p.Accent.Alpha(.14), Radius: 4}
}

// FoldMentionName is name as a typed query is compared with it: composed (NFC) and lower case.
func FoldMentionName(name string) string { return strings.ToLower(norm.NFC.String(name)) }

// mentionQueryMax bounds how far back of the caret an "@" opens the list.
const mentionQueryMax = 64

// mentionQuery finds the "@" the caret at rune caret completes: the nearest one behind it on
// its line that may open a mention. start is its rune offset and query what follows it.
func mentionQuery(text string, caret int) (start int, query string, ok bool) {
	end := 0
	for n := 0; n < caret && end < len(text); n++ {
		_, size := utf8.DecodeRuneInString(text[end:])
		end += size
	}
	at, runes := end, 0
	for at > 0 && runes <= mentionQueryMax {
		r, size := utf8.DecodeLastRuneInString(text[:at])
		at -= size
		runes++
		switch {
		case r == '\n':
			return 0, "", false
		case r == '@':
			query = text[at+1 : end]
			if first, _ := utf8.DecodeRuneInString(query); query != "" && unicode.IsSpace(first) || !orcarpc.MentionMayStart(text, at) {
				return 0, "", false
			}
			return caret - runes, query, true
		}
	}
	return 0, "", false
}

// namesOne says query is one candidate's whole name and no longer name starts with it.
func namesOne(all []MentionCandidate, query string) bool {
	q, whole := FoldMentionName(query), 0
	for _, c := range all {
		switch name := FoldMentionName(c.Name); {
		case name == q:
			whole++
		case strings.HasPrefix(name, q):
			return false
		}
	}
	return whole == 1
}

// matchMentions is what a query offers: the names it starts, then those one of whose later
// words it starts. A name followed by a space is finished and offers nothing.
func matchMentions(all []MentionCandidate, query string) []MentionCandidate {
	q := FoldMentionName(query)
	finished := strings.TrimRight(q, " ")
	var starts, words []MentionCandidate
	for _, c := range all {
		name := FoldMentionName(c.Name)
		if finished != q && name == finished {
			return nil
		}
		if strings.HasPrefix(name, q) {
			starts = append(starts, c)
			continue
		}
		for i, r := range name {
			if (r == ' ' || r == '-' || r == '_') && strings.HasPrefix(name[i+1:], q) {
				words = append(words, c)
				break
			}
		}
	}
	return append(starts, words...)
}
