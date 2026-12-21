package bots

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type historySearch struct {
	query   string
	due     time.Time
	matches map[string]bool
	loading bool
	more    int
	err     error
}

// Each request owns its result. A late reply never replaces a newer query or another bot.
func (d *DetailPanel) historyMatches(c *ui.Context, b Bot, cb Callbacks, q string) map[string]bool {
	if q == "" || cb.SearchChats == nil {
		d.history = nil
		return nil
	}
	if utf8.RuneCountInString(q) > 200 {
		d.history = nil
		panelNote(c, "Use up to 200 characters to search history.", cb.Palette)
		return nil
	}
	if d.history == nil || d.history.query != q {
		d.history = &historySearch{query: q, due: c.Now().Add(220 * time.Millisecond)}
	}
	h := d.history
	if !h.due.IsZero() {
		if c.Now().Before(h.due) {
			c.After(h.due.Sub(c.Now()))
			return nil
		}
		h.due = time.Time{}
		h.loading = true
		cb.SearchChats(b, q, func(ids []string, more int, err error) {
			h.loading, h.err, h.more = false, err, more
			h.matches = make(map[string]bool, len(ids))
			for _, id := range ids {
				h.matches[id] = true
			}
		})
	}
	switch {
	case h.loading:
		panelNote(c, "Searching history…", cb.Palette)
	case h.err != nil:
		if uikit.Button(c.Key("retry-history"), "Retry history search", cb.Palette, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Tooltip: h.err.Error()}).Clicked() {
			d.history = nil
		}
	case h.more > 0:
		panelNote(c, fmt.Sprintf("%d more matches. Narrow your search.", h.more), cb.Palette)
	}
	return h.matches
}

func workerMatches(w Work, q string) bool {
	return q == "" || strings.Contains(strings.ToLower(w.Title+" "+w.TaskID+" "+w.DispatchID+" "+w.PR+" "+w.WorkerStatus), q)
}

func renderWorker(c *ui.Context, s *State, b Bot, w Work, cb Callbacks) {
	title := w.Title
	if title == "" {
		title = w.TaskID
	}
	if title == "" {
		title = w.DispatchID
	}
	// Only a worker still running can be stopped; the stop is its own click, never the row's.
	stoppable := w.WorkerStatus == "running" && w.DispatchID != "" && cb.OnStopWorker != nil
	ui.Row(c.Key("worker-box-" + w.DispatchID)).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			if w.ChatID == "" {
				panelNote(c, title+" · "+w.WorkerStatus, cb.Palette)
			} else if panelRow(c, "worker-"+w.DispatchID, title, w.WorkerStatus+" "+w.PR, icons.Layers, cb.Palette) {
				openBot(s, cb, b.ID)
				s.Tab = TabChat
				if w.ChatID != b.ChatSessionID {
					s.ChatID = w.ChatID
				} else {
					s.ChatID = ""
				}
			}
		})
		if stoppable && uikit.Button(c.Key("worker-stop-"+w.DispatchID), "Stop", cb.Palette, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Label: "Stop worker " + title, Disabled: s.Busy["stop-"+w.DispatchID]}).Clicked() {
			cb.OnStopWorker(b, w)
		}
	})
}
