package terminalpane

import (
	"os"
	"slices"
	"testing"
	"time"
)

// TestMeasureSparsePostIdleOutputLatency measures receive -> reader wake latency for
// sparse background output arriving after an idle interval (> outputClockPeriod).
func TestMeasureSparsePostIdleOutputLatency(t *testing.T) {
	if os.Getenv("GORCA_RUN_PHASE1_HARNESS") != "1" {
		t.Skip("set GORCA_RUN_PHASE1_HARNESS=1 to run Phase 1 latency measurement")
	}
	m := NewManager(nil, ManagerCallbacks{})
	conn := NewOrcadTermConn(nil, 1, nil, nil)
	conn.EnableOutputClock(m.clockWake)
	m.mu.Lock()
	m.sessions["h"] = &PaneSession{Handle: "h", Conn: conn}
	m.ensureOutputClockLocked()
	m.mu.Unlock()
	t.Cleanup(m.CloseAll)

	readReady := make(chan time.Time, 1)
	stopReader := make(chan struct{})
	defer close(stopReader)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			if n > 0 {
				select {
				case readReady <- time.Now():
				case <-stopReader:
					return
				}
			}
		}
	}()

	const samples = 21
	latenciesUs := make([]int64, 0, samples)
	for i := 0; i < samples; i++ {
		// Sleep past outputClockPeriod so each sample arrives from an idle state.
		time.Sleep(outputClockPeriod + 12*time.Millisecond)
		sentAt := time.Now()
		conn.appendStreamOutput([]byte("sparse-line\r\n"))
		select {
		case gotAt := <-readReady:
			latenciesUs = append(latenciesUs, gotAt.Sub(sentAt).Microseconds())
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for sparse output read")
		}
	}
	slices.Sort(latenciesUs)
	p50 := latenciesUs[len(latenciesUs)/2]
	p95 := latenciesUs[(len(latenciesUs)*95)/100]
	p99 := latenciesUs[len(latenciesUs)-1]

	time.Sleep(3 * outputClockPeriod)
	idleQueued := len(m.clockWake)
	t.Logf("SPARSE_POST_IDLE_LATENCY samples=%d p50_us=%d p95_us=%d p99_us=%d idle_queued=%d",
		len(latenciesUs), p50, p95, p99, idleQueued)
	if idleQueued != 0 {
		t.Fatalf("expected 0 idle queued wakeups, got %d", idleQueued)
	}
}
