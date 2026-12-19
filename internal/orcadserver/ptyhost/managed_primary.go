package ptyhost

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

const managedPrimaryIdleTTL = time.Minute

var errPrimaryIdle = errors.New("no active PTY session (primary worker is idle)")

// managedPrimary keeps the current worker replaceable without interrupting
// the event stream or routing for terminals on draining generations.
type managedPrimary struct {
	parent                        *Client
	current                       atomic.Pointer[Client]
	gate                          chan struct{} // serializes create, inventory and retirement of the primary
	forwarders                    sync.WaitGroup
	ctx                           context.Context
	cancel                        context.CancelFunc
	dir, worker, binary, endpoint string
	idleSince                     time.Time
	retired                       Identity // reuse the endpoint only after this exact process has exited
}

func newManagedClient(current *Client, dir, worker, binary string, older []*drainingHost, owners map[string]*Client) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{done: make(chan struct{}), draining: &drainingHosts{
		hosts: older, owners: owners, events: make(chan StreamFrame),
	}}
	m := &managedPrimary{
		parent: c, gate: make(chan struct{}, 1), ctx: ctx, cancel: cancel,
		dir: dir, worker: worker, binary: binary, endpoint: current.endpoint,
	}
	c.managed = m
	m.current.Store(current)
	m.forward(current, nil)
	for _, old := range older {
		m.forward(old.Client, old)
		go old.retireWhenIdle()
	}
	go m.watchIdle()
	return c
}

func (m *managedPrimary) acquire(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.ctx.Done():
		return m.ctx.Err()
	case m.gate <- struct{}{}:
		if m.ctx.Err() != nil {
			m.release()
			return m.ctx.Err()
		}
		return nil
	}
}

func (m *managedPrimary) release() { <-m.gate }

func (m *managedPrimary) forward(client *Client, old *drainingHost) {
	m.forwarders.Go(func() {
		for frame := range client.events {
			select {
			case m.parent.draining.events <- frame:
			case <-m.parent.done:
				return
			}
			if old != nil && (frame.Event.Event == "exit" || frame.Event.Event == "overflow") {
				old.checkIdle()
			}
		}
		if old != nil {
			old.checkIdle()
		}
	})
}

func (m *managedPrimary) list(ctx context.Context, out any) error {
	if err := m.acquire(ctx); err != nil {
		return err
	}
	defer m.release()
	if current := m.current.Load(); current != nil {
		return current.Call(ctx, "listSessions", struct{}{}, out)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(`{"sessions":[],"liveRelays":0,"runningRelays":0}`), out)
}

func (m *managedPrimary) create(ctx context.Context, request CreateRequest) (CreateResult, error) {
	if err := m.acquire(ctx); err != nil {
		return CreateResult{}, err
	}
	defer m.release()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	m.idleSince = time.Time{}
	current := m.current.Load()
	if current == nil {
		if err := m.waitRetired(ctx); err != nil {
			return CreateResult{}, err
		}
		var err error
		current, err = startSingle(ctx, m.worker, m.binary, m.dir, true)
		if err != nil {
			return CreateResult{}, err
		}
		m.current.Store(current)
		m.forward(current, nil)
	}
	return current.CreateOrAttach(ctx, request)
}

func (m *managedPrimary) waitRetired(ctx context.Context) error {
	if m.retired.PID == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, retirementTimeout)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		alive, unverified := checkPidRecordStillAlive(m.retired, int64(math.Round(m.retired.StartedAtMS)))
		if !alive && !unverified && !daemonEndpointListening(ctx, m.endpoint) {
			m.retired = Identity{}
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (m *managedPrimary) watchIdle() {
	ticker := time.NewTicker(managedPrimaryIdleTTL / 4)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case now := <-ticker.C:
			ctx, cancel := context.WithTimeout(m.ctx, hostProbeTimeout)
			m.checkIdle(ctx, now)
			cancel()
		}
	}
}

func (m *managedPrimary) checkIdle(ctx context.Context, now time.Time) {
	if err := m.acquire(ctx); err != nil {
		return
	}
	defer m.release()
	current := m.current.Load()
	if current == nil {
		return
	}
	list, err := current.ListSessions(ctx)
	if err != nil || len(list.Sessions) != 0 || list.LiveRelays != 0 || list.RunningRelays != 0 {
		m.idleSince = time.Time{}
		return
	}
	if m.idleSince.IsZero() {
		m.idleSince = now
	} else if now.Sub(m.idleSince) >= managedPrimaryIdleTTL {
		_, _ = m.retire(ctx, current, current.identity)
	}
}

// Call under gate. The worker makes the final no-live-sessions decision
// atomically. Only an acknowledged retirement permits a later replacement.
func (m *managedPrimary) retire(ctx context.Context, current *Client, expected Identity) (bool, error) {
	retired, err := current.RetireIdle(ctx, expected)
	if err == nil && retired {
		m.retired = current.identity
		m.current.Store(nil)
		_ = current.Close()
	}
	return retired, err
}

func (m *managedPrimary) close() error {
	m.cancel()
	m.gate <- struct{}{}
	defer m.release()
	var err error
	if current := m.current.Load(); current != nil {
		err = current.Close()
	} else {
		// The next Orcad must not discover a worker that has acknowledged
		// idle retirement but is still closing its endpoint.
		err = m.waitRetired(context.Background())
	}
	for _, old := range m.parent.draining.hosts {
		_ = old.Close()
	}
	m.forwarders.Wait()
	close(m.parent.draining.events)
	return err
}
