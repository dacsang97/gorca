package chatpane

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// AttachmentState is what one composer chip learns while its message is sent: why its file could
// not go, and where a finished upload landed. Copies of a chip (the message put back after a
// failed send) share it, so a retry reuses a finished upload instead of sending the file again.
type AttachmentState struct {
	mu     sync.Mutex
	err    string
	upload *attachmentUpload
	// thumbnail is the picture's, once read. Only the UI thread touches it.
	thumbnail *ui.Bitmap
}

// attachmentUpload is a finished upload: on which host and chat, of which content, and the path
// the host gave it.
type attachmentUpload struct {
	host, session, sum, path string
}

// Error is why the chip's file could not be sent, "" when nothing went wrong.
func (a *AttachmentState) Error() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

// SetError marks the chip failed; "" clears it.
func (a *AttachmentState) SetError(reason string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.err = reason
	a.mu.Unlock()
}

// Uploaded is the host path of a finished upload of this content to this host's chat.
func (a *AttachmentState) Uploaded(host, session, sum string) (string, bool) {
	if a == nil {
		return "", false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if u := a.upload; u != nil && u.host == host && u.session == session && u.sum == sum {
		return u.path, true
	}
	return "", false
}

// SetUploaded records a finished upload, replacing one of other content or another chat.
func (a *AttachmentState) SetUploaded(host, session, sum, path string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.upload = &attachmentUpload{host: host, session: session, sum: sum, path: path}
	a.err = ""
	a.mu.Unlock()
}

// attach adds files to the next message in the order given, up to the limit. It reports how
// many did not fit, and says so above the composer.
func (s *SessionState) attach(files ...PendingAttachment) int {
	if s.picturesOnly {
		var refused []string
		files = slices.DeleteFunc(slices.Clone(files), func(f PendingAttachment) bool {
			if isPicture(f.Name) {
				return false
			}
			refused = append(refused, f.Name)
			return true
		})
		if len(refused) > 0 {
			s.noteLocally("Group chats take PNG, JPEG, GIF and WebP images. Not attached: " + strings.Join(refused, ", "))
		}
	}
	room := max(attachmentLimit-len(s.attachments), 0)
	took := min(room, len(files))
	if took > 0 && s.pending != nil {
		s.pending.filesChanged = true
	}
	for _, f := range files[:took] {
		if f.State == nil {
			f.State = &AttachmentState{}
		}
		s.attachments = append(s.attachments, f)
	}
	s.Rev.Touch()
	left := len(files) - took
	if left > 0 {
		noun := "files were"
		if left == 1 {
			noun = "file was"
		}
		s.noteLocally(fmt.Sprintf("%d %s not attached: a message carries at most %d files.", left, noun, attachmentLimit))
	}
	return left
}

// attachPaths adds the files at paths, as dropped on the pane or pasted.
func (s *SessionState) attachPaths(paths []string) {
	files := make([]PendingAttachment, 0, len(paths))
	for _, path := range paths {
		files = append(files, PendingAttachment{Name: filepath.Base(path), Path: path})
	}
	s.attach(files...)
}

// AttachPicked adds files chosen in the system's file picker, on the UI thread. Files picked for
// a chat that can no longer take them are dropped: the draft stays as it was.
func (s *SessionState) AttachPicked(files []PendingAttachment) {
	if len(files) == 0 || !s.f.takesFiles {
		return
	}
	for i := range files {
		files[i].Picked = true
	}
	s.attach(files...)
}

// removeAttachment drops chip i; what it uploaded stays on the host, which drops unsent uploads.
func (s *SessionState) removeAttachment(i int) {
	if i < 0 || i >= len(s.attachments) {
		return
	}
	if s.pending != nil {
		s.pending.filesChanged = true
	}
	s.attachments = slices.Delete(s.attachments, i, i+1)
	s.FocusComposer()
}

// noteLocally shows reason above the composer, as a refused send does.
func (s *SessionState) noteLocally(reason string) {
	s.mu.Lock()
	s.notice = reason
	s.mu.Unlock()
	s.f.notice = reason
	s.Rev.Touch()
}

// attachmentChip is a file of the next message as its chip shows it.
type attachmentChip struct {
	// state is the file's own; at is its place, for a file without one.
	state     *AttachmentState
	at        int
	name, err string
}

// renderAttachments are the chips of the files the next message carries; a chip whose file
// could not go says why.
func (v *view) renderAttachments() {
	s := v.s
	chips := ui.NewMemoFunc(func() []attachmentChip {
		s.shown.Track()
		out := make([]attachmentChip, len(s.attachments))
		for i, att := range s.attachments {
			out[i] = attachmentChip{state: att.State, name: att.Name, err: att.State.Error()}
			if att.State == nil {
				out[i].at = i
			}
		}
		return out
	}, slices.Equal)
	type key struct {
		state *AttachmentState
		at    int
	}
	ui.Show(func() bool { return len(chips.Get()) > 0 }, func() {
		pane := v.root.Size()
		ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(func() float32 {
			return max(draftPictureSize+6, pane.Get().Height/4)
		}), style.MarginBottom(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Padding(6, 8, 0, 4), style.Gap(8), style.Wrap(true), style.Align(style.Center)).Children(func() {
				ui.For(chips, func(chip attachmentChip) key { return key{chip.state, chip.at} }, func(chip attachmentChip) {
					place := func() int {
						if chip.state == nil {
							return chip.at
						}
						return slices.IndexFunc(s.attachments, func(a PendingAttachment) bool { return a.State == chip.state })
					}
					remove := func() { s.removeAttachment(place()) }
					if at := place(); isPicture(chip.name) && at >= 0 && at < len(s.attachments) {
						v.renderDraftPicture(s.attachments[at], chip.err, remove)
						return
					}
					glyph, label := icons.Paperclip, chip.name
					if chip.err != "" {
						glyph, label = icons.CircleX, chip.name+": "+chip.err
					}
					uikit.Tag(label, v.p, uikit.TagProps{Outlined: true, Icon: glyph, Closable: true, OnClose: remove})
				})
			})
		})
	})
}

// renderAttachButton is the bar's "+ Attach file": it opens the system's file picker, where the
// chat's next agent takes files.
func (v *view) renderAttachButton() {
	s := v.s
	if v.cb.OnPickFiles == nil {
		return
	}
	name := "Attach file"
	if s.picturesOnly {
		name = "Attach image"
	}
	// An icon alone, as the bar's other controls crowd its one line.
	uikit.Button("", v.p, uikit.ButtonProps{
		Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.Plus, Label: name, Tooltip: name,
		Disabled: follow(s, func() bool { return !s.f.takesFiles || len(s.attachments) >= attachmentLimit }).Get,
	}).Style(style.NoShrink(true)).KeepFocus().OnClick(func() { v.cb.OnPickFiles(s.SessionID) })
}

// contextCritical is the share of the window past which the ring turns red (Orca's).
const contextCritical = 90

// contextRingSize is the ring's box beside Send.
const contextRingSize float32 = 22

// formatContextTokens writes a token count as Orca's ring does: 18.6k, 981.4k, 1M.
func formatContextTokens(tokens int64) string {
	safe := float64(max(tokens, 0))
	trim := func(v string) string {
		if len(v) > 2 && v[len(v)-2:] == ".0" {
			return v[:len(v)-2]
		}
		return v
	}
	if math.Round(safe/100) >= 10_000 {
		return trim(fmt.Sprintf("%.1f", safe/1_000_000)) + "M"
	}
	if safe >= 1_000 {
		return trim(fmt.Sprintf("%.1f", safe/1_000)) + "k"
	}
	return fmt.Sprintf("%d", int64(math.Round(safe)))
}

// contextPercent is the share of the window used, rounded, as the ring and its tooltip say it.
func contextPercent(u *orcarpc.ChatContextUsage) int {
	if u == nil || u.WindowTokens <= 0 {
		return 0
	}
	return int(math.Round(float64(u.UsedTokens) / float64(u.WindowTokens) * 100))
}

// contextSummary is the ring's tooltip and accessible name.
func contextSummary(u *orcarpc.ChatContextUsage) string {
	return fmt.Sprintf("Context: %s of %s tokens (%d%%)", formatContextTokens(u.UsedTokens), formatContextTokens(u.WindowTokens), contextPercent(u))
}

// renderContextRing shows how full the chat's context window is, beside Send. Without a valid
// reading for the chat's current conversation and model it shows nothing.
func (v *view) renderContextRing() {
	s, p := v.s, v.p
	usage := follow(s, func() orcarpc.ChatContextUsage {
		if u := s.f.contextUsage; u != nil && u.WindowTokens > 0 && u.UsedTokens >= 0 {
			return *u
		}
		return orcarpc.ChatContextUsage{}
	})
	ui.Show(func() bool { return usage.Get().WindowTokens > 0 }, func() {
		summary := ui.NewMemo(func() string { u := usage.Get(); return contextSummary(&u) })
		var pct int
		ring := ui.Box().Style(style.Width(contextRingSize), style.Height(contextRingSize), style.NoShrink(true)).
			Tooltip(summary).Label(summary).Draw(func(painter *ui.Painter, r ui.Rect) {
			ink := p.TextSecondary
			if pct >= contextCritical {
				ink = p.Danger
			}
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			radius := min(r.W, r.H)/2 - 3
			const width float32 = 2.5
			painter.StrokePolyline(ringArc(cx, cy, radius, 1), width, p.BorderSubtle)
			if fill := float32(min(max(pct, 0), 100)) / 100; fill > 0 {
				painter.StrokePolyline(ringArc(cx, cy, radius, fill), width, ink)
			}
		})
		ui.Watch(func() int { u := usage.Get(); return contextPercent(&u) }, func(next, _ int) {
			pct = next
			ring.Repaint()
		})
	})
}

// ringArc is the points of an arc from twelve o'clock, clockwise, over share of the circle.
func ringArc(cx, cy, radius, share float32) [][2]float32 {
	steps := max(int(64*share), 2)
	points := make([][2]float32, 0, steps+1)
	for i := 0; i <= steps; i++ {
		a := -math.Pi/2 + 2*math.Pi*float64(share)*float64(i)/float64(steps)
		points = append(points, [2]float32{cx + radius*float32(math.Cos(a)), cy + radius*float32(math.Sin(a))})
	}
	return points
}
