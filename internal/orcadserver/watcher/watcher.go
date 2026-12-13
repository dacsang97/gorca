// Package watcher drives Orca's native filesystem watcher sidecar.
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

const (
	subscriptionID = uint64(1)
	closeTimeout   = 5 * time.Second
	maxLineBytes   = 16 * 1024 * 1024
)

// Filter is the complete sidecar path filter and delivery configuration.
type Filter struct {
	Ignore                   []string
	IgnorePaths              []string
	IgnoreGlobs              []string
	Mode                     string
	Include                  []string
	IncludeDirectoryMetadata bool
	MaxEventsPerBatch        int
}

// EventKind identifies a filesystem event or a watcher condition.
type EventKind string

const (
	EventCreate   EventKind = "create"
	EventUpdate   EventKind = "update"
	EventDelete   EventKind = "delete"
	EventOverflow EventKind = "overflow"
	EventError    EventKind = "error"
)

// Event is emitted in sidecar order. IsDirectory is nil when directory metadata
// was not requested or the sidecar could not determine it.
type Event struct {
	Kind        EventKind
	Path        string
	IsDirectory *bool
	Err         error
}

// SidecarError preserves an error message received from the native sidecar.
type SidecarError struct {
	Op      string
	Message string
}

func (e *SidecarError) Error() string { return fmt.Sprintf("watcher %s: %s", e.Op, e.Message) }

// ProtocolError reports malformed or unsupported sidecar output.
type ProtocolError struct {
	Message string
}

func (e *ProtocolError) Error() string { return "watcher protocol: " + e.Message }

type hostMessage struct {
	Op       string         `json:"op"`
	ID       uint64         `json:"id,omitempty"`
	Dir      string         `json:"dir,omitempty"`
	Opts     *subscribeOpts `json:"opts,omitempty"`
	Delivery *deliveryOpts  `json:"delivery,omitempty"`
}

type subscribeOpts struct {
	Ignore      []string `json:"ignore,omitempty"`
	IgnorePaths []string `json:"ignorePaths,omitempty"`
	IgnoreGlobs []string `json:"ignoreGlobs,omitempty"`
	Mode        string   `json:"mode,omitempty"`
	Include     []string `json:"include,omitempty"`
}

type deliveryOpts struct {
	IncludeDirectoryMetadata bool `json:"includeDirectoryMetadata"`
	MaxEventsPerBatch        int  `json:"maxEventsPerBatch,omitempty"`
}

type sidecarMessage struct {
	Op      string         `json:"op"`
	ID      uint64         `json:"id"`
	Message string         `json:"message"`
	Events  []sidecarEvent `json:"events"`
	State   string         `json:"state"`
}

type sidecarEvent struct {
	Type        EventKind `json:"type"`
	Path        string    `json:"path"`
	IsDirectory *bool     `json:"isDirectory,omitempty"`
}

// Watcher owns one sidecar process and one native subscription.
type Watcher struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex

	events     chan Event
	batches    chan []Event
	control    chan sidecarMessage
	readerDone chan struct{}
	procDone   chan struct{}

	stderr  lockedBuffer
	procMu  sync.Mutex
	procErr error
	closing atomic.Bool

	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

// Open starts binary in watch mode, subscribes path with filter, and waits until
// the native watcher confirms that the subscription is active.
func Open(ctx context.Context, binary, path string, filter Filter) (*Watcher, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if binary == "" {
		return nil, errors.New("watcher binary is required")
	}
	if path == "" {
		return nil, errors.New("watcher path is required")
	}
	if filter.MaxEventsPerBatch < 0 {
		return nil, errors.New("watcher max events per batch cannot be negative")
	}
	if err := validateWatchRoot(path); err != nil {
		return nil, err
	}

	cmd := exec.Command(binary, "watch")
	orcad.HideConsoleWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("open watcher stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("open watcher stdout: %w", err)
	}
	w := &Watcher{
		cmd: cmd, stdin: stdin,
		events: make(chan Event, 256), batches: make(chan []Event, 128), control: make(chan sidecarMessage, 8),
		readerDone: make(chan struct{}), procDone: make(chan struct{}), closeDone: make(chan struct{}),
	}
	cmd.Stderr = &w.stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("start watcher: %w", err)
	}
	go w.read(stdout)
	go w.wait()

	request := hostMessage{
		Op: "subscribe", ID: subscriptionID, Dir: path,
		Opts: &subscribeOpts{
			Ignore: filter.Ignore, IgnorePaths: filter.IgnorePaths, IgnoreGlobs: filter.IgnoreGlobs,
			Mode: filter.Mode, Include: filter.Include,
		},
		Delivery: &deliveryOpts{
			IncludeDirectoryMetadata: filter.IncludeDirectoryMetadata,
			MaxEventsPerBatch:        filter.MaxEventsPerBatch,
		},
	}
	if err := w.send(request); err != nil {
		w.terminate()
		<-w.procDone
		return nil, fmt.Errorf("subscribe watcher: %w", err)
	}

	for {
		select {
		case message := <-w.control:
			if message.ID != subscriptionID {
				continue
			}
			switch message.Op {
			case "subscribe-started":
				continue
			case "subscribed":
				if done := ctx.Done(); done != nil {
					go func() {
						select {
						case <-done:
							_ = w.Close()
						case <-w.closeDone:
						}
					}()
				}
				return w, nil
			case "subscribe-failed":
				w.terminate()
				<-w.procDone
				return nil, &SidecarError{Op: message.Op, Message: message.Message}
			default:
				w.terminate()
				<-w.procDone
				return nil, &ProtocolError{Message: "unexpected response during subscribe: " + message.Op}
			}
		case <-ctx.Done():
			_ = w.send(hostMessage{Op: "cancel-subscribe", ID: subscriptionID})
			w.terminate()
			<-w.procDone
			return nil, ctx.Err()
		case <-w.readerDone:
			w.terminate()
			<-w.procDone
			return nil, w.exitError("watcher exited during subscribe")
		}
	}
}

// Events returns the ordered event stream. It closes after Close or process exit.
func (w *Watcher) Events() <-chan Event { return w.events }

// Batches returns coalesced sidecar batches (preserving atomic rename delete+create pairs).
func (w *Watcher) Batches() <-chan []Event { return w.batches }

// Close unsubscribes, closes the sidecar input, and waits for process exit. It is
// safe to call concurrently or more than once.
func (w *Watcher) Close() error {
	w.closing.Store(true)
	w.closeOnce.Do(func() { go w.close() })
	<-w.closeDone
	return w.closeErr
}

func (w *Watcher) close() {
	defer close(w.closeDone)
	if err := w.send(hostMessage{Op: "unsubscribe", ID: subscriptionID}); err != nil {
		select {
		case <-w.procDone:
			w.closeErr = w.exitError("watcher exited before unsubscribe")
		default:
			w.closeErr = fmt.Errorf("unsubscribe watcher: %w", err)
		}
		w.terminate()
		<-w.procDone
		return
	}

	timer := time.NewTimer(closeTimeout)
	defer timer.Stop()
	for {
		select {
		case message := <-w.control:
			if message.ID != subscriptionID {
				continue
			}
			switch message.Op {
			case "unsubscribed":
				_ = w.stdin.Close()
				select {
				case <-w.procDone:
					w.closeErr = w.processError()
				case <-timer.C:
					w.closeErr = errors.New("watcher did not exit after unsubscribe")
					w.terminate()
					<-w.procDone
				}
				return
			case "cancel-requires-restart":
				w.closeErr = &ProtocolError{Message: "sidecar requires restart after cancellation"}
				w.terminate()
				<-w.procDone
				return
			}
		case <-w.procDone:
			w.closeErr = w.exitError("watcher exited before unsubscribe")
			return
		case <-timer.C:
			w.closeErr = errors.New("watcher unsubscribe timed out")
			w.terminate()
			<-w.procDone
			return
		}
	}
}

func (w *Watcher) send(message hostMessage) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return json.NewEncoder(w.stdin).Encode(message)
}

func (w *Watcher) read(stdout io.Reader) {
	defer close(w.readerDone)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), maxLineBytes)
	for scanner.Scan() {
		var message sidecarMessage
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			w.emitCritical(Event{Kind: EventError, Err: &ProtocolError{Message: "decode stdout: " + err.Error()}})
			continue
		}
		switch message.Op {
		case "subscribe-started", "subscribed", "subscribe-failed", "unsubscribed", "cancel-requires-restart":
			w.control <- message
		case "events":
			if message.ID != subscriptionID {
				continue
			}
			batch := make([]Event, 0, len(message.Events))
			for _, event := range message.Events {
				if event.Type != EventCreate && event.Type != EventUpdate && event.Type != EventDelete {
					w.emitCritical(Event{Kind: EventError, Err: &ProtocolError{Message: "unknown event type: " + string(event.Type)}})
					continue
				}
				ev := Event{Kind: event.Type, Path: event.Path, IsDirectory: event.IsDirectory}
				batch = append(batch, ev)
				w.emit(ev)
			}
			if len(batch) > 0 {
				w.emitBatch(batch)
			}
		case "overflow":
			if message.ID == subscriptionID {
				w.emitCritical(Event{Kind: EventOverflow})
			}
		case "watch-error":
			if message.ID == subscriptionID {
				w.emitCritical(Event{Kind: EventError, Err: &SidecarError{Op: message.Op, Message: message.Message}})
			}
		case "delivery-health":
			// Delivery health is sidecar-wide supervision data, not a path event.
		default:
			w.emitCritical(Event{Kind: EventError, Err: &ProtocolError{Message: "unknown operation: " + message.Op}})
		}
	}
	if err := scanner.Err(); err != nil {
		w.emitCritical(Event{Kind: EventError, Err: fmt.Errorf("read watcher stdout: %w", err)})
	}
}

// A saturated consumer must see an overflow rather than silently miss paths.
func (w *Watcher) emit(event Event) {
	select {
	case w.events <- event:
	default:
		w.emitCritical(Event{Kind: EventOverflow})
	}
}

func (w *Watcher) emitBatch(batch []Event) {
	select {
	case w.batches <- batch:
	default:
		w.emitCriticalBatch([]Event{{Kind: EventOverflow}})
	}
}

func (w *Watcher) emitCriticalBatch(batch []Event) {
	select {
	case w.batches <- batch:
		return
	default:
	}
	select {
	case <-w.batches:
	default:
	}
	select {
	case w.batches <- batch:
	default:
	}
}

func (w *Watcher) emitCritical(event Event) {
	w.emitCriticalBatch([]Event{event})
	select {
	case w.events <- event:
		return
	default:
	}
	select {
	case <-w.events:
	default:
	}
	select {
	case w.events <- event:
	default:
	}
}

func (w *Watcher) wait() {
	<-w.readerDone
	err := w.cmd.Wait()
	w.procMu.Lock()
	w.procErr = err
	w.procMu.Unlock()
	if err != nil && !w.closing.Load() {
		w.emitCritical(Event{Kind: EventError, Err: w.exitError("watcher exited")})
	}
	close(w.events)
	close(w.batches)
	close(w.procDone)
}

func (w *Watcher) terminate() {
	_ = w.stdin.Close()
	if w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
}

func (w *Watcher) processError() error {
	w.procMu.Lock()
	defer w.procMu.Unlock()
	return w.procErr
}

func (w *Watcher) exitError(prefix string) error {
	err := w.processError()
	stderr := w.stderr.String()
	if stderr != "" {
		if err != nil {
			return fmt.Errorf("%s: %w: %s", prefix, err, stderr)
		}
		return fmt.Errorf("%s: %s", prefix, stderr)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", prefix, err)
	}
	return errors.New(prefix)
}

type lockedBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const max = 64 * 1024
	remaining := max - len(b.b)
	if remaining > 0 {
		if len(p) < remaining {
			remaining = len(p)
		}
		b.b = append(b.b, p[:remaining]...)
	}
	return len(p), nil
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.b)
}
