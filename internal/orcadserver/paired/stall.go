package paired

import (
	"maps"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// DiagFunc receives connection diagnostics: a log category and fields free of payloads.
type DiagFunc func(category string, fields map[string]any)

// connPeer describes where a connection came from, for its diagnostics.
type connPeer struct {
	addr   string
	source string // ClassifyRemoteAddr class: loopback, lan, tailnet, ...
	diag   DiagFunc
}

// logLifecycle writes one `paired_connection` line, so lag reports can be matched with
// reconnects and with how much traffic the connection carried.
func (c *Connection) logLifecycle(event string, extra map[string]any) {
	if c.diag == nil {
		return
	}
	p := c.Principal()
	fields := map[string]any{"event": event, "deviceId": p.DeviceID, "scope": p.Scope, "source": c.source}
	maps.Copy(fields, extra)
	c.diag("paired_connection", fields)
}

// StallKind names a place where a paired connection can fall behind. Typing in a remote
// terminal lags when a frame waits in any of them.
type StallKind string

const (
	// StallDispatch: the read loop spent this long on one frame; frames behind it waited.
	StallDispatch StallKind = "dispatch"
	// StallRPCQueue: the read loop waited for one of the connection's RPC slots.
	StallRPCQueue StallKind = "rpc_queue"
	// StallRPC: one RPC handler ran this long.
	StallRPC StallKind = "rpc"
	// StallPTYWrite: writing terminal input to the terminal host took this long.
	StallPTYWrite StallKind = "pty_write"
	// StallSendQueue: an outbound frame waited this long for the connection's single writer.
	StallSendQueue StallKind = "send_queue"
	// StallWrite: writing one frame to the socket took this long (congested or slow network).
	StallWrite StallKind = "write"
	// StallOutputCredit: terminal output waited this long for the client to acknowledge earlier output.
	StallOutputCredit StallKind = "output_credit"
	// StallPing: a heartbeat ping took this long to come back.
	StallPing StallKind = "ping"
)

// Stalled reports whether d is long enough to record for this kind.
func (k StallKind) Stalled(d time.Duration) bool {
	switch k {
	case StallRPC, StallPing:
		return d >= time.Second
	case StallOutputCredit:
		return d >= 500*time.Millisecond
	default:
		return d >= 200*time.Millisecond
	}
}

// ObserveStall records d when it is a stall for kind. Summaries are logged as
// `paired_stall` lines, rate-limited per kind. A nil Connection ignores it.
func (c *Connection) ObserveStall(kind StallKind, d time.Duration, detail string) {
	if c == nil || c.stalls == nil || !kind.Stalled(d) {
		return
	}
	c.stalls.Observe(string(kind), d, detail)
}

func (c *Connection) reportStall(kind string, s orcarpc.StallSummary) {
	p := c.Principal()
	c.diag("paired_stall", map[string]any{
		"deviceId":      p.DeviceID,
		"scope":         p.Scope,
		"source":        c.source,
		"kind":          kind,
		"count":         s.Count,
		"maxMs":         s.Max.Milliseconds(),
		"totalMs":       s.Total.Milliseconds(),
		"windowMs":      s.Window.Milliseconds(),
		"detail":        s.Detail,
		"queued":        len(c.writes),
		"queuedControl": len(c.controlWrites),
	})
}
