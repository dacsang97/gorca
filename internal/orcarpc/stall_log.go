package orcarpc

import (
	"sync"
	"time"
)

// StallLogEvery bounds how often one StallLog reports each kind.
const StallLogEvery = 5 * time.Second

// StallSummary describes the slow events of one kind since its last report.
type StallSummary struct {
	Count int
	Max   time.Duration
	Total time.Duration
	// Window runs from the first slow event in this summary to the report.
	Window time.Duration
	// Detail labels the slowest event.
	Detail string
}

// StallLog aggregates slow events by kind. The first slow event after a quiet period is
// reported at once, later ones at most once per StallLogEvery, so a lag episode leaves its
// start and its extent in the log without flooding it. Callers decide what counts as slow.
type StallLog struct {
	report func(kind string, s StallSummary)
	now    func() time.Time

	mu    sync.Mutex
	kinds map[string]*stallWindow
}

type stallWindow struct {
	pending    StallSummary
	firstAt    time.Time
	reportedAt time.Time
}

// NewStallLog returns a StallLog that passes each summary to report, outside its lock.
func NewStallLog(report func(kind string, s StallSummary)) *StallLog {
	return &StallLog{report: report, now: time.Now}
}

// Observe records one slow event. A nil StallLog ignores it.
func (l *StallLog) Observe(kind string, d time.Duration, detail string) {
	if l == nil {
		return
	}
	now := l.now()
	l.mu.Lock()
	if l.kinds == nil {
		l.kinds = make(map[string]*stallWindow)
	}
	w := l.kinds[kind]
	if w == nil {
		w = &stallWindow{}
		l.kinds[kind] = w
	}
	if w.pending.Count == 0 {
		w.firstAt = now
	}
	w.pending.Count++
	w.pending.Total += d
	if d >= w.pending.Max {
		w.pending.Max = d
		w.pending.Detail = detail
	}
	var summary StallSummary
	due := now.Sub(w.reportedAt) >= StallLogEvery
	if due {
		summary = w.take(now)
	}
	l.mu.Unlock()
	if due {
		l.report(kind, summary)
	}
}

// Flush reports pending summaries whose kind is due, or all of them when force is set.
func (l *StallLog) Flush(force bool) {
	if l == nil {
		return
	}
	now := l.now()
	type due struct {
		kind    string
		summary StallSummary
	}
	var out []due
	l.mu.Lock()
	for kind, w := range l.kinds {
		if w.pending.Count > 0 && (force || now.Sub(w.reportedAt) >= StallLogEvery) {
			out = append(out, due{kind, w.take(now)})
		}
	}
	l.mu.Unlock()
	for _, d := range out {
		l.report(d.kind, d.summary)
	}
}

func (w *stallWindow) take(now time.Time) StallSummary {
	s := w.pending
	s.Window = now.Sub(w.firstAt)
	w.pending = StallSummary{}
	w.reportedAt = now
	return s
}
