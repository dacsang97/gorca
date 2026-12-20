package terminalpane

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

type terminalLinkPreview struct {
	shown, keyboard, invalidated bool
	focusRequested               bool
	raw                          string
	destination                  linkDestination
	anchor, viewport             ui.Rect
	windowSize                   ui.Point
	grid                         [2]int
	due                          time.Time
	output                       uint64
	control                      ui.Handle

	pointer      ui.Point
	pointerKnown bool
}

func (p *terminalLinkPreview) clear() {
	*p = terminalLinkPreview{control: p.control, pointer: p.pointer, pointerKnown: p.pointerKnown}
}

func (p *terminalLinkPreview) observe(ev ui.InputEvent) {
	switch ev.Kind {
	case ui.InputPointerDown, ui.InputPointerUp, ui.InputText, ui.InputCompose, ui.InputCommand:
		p.invalidate()
	case ui.InputKeyDown:
		if ev.Key != ui.KeyUnknown && (ev.Key != ui.KeyTab || ev.Mods != 0) {
			p.invalidate()
		}
	}
}

func (p *terminalLinkPreview) invalidate() {
	p.invalidated = p.raw != ""
}

// Handle Tab at dispatch rather than claiming the previous frame's shortcut:
// typing and Tab may arrive together, before the invalidated card is removed.
func (s *PaneSession) takeLinkPreviewKey(mods ui.Modifiers, key ui.Key) bool {
	p := &s.linkPreview
	if mods != 0 || key != ui.KeyTab || s.openLink == nil || !p.shown || p.keyboard || p.invalidated {
		return false
	}
	if p.grid != s.linkPreviewGrid() || p.output != s.previewOutputRevision() {
		p.invalidate()
		return false
	}
	p.focusRequested = true
	return true
}

func (s *PaneSession) renderLinkPreview(c *ui.Context, term ui.Element, pal theme.Palette) {
	p := &s.linkPreview
	viewport := term.Bounds()
	// Bounds still describes the previous frame during the resize render.
	w, h := c.Size()
	windowSize := ui.Point{X: w, Y: h}
	x, y, over := term.PointerPosition()
	pointer := ui.Point{X: viewport.X + x, Y: viewport.Y + y}
	moved := over && p.pointerKnown && pointer != p.pointer
	p.pointer, p.pointerKnown = pointer, viewport.W > 0
	_, pressed := term.PressedButton()
	resized := p.raw != "" && (windowSize != p.windowSize || viewport != p.viewport || p.grid != s.linkPreviewGrid())
	if p.invalidated || pressed || resized || !c.WindowActive() || term.FocusLeft() && !p.keyboard {
		p.dismiss(c, term)
		return
	}
	if p.keyboard {
		if !p.control.Focused(c) {
			p.clear()
			return
		}
		if p.output != s.previewOutputRevision() {
			p.dismiss(c, term)
			return
		}
	} else {
		if !term.Hovered() {
			p.clear()
			return
		}
		// MyGo exposes the native hit only during Cmd/Ctrl hover. Use that
		// instead of independently interpreting the terminal display or input.
		raw, path, at := s.Term.HoveredLink()
		switch {
		case path:
			p.clear()
			return
		case raw != "" && raw == p.raw && at == p.anchor:
			// Keep the dwell deadline while moving within the same link.
		case raw == "" && p.shown && !moved && c.Modifiers()&ui.Cmd == 0 && p.output == s.previewOutputRevision():
			// Let the user release Cmd/Ctrl and press Tab without moving the mouse.
		default:
			p.clear()
			if !moved || raw == "" {
				return
			}
			destination, ok := previewLinkDestination(raw)
			if !ok {
				return
			}
			p.raw, p.destination, p.anchor = raw, destination, at
			p.viewport, p.windowSize = viewport, windowSize
			p.grid = s.linkPreviewGrid()
			p.output = s.previewOutputRevision()
			p.due = c.Now().Add(terminalLinkHoverDelay)
		}
		if wait := p.due.Sub(c.Now()); wait > 0 {
			c.After(wait)
			return
		}
		p.shown = true
	}

	if viewport.W < 96 || viewport.H < 72 {
		p.dismiss(c, term)
		return
	}
	focus := p.focusRequested
	p.focusRequested = false
	if focus {
		p.keyboard = true
	}
	width := min(float32(348), viewport.W)
	x = min(p.anchor.X, viewport.W-width)
	y = p.anchor.Y + p.anchor.H + 6
	if viewport.H-y < 112 && p.anchor.Y > viewport.H-y {
		y = max(0, p.anchor.Y-118)
	}
	card := ui.Column(c.Key("terminal-link-preview")).Absolute().Left(x).Top(y).
		Width(width).Padding(10).Gap(4).Radius(theme.RadiusMD).Background(pal.BgElevated).ZIndex(40).
		Role(ui.RoleGroup).Label("Link destination")
	pal.Elevate(card, theme.ElevationOverlay)
	if !p.keyboard {
		// A passive preview must not take a click or mouse report away from the PTY.
		card.PassThrough()
	} else if card.Shortcut(0, ui.KeyEscape) || card.Shortcut(0, ui.KeyTab) || card.Shortcut(ui.Shift, ui.KeyTab) {
		card.Hidden(true)
		p.dismiss(c, term)
		return
	}
	card.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).PassThrough().Children(func() {
			ui.Icon(c, icons.Globe).Size(13, 13).TextColor(pal.TextMuted).Shrink(0).PassThrough()
			ui.Text(c, p.destination.origin).MinWidth(0).Wrap().
				FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(pal.TextPrimary).PassThrough()
		})
		if p.destination.item != "" {
			ui.Text(c, p.destination.item).SingleLine().Ellipsis("…").FontSize(theme.FontSM).TextColor(pal.TextSecondary).PassThrough()
		}
		if p.destination.hidden {
			ui.Text(c, "Some URL details are hidden").FontSize(theme.FontXS).TextColor(pal.TextMuted).PassThrough()
		}
		if p.keyboard {
			button := uikit.Button(c, "Open link", pal, uikit.ButtonProps{
				Size: theme.SizeSM, Icon: icons.ExternalLink, Label: "Open link to " + p.destination.origin,
			}).Description(p.destination.item).Bind(&p.control).TabStop(false)
			if focus {
				button.Focus(ui.FocusOptions{PreventScroll: true})
			}
			if button.Clicked() {
				raw := p.raw
				card.Hidden(true)
				p.dismiss(c, term)
				s.openLink(raw)
			}
		} else if s.openLink != nil {
			ui.Text(c, "Tab to focus preview").FontSize(theme.FontXS).TextColor(pal.TextMuted).PassThrough()
		}
	})
}

func (p *terminalLinkPreview) dismiss(c *ui.Context, term ui.Element) {
	if p.keyboard && p.control.FocusWithin(c) {
		term.Focus(ui.FocusOptions{PreventScroll: true})
	}
	p.clear()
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
