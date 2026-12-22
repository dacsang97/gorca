package watcher

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// Subscription is one multiplexed watch stream on a SharedSidecar.
type Subscription struct {
	id      uint64
	sidecar *SharedSidecar
	path    string
	filter  Filter
	backend string // set before Subscribe returns
	batches chan []Event
	done    chan struct{}

	closeOnce sync.Once
	closed    atomic.Bool
}

// Batches returns coalesced filesystem event batches for this subscription.
func (s *Subscription) Batches() <-chan []Event { return s.batches }

// Backend names what reports the changes, for diagnostics.
func (s *Subscription) Backend() string { return s.backend }

// Close unsubscribes this subscription from the shared sidecar without disturbing other watchers.
func (s *Subscription) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		close(s.done)
		s.sidecar.unsubscribe(s.id)
	})
	return nil
}

func (s *Subscription) closeOnContext(ctx context.Context) {
	if done := ctx.Done(); done != nil {
		go func() {
			select {
			case <-done:
				_ = s.Close()
			case <-s.done:
			}
		}()
	}
}

// Native backends own the batch channel and stop on sub.done. On saturation,
// replace the oldest batch with an overflow marker so the consumer can rescan.
func deliverNativeBatch(sub *Subscription, batch []Event) {
	if sub.closed.Load() {
		return
	}
	select {
	case sub.batches <- batch:
		return
	case <-sub.done:
		return
	default:
	}
	select {
	case <-sub.batches:
	default:
	}
	select {
	case sub.batches <- []Event{{Kind: EventOverflow, Path: sub.path}}:
	case <-sub.done:
	default:
	}
}

type pendingSub struct {
	ch       chan error
	canceled atomic.Bool
}

// SharedSidecar multiplexes many filesystem watch subscriptions over a single native sidecar process.
// It never sends cancel-subscribe (avoiding sidecar-wide restarts), ignores benign unsubscribe-failed
// replies, and automatically restarts + emits EventOverflow to active subscribers on crash.
type SharedSidecar struct {
	binary string
	nextID atomic.Uint64

	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex
	subs    map[uint64]*Subscription
	pending map[uint64]*pendingSub
	closed  bool
	stopCh  chan struct{}
}

// NewSharedSidecar constructs a lazy SharedSidecar for binary.
func NewSharedSidecar(binary string) *SharedSidecar {
	return &SharedSidecar{
		binary:  binary,
		subs:    make(map[uint64]*Subscription),
		pending: make(map[uint64]*pendingSub),
		stopCh:  make(chan struct{}),
	}
}

// Close shuts down the shared sidecar process and closes all active subscriptions.
func (s *SharedSidecar) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.stopCh)
	stdin := s.stdin
	cmd := s.cmd
	s.stdin = nil
	s.cmd = nil
	subs := make([]*Subscription, 0, len(s.subs))
	for id, sub := range s.subs {
		subs = append(subs, sub)
		delete(s.subs, id)
	}
	for id, p := range s.pending {
		select {
		case p.ch <- errors.New("shared sidecar closed"):
		default:
		}
		delete(s.pending, id)
	}
	s.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	for _, sub := range subs {
		if s.isNative() {
			// The native worker stops on done and owns its batches channel.
			_ = sub.Close()
			continue
		}
		sub.closed.Store(true)
		close(sub.batches)
	}
	return nil
}

func (s *SharedSidecar) isNative() bool {
	return s != nil && (s.binary == "" || s.binary == NativeWatcherSentinel)
}

// Subscribe opens a multiplexed subscription on the shared sidecar (or in-process pure-Go watcher).
func (s *SharedSidecar) Subscribe(ctx context.Context, path string, filter Filter) (*Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil {
		return nil, errors.New("shared sidecar is nil")
	}
	if err := validateSubscription(path, filter); err != nil {
		return nil, err
	}

	native := s.isNative()
	if !native {
		if err := s.ensureStarted(); err != nil {
			return nil, err
		}
	}

	id := s.nextID.Add(1)
	sub := &Subscription{
		id:      id,
		sidecar: s,
		path:    path,
		filter:  filter,
		backend: "sidecar",
		batches: make(chan []Event, 128),
		done:    make(chan struct{}),
	}
	var pend *pendingSub
	if !native {
		pend = &pendingSub{ch: make(chan error, 1)}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("shared sidecar closed")
	}
	s.subs[id] = sub
	if !native {
		s.pending[id] = pend
	}
	s.mu.Unlock()

	if native {
		if err := startNativeSubscription(ctx, sub); err != nil {
			_ = sub.Close()
			close(sub.batches)
			return nil, err
		}
		sub.closeOnContext(ctx)
		return sub, nil
	}

	req := buildSubscribeMessage(id, path, filter)
	if err := s.send(req); err != nil {
		s.mu.Lock()
		delete(s.subs, id)
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, fmt.Errorf("subscribe watcher: %w", err)
	}

	select {
	case err := <-pend.ch:
		if err != nil {
			s.mu.Lock()
			delete(s.subs, id)
			s.mu.Unlock()
			return nil, err
		}
		sub.closeOnContext(ctx)
		return sub, nil
	case <-ctx.Done():
		// Never send cancel-subscribe on the shared sidecar; mark canceled so the reader
		// sends a clean unsubscribe once subscribe completes.
		pend.canceled.Store(true)
		s.mu.Lock()
		delete(s.subs, id)
		s.mu.Unlock()
		return nil, ctx.Err()
	}
}

func buildSubscribeMessage(id uint64, path string, filter Filter) hostMessage {
	return hostMessage{
		Op: "subscribe", ID: id, Dir: path,
		Opts: &subscribeOpts{
			Ignore: filter.Ignore, IgnorePaths: filter.IgnorePaths, IgnoreGlobs: filter.IgnoreGlobs,
			Mode: filter.Mode, Include: filter.Include,
		},
		Delivery: &deliveryOpts{
			IncludeDirectoryMetadata: filter.IncludeDirectoryMetadata,
			MaxEventsPerBatch:        filter.MaxEventsPerBatch,
		},
	}
}

func (s *SharedSidecar) ensureStarted() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("shared sidecar closed")
	}
	if s.cmd != nil && s.stdin != nil {
		return nil
	}
	return s.startProcessLocked()
}

func (s *SharedSidecar) startProcessLocked() error {
	cmd := exec.Command(s.binary, "watch")
	orcad.HideConsoleWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open watcher stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("open watcher stdout: %w", err)
	}
	var stderr lockedBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("start watcher: %w", err)
	}
	s.cmd = cmd
	s.stdin = stdin
	go s.readLoop(cmd, stdout)
	return nil
}

func (s *SharedSidecar) send(msg hostMessage) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	stdin := s.stdin
	s.mu.Unlock()
	if stdin == nil {
		return errors.New("shared sidecar stdin unavailable")
	}
	_, err = stdin.Write(raw)
	return err
}

func (s *SharedSidecar) unsubscribe(id uint64) {
	s.mu.Lock()
	sub, ok := s.subs[id]
	delete(s.subs, id)
	closed := s.closed
	s.mu.Unlock()
	if s.isNative() {
		return
	}
	if ok && sub != nil {
		close(sub.batches)
	}
	if !closed {
		_ = s.send(hostMessage{Op: "unsubscribe", ID: id})
	}
}

func (s *SharedSidecar) readLoop(cmd *exec.Cmd, stdout io.ReadCloser) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), maxLineBytes)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var msg sidecarMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		switch msg.Op {
		case "subscribe-started", "unsubscribed", "unsubscribe-failed":
			continue
		case "subscribed":
			s.mu.Lock()
			p := s.pending[msg.ID]
			delete(s.pending, msg.ID)
			s.mu.Unlock()
			if p != nil {
				if p.canceled.Load() {
					_ = s.send(hostMessage{Op: "unsubscribe", ID: msg.ID})
				} else {
					select {
					case p.ch <- nil:
					default:
					}
				}
			}
		case "subscribe-failed":
			s.mu.Lock()
			p := s.pending[msg.ID]
			delete(s.pending, msg.ID)
			s.mu.Unlock()
			if p != nil {
				select {
				case p.ch <- &SidecarError{Op: msg.Op, Message: msg.Message}:
				default:
				}
			}
		case "events":
			if len(msg.Events) == 0 {
				continue
			}
			batch := make([]Event, 0, len(msg.Events))
			for _, ev := range msg.Events {
				batch = append(batch, Event{
					Kind:        ev.Type,
					Path:        ev.Path,
					IsDirectory: ev.IsDirectory,
				})
			}
			s.deliverBatch(msg.ID, batch)
		case "overflow":
			s.deliverBatch(msg.ID, []Event{{Kind: EventOverflow}})
		}
	}
	_ = stdout.Close()
	_ = cmd.Wait()

	// Unexpected sidecar exit: fail pending subscribes, restart, re-subscribe active watchers, and emit EventOverflow.
	s.mu.Lock()
	if s.closed || s.cmd != cmd {
		s.mu.Unlock()
		return
	}
	s.cmd = nil
	s.stdin = nil
	for id, p := range s.pending {
		select {
		case p.ch <- errors.New("shared sidecar exited during subscribe"):
		default:
		}
		delete(s.pending, id)
	}
	active := make([]*Subscription, 0, len(s.subs))
	for _, sub := range s.subs {
		active = append(active, sub)
	}
	s.mu.Unlock()

	if len(active) == 0 {
		return
	}
	select {
	case <-s.stopCh:
		return
	case <-time.After(150 * time.Millisecond):
	}
	if err := s.ensureStarted(); err != nil {
		return
	}
	for _, sub := range active {
		if sub.closed.Load() {
			continue
		}
		_ = s.send(buildSubscribeMessage(sub.id, sub.path, sub.filter))
		s.deliverBatch(sub.id, []Event{{Kind: EventOverflow, Path: sub.path}})
	}
}

func (s *SharedSidecar) deliverBatch(id uint64, batch []Event) {
	s.mu.Lock()
	sub := s.subs[id]
	if sub == nil || sub.closed.Load() {
		s.mu.Unlock()
		return
	}
	select {
	case sub.batches <- batch:
	default:
		// Channel full: drop oldest and enqueue overflow marker.
		select {
		case <-sub.batches:
		default:
		}
		select {
		case sub.batches <- []Event{{Kind: EventOverflow, Path: sub.path}}:
		default:
		}
	}
	s.mu.Unlock()
}
