package orcarpc

import (
	"testing"
	"time"
)

type stallReport struct {
	kind string
	s    StallSummary
}

func newTestStallLog(now *time.Time) (*StallLog, *[]stallReport) {
	var reports []stallReport
	l := NewStallLog(func(kind string, s StallSummary) { reports = append(reports, stallReport{kind, s}) })
	l.now = func() time.Time { return *now }
	return l, &reports
}

func TestStallLogReportsOnsetAtOnceThenAggregates(t *testing.T) {
	now := time.Unix(1000, 0)
	l, reports := newTestStallLog(&now)

	l.Observe("write", 300*time.Millisecond, "first")
	if len(*reports) != 1 || (*reports)[0].s.Count != 1 || (*reports)[0].s.Detail != "first" {
		t.Fatalf("onset not reported at once: %+v", *reports)
	}

	// A lag storm inside the rate window is held back.
	for i, d := range []time.Duration{400, 900, 250} {
		now = now.Add(time.Second)
		l.Observe("write", d*time.Millisecond, []string{"a", "slowest", "c"}[i])
	}
	if len(*reports) != 1 {
		t.Fatalf("storm flooded the log: %d reports", len(*reports))
	}

	now = now.Add(2 * time.Second) // 5s after the onset report
	l.Observe("write", 200*time.Millisecond, "late")
	if len(*reports) != 2 {
		t.Fatalf("aggregate not reported once due: %+v", *reports)
	}
	got := (*reports)[1].s
	want := StallSummary{Count: 4, Max: 900 * time.Millisecond, Total: 1750 * time.Millisecond, Window: 4 * time.Second, Detail: "slowest"}
	if got != want {
		t.Fatalf("aggregate = %+v, want %+v", got, want)
	}
}

func TestStallLogFlushReportsOnlyDueKindsUnlessForced(t *testing.T) {
	now := time.Unix(1000, 0)
	l, reports := newTestStallLog(&now)

	l.Observe("ping", 2*time.Second, "")
	now = now.Add(time.Second)
	l.Observe("ping", 3*time.Second, "") // pending: reported 1s ago
	l.Observe("call", time.Second, "x")  // a different kind has its own window
	if len(*reports) != 2 {
		t.Fatalf("reports = %+v, want ping onset and call onset", *reports)
	}

	l.Flush(false)
	if len(*reports) != 2 {
		t.Fatalf("Flush(false) reported a kind that is not due: %+v", *reports)
	}
	now = now.Add(4 * time.Second)
	l.Flush(false)
	if len(*reports) != 3 || (*reports)[2].kind != "ping" || (*reports)[2].s.Count != 1 || (*reports)[2].s.Max != 3*time.Second {
		t.Fatalf("Flush(false) once due = %+v", *reports)
	}

	l.Observe("call", 2*time.Second, "y") // within the call window: pending
	l.Flush(true)
	if len(*reports) != 4 || (*reports)[3].kind != "call" || (*reports)[3].s.Detail != "y" {
		t.Fatalf("Flush(true) = %+v", *reports)
	}
	l.Flush(true)
	if len(*reports) != 4 {
		t.Fatalf("Flush(true) repeated an empty summary: %+v", *reports)
	}
}
