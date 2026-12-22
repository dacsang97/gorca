package ptyhost

import (
	"context"
	"sync"
)

// PTYBackend abstracts low-level OS PTY lifecycle operations used by daemonWorker.
// Both the in-process pure-Go native backend and the legacy external `Bridge`
// implement this interface.
type PTYBackend interface {
	Done() <-chan struct{}
	Spawn(ctx context.Context, req BridgeSpawnRequest) (BridgeSpawnResponse, error)
	Write(ptyID uint32, data []byte) error
	// WriteFenced drops a reply when the sampled foreground process group no longer owns the PTY.
	WriteFenced(ptyID uint32, expectedFgPgid int32, data []byte) error
	Resize(ctx context.Context, ptyID uint32, cols, rows uint16) error
	Clear(ctx context.Context, ptyID uint32) error
	Inspect(ctx context.Context, ptyID uint32) (BridgeInspectResponse, error)
	Dispose(ctx context.Context, ptyID uint32) error
	Shutdown(ctx context.Context) error
}

// NativePTYBinarySentinel selects the in-process pure-Go PTY backend explicitly.
const NativePTYBinarySentinel = "native"

// NativePTYBackend owns the in-process session registry. The session handles
// and disposal protocol are specific to Unix PTYs or Windows ConPTY.
type NativePTYBackend struct {
	onData  func(ptyID uint32, fgPgid int32, data []byte)
	onEvent func(evt BridgeEvent)

	mu       sync.Mutex
	sessions map[uint32]*nativePTYSession
	closed   bool
	done     chan struct{}
}

// NewNativePTYBackend constructs an in-process PTY backend.
func NewNativePTYBackend(onData func(ptyID uint32, fgPgid int32, data []byte), onEvent func(evt BridgeEvent)) *NativePTYBackend {
	return &NativePTYBackend{
		onData:   onData,
		onEvent:  onEvent,
		sessions: make(map[uint32]*nativePTYSession),
		done:     make(chan struct{}),
	}
}

func (b *NativePTYBackend) Done() <-chan struct{} { return b.done }

func (b *NativePTYBackend) session(ptyID uint32) *nativePTYSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessions[ptyID]
}

func (b *NativePTYBackend) Shutdown(ctx context.Context) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	ids := make([]uint32, 0, len(b.sessions))
	for id := range b.sessions {
		ids = append(ids, id)
	}
	b.mu.Unlock()

	for _, id := range ids {
		_ = b.Dispose(ctx, id)
	}
	close(b.done)
	return nil
}

// startPTYBackend selects the in-process pure-Go PTY backend when no external
// ptyBinary is provided (or when ptyBinary == NativePTYBinarySentinel), and
// uses the external `pty-bridge-v1` Bridge when a caller passes an explicit
// bridge executable path.
func startPTYBackend(
	ctx context.Context,
	ptyBinary string,
	workDir string,
	onData func(ptyID uint32, fgPgid int32, data []byte),
	onEvent func(evt BridgeEvent),
) (PTYBackend, error) {
	if ptyBinary != "" && ptyBinary != NativePTYBinarySentinel {
		b, _, err := StartBridge(ctx, ptyBinary, workDir, onData, onEvent)
		if err != nil {
			return nil, err
		}
		return b, nil
	}
	return NewNativePTYBackend(onData, onEvent), nil
}
