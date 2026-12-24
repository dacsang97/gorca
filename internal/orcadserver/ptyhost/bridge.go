package ptyhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	bridgeProtocolVersion = "pty-bridge-v1"
	maxBridgePayloadBytes = 16 * 1024 * 1024
	maxBridgeWriteChunk   = 64 * 1024

	kindCmdJSON        uint8 = 0x01
	kindCmdWrite       uint8 = 0x02
	kindCmdFencedWrite uint8 = 0x03

	kindEvtJSON uint8 = 0x81
	kindEvtData uint8 = 0x82
)

// BridgeSpawnRequest matches `SpawnRequest` in `native/orca-terminal-host/src/pty_session.rs`.
type BridgeSpawnRequest struct {
	PtyID              uint32      `json:"ptyId"`
	File               string      `json:"file"`
	Args               []string    `json:"args,omitempty"`
	CWD                string      `json:"cwd,omitempty"`
	Env                [][2]string `json:"env,omitempty"`
	Cols               uint16      `json:"cols"`
	Rows               uint16      `json:"rows"`
	ActiveProcessLimit *uint32     `json:"activeProcessLimit,omitempty"`
}

// BridgeSpawnResponse matches `SpawnResponse` in `native/orca-terminal-host/src/pty_session.rs`.
type BridgeSpawnResponse struct {
	PtyID            uint32  `json:"ptyId"`
	PID              uint32  `json:"pid"`
	PtsName          *string `json:"ptsName"`
	PIDStartIdentity *uint64 `json:"pidStartIdentity"`
	HasJob           bool    `json:"hasJob"`
}

// BridgeInspectResponse matches `InspectResponse` in `native/orca-terminal-host/src/pty_session.rs`.
type BridgeInspectResponse struct {
	PtyID             uint32   `json:"ptyId"`
	PID               *uint32  `json:"pid"`
	Alive             bool     `json:"alive"`
	FgPgid            *int32   `json:"fgPgid"`
	ForegroundProcess *string  `json:"foregroundProcess"`
	HasChildren       *bool    `json:"hasChildren"`
	TTY               *string  `json:"tty"`
	JobPIDs           []uint32 `json:"jobPids"`
}

// BridgePingResponse matches the `ping` reply from `orca-terminal-host 0.2.0+`.
type BridgePingResponse struct {
	Pong     bool   `json:"pong"`
	Protocol string `json:"protocol"`
	Version  string `json:"version"`
	PID      uint32 `json:"pid"`
}

// BridgeEvent represents an async JSON event (`exit` or `inputClosed`) from `orca-terminal-host`.
type BridgeEvent struct {
	Event    string  `json:"event"`
	PtyID    uint32  `json:"ptyId"`
	ExitCode uint32  `json:"exitCode"`
	Signal   *uint32 `json:"signal"`
	Reason   string  `json:"reason,omitempty"`
}

type bridgeReply struct {
	ok      bool
	payload json.RawMessage
	errMsg  string
}

// Bridge speaks the 5-byte length-prefixed `pty-bridge-v1` protocol over stdin/stdout pipes
// to a child `orca-terminal-host --pty-bridge` process.
type Bridge struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser

	writeMu sync.Mutex
	writer  *bufio.Writer

	pendMu  sync.Mutex
	pending map[uint64]chan bridgeReply
	nextID  atomic.Uint64

	onData  func(ptyID uint32, fgPgid int32, data []byte)
	onEvent func(evt BridgeEvent)

	closed   atomic.Bool
	done     chan struct{}
	waitDone chan error
}

// IsBridgeBinary probes `<binaryPath> --version` to detect `orca-terminal-host 0.2.0+` (`pty-bridge-v1`).
// Legacy `0.1.0` socket-daemon binaries reject `--version` with exit code 1.
func IsBridgeBinary(ctx context.Context, binaryPath string) bool {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, binaryPath, "--version")
	orcad.HideConsoleWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return false
	}
	line := strings.TrimSpace(out.String())
	if !strings.HasPrefix(line, "orca-terminal-host ") {
		return false
	}
	ver := strings.TrimSpace(strings.TrimPrefix(line, "orca-terminal-host "))
	return !strings.HasPrefix(ver, "0.1.")
}

// StartBridge launches `orca-terminal-host --pty-bridge` and verifies `ping` (`pty-bridge-v1`).
func StartBridge(
	ctx context.Context,
	binaryPath string,
	workDir string,
	onData func(ptyID uint32, fgPgid int32, data []byte),
	onEvent func(evt BridgeEvent),
) (*Bridge, BridgePingResponse, error) {
	cmd := exec.Command(binaryPath, "--pty-bridge")
	if workDir != "" {
		cmd.Dir = workDir
	}
	orcad.HideConsoleWindow(cmd)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, BridgePingResponse{}, fmt.Errorf("create pty-bridge stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, BridgePingResponse{}, fmt.Errorf("create pty-bridge stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err == nil {
		go func() { _, _ = io.Copy(io.Discard, stderrPipe) }()
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		return nil, BridgePingResponse{}, fmt.Errorf("start pty-bridge process: %w", err)
	}

	b := &Bridge{
		cmd:      cmd,
		stdin:    stdinPipe,
		stdout:   stdoutPipe,
		writer:   bufio.NewWriterSize(stdinPipe, 64*1024),
		pending:  make(map[uint64]chan bridgeReply),
		onData:   onData,
		onEvent:  onEvent,
		done:     make(chan struct{}),
		waitDone: make(chan error, 1),
	}
	go func() {
		b.waitDone <- cmd.Wait()
	}()
	go b.readLoop()

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pingRes, err := b.Ping(pingCtx)
	if err != nil {
		_ = b.Close()
		return nil, BridgePingResponse{}, fmt.Errorf("verify pty-bridge ping: %w", err)
	}
	if !pingRes.Pong || pingRes.Protocol != bridgeProtocolVersion {
		_ = b.Close()
		return nil, BridgePingResponse{}, fmt.Errorf("unexpected pty-bridge protocol %q", pingRes.Protocol)
	}
	return b, pingRes, nil
}

// Done closes when the child `orca-terminal-host` stdout pipe closes.
func (b *Bridge) Done() <-chan struct{} { return b.done }

func (b *Bridge) readLoop() {
	defer func() {
		b.closed.Store(true)
		close(b.done)
		b.pendMu.Lock()
		for id, ch := range b.pending {
			delete(b.pending, id)
			close(ch)
		}
		b.pendMu.Unlock()
	}()

	reader := bufio.NewReaderSize(b.stdout, 64*1024)
	var header [5]byte
	for {
		if _, err := io.ReadFull(reader, header[:]); err != nil {
			return
		}
		payloadLen := binary.BigEndian.Uint32(header[0:4])
		kind := header[4]
		if payloadLen > maxBridgePayloadBytes {
			return
		}
		payload := make([]byte, payloadLen)
		if _, err := io.ReadFull(reader, payload); err != nil {
			return
		}
		switch kind {
		case kindEvtData:
			if len(payload) < 8 {
				continue
			}
			ptyID := binary.BigEndian.Uint32(payload[0:4])
			fgPgid := int32(binary.BigEndian.Uint32(payload[4:8]))
			data := payload[8:]
			if b.onData != nil && len(data) > 0 {
				b.onData(ptyID, fgPgid, data)
			}
		case kindEvtJSON:
			var envelope struct {
				ID      *uint64         `json:"id"`
				OK      bool            `json:"ok"`
				Payload json.RawMessage `json:"payload"`
				Error   string          `json:"error"`
				Event   string          `json:"event"`
			}
			if json.Unmarshal(payload, &envelope) != nil {
				continue
			}
			if envelope.ID != nil {
				b.pendMu.Lock()
				ch := b.pending[*envelope.ID]
				delete(b.pending, *envelope.ID)
				b.pendMu.Unlock()
				if ch != nil {
					ch <- bridgeReply{
						ok:      envelope.OK,
						payload: envelope.Payload,
						errMsg:  envelope.Error,
					}
					close(ch)
				}
				continue
			}
			if envelope.Event != "" && b.onEvent != nil {
				var evt BridgeEvent
				if json.Unmarshal(payload, &evt) == nil {
					b.onEvent(evt)
				}
			}
		}
	}
}

func (b *Bridge) writeRawFrame(kind uint8, payload []byte) error {
	if len(payload) > maxBridgePayloadBytes {
		return fmt.Errorf("pty-bridge payload %d exceeds 16 MiB", len(payload))
	}
	if b.closed.Load() {
		return errors.New("pty-bridge closed")
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(payload)))
	hdr[4] = kind
	if _, err := b.writer.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := b.writer.Write(payload); err != nil {
			return err
		}
	}
	return b.writer.Flush()
}

func (b *Bridge) call(ctx context.Context, op string, fields map[string]any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := b.nextID.Add(1)
	body := make(map[string]any, len(fields)+2)
	for k, v := range fields {
		body[k] = v
	}
	body["id"] = id
	body["op"] = op
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}

	replyCh := make(chan bridgeReply, 1)
	b.pendMu.Lock()
	if b.closed.Load() {
		b.pendMu.Unlock()
		return errors.New("pty-bridge closed")
	}
	b.pending[id] = replyCh
	b.pendMu.Unlock()

	if err := b.writeRawFrame(kindCmdJSON, raw); err != nil {
		b.pendMu.Lock()
		delete(b.pending, id)
		b.pendMu.Unlock()
		return err
	}

	select {
	case <-ctx.Done():
		b.pendMu.Lock()
		delete(b.pending, id)
		b.pendMu.Unlock()
		return ctx.Err()
	case rep, ok := <-replyCh:
		if !ok {
			return errors.New("pty-bridge connection closed before reply")
		}
		if !rep.ok {
			msg := rep.errMsg
			if msg == "" {
				msg = "command failed"
			}
			return &RPCError{Method: op, Message: msg}
		}
		if out != nil && len(rep.payload) > 0 && string(rep.payload) != "null" {
			if err := json.Unmarshal(rep.payload, out); err != nil {
				return fmt.Errorf("decode pty-bridge %s reply: %w", op, err)
			}
		}
		return nil
	}
}

func (b *Bridge) Ping(ctx context.Context) (BridgePingResponse, error) {
	var out BridgePingResponse
	err := b.call(ctx, "ping", nil, &out)
	return out, err
}

func (b *Bridge) Spawn(ctx context.Context, req BridgeSpawnRequest) (BridgeSpawnResponse, error) {
	fields := map[string]any{
		"ptyId": req.PtyID,
		"file":  req.File,
		"cols":  req.Cols,
		"rows":  req.Rows,
	}
	if len(req.Args) > 0 {
		fields["args"] = req.Args
	}
	if req.CWD != "" {
		fields["cwd"] = req.CWD
	}
	if len(req.Env) > 0 {
		fields["env"] = req.Env
	}
	if req.ActiveProcessLimit != nil {
		fields["activeProcessLimit"] = *req.ActiveProcessLimit
	}
	var out BridgeSpawnResponse
	err := b.call(ctx, "spawn", fields, &out)
	return out, err
}

// Write streams raw input bytes to `ptyID` in <= 64 KiB `KIND_CMD_WRITE` frames.
func (b *Bridge) Write(ptyID uint32, data []byte) error {
	for len(data) > 0 {
		take := min(len(data), maxBridgeWriteChunk)
		buf := make([]byte, 4+take)
		binary.BigEndian.PutUint32(buf[0:4], ptyID)
		copy(buf[4:], data[:take])
		if err := b.writeRawFrame(kindCmdWrite, buf); err != nil {
			return err
		}
		data = data[take:]
	}
	return nil
}

// WriteFenced streams raw input bytes to `ptyID` guarded by `expectedFgPgid` (`KIND_CMD_FENCED_WRITE`).
func (b *Bridge) WriteFenced(ptyID uint32, expectedFgPgid int32, data []byte) error {
	for len(data) > 0 {
		take := min(len(data), maxBridgeWriteChunk)
		buf := make([]byte, 8+take)
		binary.BigEndian.PutUint32(buf[0:4], ptyID)
		binary.BigEndian.PutUint32(buf[4:8], uint32(expectedFgPgid))
		copy(buf[8:], data[:take])
		if err := b.writeRawFrame(kindCmdFencedWrite, buf); err != nil {
			return err
		}
		data = data[take:]
	}
	return nil
}

func (b *Bridge) Resize(ctx context.Context, ptyID uint32, cols, rows uint16) error {
	return b.call(ctx, "resize", map[string]any{"ptyId": ptyID, "cols": cols, "rows": rows}, nil)
}

func (b *Bridge) Inspect(ctx context.Context, ptyID uint32) (BridgeInspectResponse, error) {
	var out BridgeInspectResponse
	err := b.call(ctx, "inspect", map[string]any{"ptyId": ptyID}, &out)
	return out, err
}

func (b *Bridge) Kill(ctx context.Context, ptyID uint32, sig string) error {
	fields := map[string]any{"ptyId": ptyID}
	if sig != "" {
		fields["signal"] = sig
	}
	return b.call(ctx, "kill", fields, nil)
}

func (b *Bridge) Dispose(ctx context.Context, ptyID uint32) error {
	return b.call(ctx, "dispose", map[string]any{"ptyId": ptyID}, nil)
}

func (b *Bridge) Clear(ctx context.Context, ptyID uint32) error {
	return b.call(ctx, "clear", map[string]any{"ptyId": ptyID}, nil)
}

func (b *Bridge) Shutdown(ctx context.Context) error {
	err := b.call(ctx, "shutdown", nil, nil)
	_ = b.Close()
	return err
}

func (b *Bridge) Close() error {
	b.closed.Store(true)
	_ = b.stdin.Close()
	select {
	case <-b.waitDone:
	case <-time.After(1500 * time.Millisecond):
		if b.cmd != nil && b.cmd.Process != nil {
			_ = b.cmd.Process.Kill()
		}
		<-b.waitDone
	}
	_ = b.stdout.Close()
	return nil
}
