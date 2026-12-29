// Package localrpc serves Orca's authenticated local NDJSON owner transport.
package localrpc

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	maxConcurrentConnections = 64
	maxTailnetStreams        = 16 // leave capacity for normal owner RPCs
	idleReadTimeout          = 30 * time.Second
	writeTimeout             = 15 * time.Second
	keepaliveInterval        = 10 * time.Second
)

// ExpectedRuntimeSource matches upstream `ExpectedRuntimeSourceSchema` (`{sourceId, runtimeId}`).
type ExpectedRuntimeSource struct {
	SourceID  string `json:"sourceId,omitempty"`
	RuntimeID string `json:"runtimeId,omitempty"`
}

// Request is the decoded RPC request with the owner credential removed.
type Request struct {
	ID                    string                 `json:"id"`
	Method                string                 `json:"method"`
	Params                json.RawMessage        `json:"params"`
	ExecutionHost         json.RawMessage        `json:"executionHost"`
	DeviceToken           string                 `json:"deviceToken,omitempty"`
	ExpectedRuntimeSource *ExpectedRuntimeSource `json:"expectedRuntimeSource,omitempty"`
	orcarpc.OrchestrationEnvelope
}

type Dispatch func(context.Context, Request) (any, *orcarpc.RPCError)

// AfterReply releases or commits a local reservation once the response was written or failed.
type AfterReply struct {
	Result any
	Finish func(delivered bool)
}

// Serve owns listener until ctx is canceled or Accept fails. Supports multiple
// sequential NDJSON requests per connection (used by Orca CLI status+call pipelines)
// and emits {"_keepalive":true} frames during long-running calls.
func Serve(ctx context.Context, listener net.Listener, runtimeID, token string, dispatch Dispatch) error {
	return ServeWithTailnet(ctx, listener, runtimeID, token, dispatch, nil)
}

// ServeWithTailnet also lets the authenticated owner upgrade a connection to
// a TCP stream dialed by the runtime's embedded Tailscale node.
func ServeWithTailnet(ctx context.Context, listener net.Listener, runtimeID, token string, dispatch Dispatch, dial func(context.Context, string) (net.Conn, error)) error {
	defer listener.Close()
	if token == "" || runtimeID == "" || dispatch == nil {
		return errors.New("local RPC requires a runtime identity, token and dispatcher")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()

	sem := make(chan struct{}, maxConcurrentConnections)
	var tailnetSlots chan struct{}
	if dial != nil {
		tailnetSlots = make(chan struct{}, maxTailnetStreams)
	}
	var connections sync.WaitGroup
	defer func() {
		cancel()
		connections.Wait()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case sem <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		connections.Go(func() {
			defer func() { <-sem }()
			serveConn(ctx, conn, runtimeID, token, dispatch, dial, tailnetSlots)
		})
	}
}

func serveConn(ctx context.Context, conn net.Conn, runtimeID, token string, dispatch Dispatch, dial func(context.Context, string) (net.Conn, error), tailnetSlots chan struct{}) {
	defer conn.Close()
	// Who is on the other end, read once from the kernel at accept and kept for this connection:
	// never looked up again, never changed while it is open.
	ctx = withPeer(ctx, peerOfConn(conn))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	var writeMu sync.Mutex
	writeLine := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
			return err
		}
		return json.NewEncoder(conn).Encode(v)
	}

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), orcarpc.MaxLocalFrameBytes)

	for {
		if conn.SetReadDeadline(time.Now().Add(idleReadTimeout)) != nil {
			return
		}
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil && !errors.Is(err, net.ErrClosed) {
				var netErr net.Error
				if errors.As(err, &netErr) && netErr.Timeout() {
					return
				}
				_ = writeLine(orcarpc.Response{
					ID:    "unknown",
					Meta:  &orcarpc.EnvelopeMeta{RuntimeID: runtimeID},
					Error: &orcarpc.RPCError{Code: "request_too_large", Message: "RPC request exceeds the maximum size"},
				})
			}
			return
		}
		raw := scanner.Bytes()
		if len(raw) == 0 {
			continue
		}

		var envelope struct {
			Request
			AuthToken string `json:"authToken"`
		}
		res := orcarpc.Response{ID: "unknown", Meta: &orcarpc.EnvelopeMeta{RuntimeID: runtimeID}}
		fail := func(code, message string) { res.Error = &orcarpc.RPCError{Code: code, Message: message} }
		var finish func(bool)

		switch {
		case json.Unmarshal(raw, &envelope) != nil:
			fail("bad_request", "Invalid JSON request")
		case envelope.ID == "":
			fail("bad_request", "Missing request id")
		default:
			res.ID = envelope.ID
			switch {
			case envelope.Method == "":
				fail("bad_request", "Missing RPC method")
			case envelope.AuthToken == "":
				fail("unauthorized", "Missing auth token")
			case subtle.ConstantTimeCompare([]byte(token), []byte(envelope.AuthToken)) != 1:
				fail("unauthorized", "Invalid auth token")
			case envelope.Method == orcarpc.TailnetDialMethod && dial != nil:
				var address string
				if json.Unmarshal(envelope.Params, &address) != nil {
					fail("invalid_argument", "Expected an address")
					break
				}
				select {
				case tailnetSlots <- struct{}{}:
				default:
					fail("tailnet_busy", "Too many embedded Tailscale streams")
				}
				if res.Error != nil {
					break
				}
				callCtx, callCancel := context.WithTimeout(ctx, 8*time.Second)
				remote, err := dial(callCtx, address)
				callCancel()
				if err != nil {
					<-tailnetSlots
					fail("tailnet_dial_failed", err.Error())
					break
				}
				defer func() { <-tailnetSlots }()
				defer remote.Close()
				res.OK = true
				// The client waits for this acknowledgement before writing any TCP data.
				if writeLine(res) == nil && conn.SetDeadline(time.Time{}) == nil {
					bridge(ctx, conn, remote, writeTimeout)
				}
				return
			default:
				if conn.SetReadDeadline(time.Time{}) != nil {
					return
				}
				callCtx, callCancel := context.WithCancel(ctx)
				kaDone := make(chan struct{})
				go func() {
					defer close(kaDone)
					ticker := time.NewTicker(keepaliveInterval)
					defer ticker.Stop()
					for {
						select {
						case <-callCtx.Done():
							return
						case <-ticker.C:
							if writeLine(map[string]bool{"_keepalive": true}) != nil {
								callCancel()
								return
							}
						}
					}
				}()

				result, rpcErr := dispatch(callCtx, envelope.Request)
				callCancel()
				<-kaDone

				if reply, ok := result.(AfterReply); ok {
					result, finish = reply.Result, reply.Finish
				}
				if rpcErr != nil {
					res.Error = rpcErr
				} else if encoded, err := json.Marshal(result); err == nil {
					res.Result = encoded
					res.OK = true
				} else {
					fail("internal_error", "Could not encode RPC result")
				}
			}
		}

		err := writeLine(res)
		if finish != nil {
			finish(err == nil && res.OK)
		}
		if err != nil {
			return
		}
		if res.Error != nil && (res.Error.Code == "unauthorized" || res.Error.Code == "bad_request") {
			return
		}
	}
}

type tunnelWriter struct {
	conn    net.Conn
	timeout time.Duration
}

func (w tunnelWriter) Write(p []byte) (int, error) {
	if err := w.conn.SetWriteDeadline(time.Now().Add(w.timeout)); err != nil {
		return 0, err
	}
	return w.conn.Write(p)
}

func bridge(ctx context.Context, local, remote net.Conn, timeout time.Duration) {
	closeBoth := func() {
		_ = local.Close()
		_ = remote.Close()
	}
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(tunnelWriter{remote, timeout}, local)
		closeBoth()
		close(done)
	}()
	_, _ = io.Copy(tunnelWriter{local, timeout}, remote)
	closeBoth()
	<-done
}
