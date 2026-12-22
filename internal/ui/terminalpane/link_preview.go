package terminalpane

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const terminalLinkHoverDelay = 350 * time.Millisecond

type linkDestination struct {
	origin, item string
	hidden       bool
}

// Recognize only literal github.com issue and pull request routes. In particular,
// a GitHub-shaped path on another host is not a GitHub destination.
var githubTerminalItem = regexp.MustCompile(`^/([A-Za-z0-9](?:[A-Za-z0-9]|-[A-Za-z0-9]){0,38})/([A-Za-z0-9_.-]{1,100})/(issues|pull)/([1-9][0-9]{0,9})/?$`)

func previewLinkDestination(raw string) (linkDestination, bool) {
	if len(raw) > 4096 || strings.ContainsRune(raw, '\\') || strings.ContainsFunc(raw, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r) || unicode.Is(unicode.Cf, r)
	}) {
		return linkDestination{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return linkDestination{}, false
	}
	host := strings.ToLower(u.Hostname())
	if strings.ContainsFunc(u.Host, func(r rune) bool { return r > unicode.MaxASCII }) ||
		!previewPublicHostname(strings.TrimSuffix(host, ".")) || strings.HasSuffix(u.Host, ":") {
		return linkDestination{}, false
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return linkDestination{}, false
		}
	}
	// The card is local-only. A generic destination exposes its origin, never
	// path tokens, query parameters or fragments (including in accessibility text).
	d := linkDestination{
		origin: u.Scheme + "://" + strings.ToLower(u.Host),
		hidden: u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#"),
	}
	if u.Scheme == "https" && strings.EqualFold(u.Host, "github.com") && u.RawPath == "" {
		if m := githubTerminalItem.FindStringSubmatch(u.Path); m != nil && len(m[1]) <= 39 && m[2] != "." && m[2] != ".." {
			kind := "Issue"
			if m[3] == "pull" {
				kind = "Pull request"
			}
			d.item = m[1] + "/" + m[2] + " · " + kind + " #" + m[4]
			return d, true
		}
	}
	d.hidden = d.hidden || u.Path != "" && u.Path != "/"
	return d, true
}

// Like the upstream preview, exclude IP literals and local DNS names. Render
// only ASCII DNS labels so lookalike Unicode and bidi text cannot mask the host.
func previewPublicHostname(host string) bool {
	dot := strings.LastIndexByte(host, '.')
	if dot < 0 || len(host) > 253 {
		return false
	}
	tld := host[dot+1:]
	if len(tld) == 0 || tld[0] < 'a' || tld[0] > 'z' {
		return false
	}
	switch tld {
	case "localhost", "local", "internal", "lan", "test", "invalid", "onion":
		return false
	}
	if host == "home.arpa" || strings.HasSuffix(host, ".home.arpa") {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			b := label[i]
			if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-') {
				return false
			}
		}
	}
	return true
}

// terminalLinkPreview is the state of the hover card. The UI thread owns it;
// changes that show touch the session's rev.
type terminalLinkPreview struct {
	card linkCard
	// hover is the link the terminal says a click would open now.
	hover linkHover
	// seen is the output the terminal had shown at its last report: a link
	// that output put under a still pointer starts no preview.
	seen uint64
	// since is when the terminal was put on screen, perhaps under a still pointer.
	since time.Time
	// grid and output are what the card was made over: neither may change.
	grid    [2]int
	output  uint64
	cancel  func() // the dwell, or the end of a card that outlived Cmd/Ctrl
	control ui.Element
}

type linkHover struct {
	raw  string
	path bool
	at   ui.Rect
}

// linkCard is the card on screen, or waiting for the dwell while not shown.
type linkCard struct {
	raw             string
	destination     linkDestination
	anchor          ui.Rect
	shown, keyboard bool
}

// terminalLinkSettle is how long after the terminal appears a link reported
// under the pointer is where the pointer already was.
const terminalLinkSettle = 100 * time.Millisecond

// terminalLinkLinger is how long a card stays after Cmd/Ctrl is let go, for
// Tab to focus it: the terminal reports no pointer moves from then on.
const terminalLinkLinger = 3 * time.Second

func (s *PaneSession) clearLinkPreview() {
	p := &s.linkPreview
	if p.cancel != nil {
		p.cancel()
	}
	p.cancel = nil
	if p.card != (linkCard{}) {
		p.card = linkCard{}
		s.rev.Touch()
	}
	if s.Conn != nil {
		s.Conn.onNextOutput(nil)
	}
}

// dismissLinkPreview clears the card and gives the terminal back the focus the card had.
func (s *PaneSession) dismissLinkPreview() {
	if s.linkPreview.card.keyboard && s.mounted.Valid() {
		s.mounted.Focus(ui.FocusOptions{PreventScroll: true})
	}
	s.clearLinkPreview()
}

func (s *PaneSession) observePreviewInput(ev ui.InputEvent) {
	switch ev.Kind {
	case ui.InputPointerDown, ui.InputPointerUp, ui.InputText, ui.InputCompose, ui.InputCommand:
		s.dismissLinkPreview()
	case ui.InputKeyDown:
		if ev.Key != ui.KeyUnknown && (ev.Key != ui.KeyTab || ev.Mods != 0) {
			s.dismissLinkPreview()
		}
	}
}

// takeLinkPreviewKey gives Tab to a preview on screen, which it focuses.
func (s *PaneSession) takeLinkPreviewKey(mods ui.Modifiers, key ui.Key) bool {
	p := &s.linkPreview
	if mods != 0 || key != ui.KeyTab || s.openLink == nil || !p.card.shown || p.card.keyboard {
		return false
	}
	if p.grid != s.linkPreviewGrid() || p.output != s.previewOutputRevision() {
		s.clearLinkPreview()
		return false
	}
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.card.keyboard = true
	s.rev.Touch()
	return true
}

// hoverLink hears from the terminal which link a click would open, as the
// pointer, the modifier or the text under them changes.
func (s *PaneSession) hoverLink(raw string, path bool, at ui.Rect) {
	p := &s.linkPreview
	was, output := p.hover, s.previewOutputRevision()
	replaced := was.raw != "" && raw != "" && (at.X == was.at.X && at.Y == was.at.Y || output != p.seen)
	p.hover, p.seen = linkHover{raw, path, at}, output
	c := s.context.Load()
	if c == nil || p.card.keyboard {
		return
	}
	if raw == "" && p.card.shown && c.Modifiers()&ui.Cmd == 0 && p.output == output {
		// Let the user release Cmd/Ctrl and press Tab without moving the mouse.
		p.cancel = c.After(terminalLinkLinger, func() {
			p.cancel = nil
			if !p.card.keyboard {
				s.clearLinkPreview()
			}
		})
		return
	}
	s.clearLinkPreview()
	if !replaced && c.Now().Sub(p.since) > terminalLinkSettle {
		s.startLinkPreview(c)
	}
}

func (s *PaneSession) startLinkPreview(c *ui.Context) {
	p := &s.linkPreview
	if p.hover.raw == "" || p.hover.path {
		return
	}
	destination, ok := previewLinkDestination(p.hover.raw)
	if !ok {
		return
	}
	p.card = linkCard{raw: p.hover.raw, destination: destination, anchor: p.hover.at}
	p.grid, p.output = s.linkPreviewGrid(), s.previewOutputRevision()
	p.cancel = c.After(terminalLinkHoverDelay, func() {
		p.cancel = nil
		if p.card.raw == "" || p.card.shown {
			return
		}
		if box := s.mounted.LayoutBounds(); box.W < 96 || box.H < 72 || p.grid != s.linkPreviewGrid() {
			s.clearLinkPreview()
			return
		}
		p.card.shown = true
		s.rev.Touch()
		if s.Conn == nil {
			return
		}
		// Output moves the text the card is about. Until Command is let go
		// the terminal keeps saying what is under the pointer by itself.
		s.Conn.onNextOutput(func() {
			c.Post(func() {
				if p.card.keyboard || p.hover.raw == "" {
					s.dismissLinkPreview()
				}
			})
		})
	})
}

// followLinkPreview clears the card on what makes it stale.
func (s *PaneSession) followLinkPreview(c *ui.Context, host, term ui.Element) {
	p := &s.linkPreview
	host.OnHover(func(in bool) {
		if !in && !p.card.keyboard {
			s.clearLinkPreview()
		}
	})
	host.OnFocusLeave(func() { s.clearLinkPreview() })
	ui.Watch(c.WindowActive().Get, func(active, _ bool) {
		if !active {
			s.dismissLinkPreview()
		}
	})
	type sizes struct{ window, pane ui.Size }
	pane := term.Size()
	ui.Watch(func() sizes { return sizes{c.Size().Get(), pane.Get()} }, func(_, prev sizes) {
		if prev != (sizes{}) {
			s.dismissLinkPreview()
		}
	})
}

func renderLinkPreview(s *PaneSession, term ui.Element, pal theme.Palette) {
	card := rx.Derive(func() linkCard {
		if !s.linkPreview.card.shown {
			return linkCard{}
		}
		return s.linkPreview.card
	}, &s.rev)
	ui.DynamicOn(card.Get, func(card linkCard) {
		if card.raw == "" {
			return
		}
		viewport := term.LayoutBounds()
		width := min(float32(348), viewport.W)
		x := min(card.anchor.X, viewport.W-width)
		y := card.anchor.Y + card.anchor.H + 6
		if viewport.H-y < 112 && card.anchor.Y > viewport.H-y {
			y = max(0, card.anchor.Y-118)
		}
		box := ui.Column().Style(style.Position(style.Absolute), style.Left(x), style.Top(y), style.Width(width), style.Padding(10), style.Gap(4),
			style.Radius(theme.RadiusMD), style.Background(pal.BgElevated), style.ZIndex(40), pal.Elevate(theme.ElevationOverlay)).
			Role(ui.RoleGroup).Label("Link destination")
		if card.keyboard {
			box.OnShortcut(0, ui.KeyEscape, s.dismissLinkPreview).
				OnShortcut(0, ui.KeyTab, s.dismissLinkPreview).
				OnShortcut(ui.Shift, ui.KeyTab, s.dismissLinkPreview)
		} else {
			// A passive preview must not take a click or mouse report away from the PTY.
			box.PassThrough(true)
		}
		box.Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6)).PassThrough(true).Children(func() {
				ui.Icon(icons.Globe).Style(style.Width(13), style.Height(13), style.TextColor(pal.TextMuted), style.NoShrink(true)).PassThrough(true)
				ui.Text(card.destination.origin).Style(style.MinWidth(0), style.FontSize(theme.FontSM), style.FontWeight(style.Weight(
					theme.WeightSemibold)), style.TextColor(pal.TextPrimary)).PassThrough(true)
			})
			if card.destination.item != "" {
				ui.Text(card.destination.item).Style(style.SingleLine(true), style.Ellipsis("…"), style.FontSize(theme.FontSM), style.TextColor(pal.TextSecondary)).PassThrough(true)
			}
			if card.destination.hidden {
				ui.Text("Some URL details are hidden").Style(style.FontSize(theme.FontXS), style.TextColor(pal.TextMuted)).PassThrough(true)
			}
			if card.keyboard {
				uikit.Button("Open link", pal, uikit.ButtonProps{
					Size: theme.SizeSM, Icon: icons.ExternalLink, Label: "Open link to " + card.destination.origin,
				}).Description(card.destination.item).TabStop(false).Ref(&s.linkPreview.control).AutoFocus().
					OnClick(func() {
						s.dismissLinkPreview()
						s.openLink(card.raw)
					})
			} else if s.openLink != nil {
				ui.Text("Tab to focus preview").Style(style.FontSize(theme.FontXS), style.TextColor(pal.TextMuted)).PassThrough(true)
			}
		})
	})
}

func (s *PaneSession) linkPreviewGrid() [2]int {
	cols, rows := s.Term.Size()
	return [2]int{cols, rows}
}

func (s *PaneSession) previewOutputRevision() uint64 {
	if s.Conn == nil {
		return 0
	}
	s.Conn.mu.Lock()
	defer s.Conn.mu.Unlock()
	return s.Conn.outputRevision
}
