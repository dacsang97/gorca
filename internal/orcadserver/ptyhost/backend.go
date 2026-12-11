package ptyhost

import (
	"context"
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
