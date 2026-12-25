package orcadserver

import (
	"context"
	"sync"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

type rpcFlightCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	val     any
	rpcErr  *orcarpc.RPCError
}

// rpcFlightGroup coalesces concurrent identical read-only RPC computations so
// slow disk or Git passes do not stack when client polling timers retry, while
// still canceling the shared flight immediately if every waiting caller leaves.
type rpcFlightGroup struct {
	mu    sync.Mutex
	calls map[string]*rpcFlightCall
}

func (g *rpcFlightGroup) do(
	callerCtx context.Context,
	baseCtx context.Context,
	key string,
	fn func(context.Context) (any, *orcarpc.RPCError),
) (any, *orcarpc.RPCError, error) {
	if err := callerCtx.Err(); err != nil {
		return nil, nil, err
	}
	if baseCtx == nil {
		baseCtx = context.Background()
	}

	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*rpcFlightCall)
	}
	call, shared := g.calls[key]
	if shared {
		call.waiters++
		g.mu.Unlock()
	} else {
		flightCtx, flightCancel := context.WithCancel(baseCtx)
		call = &rpcFlightCall{
			done:    make(chan struct{}),
			cancel:  flightCancel,
			waiters: 1,
		}
		g.calls[key] = call
		g.mu.Unlock()

		go func() {
			val, rpcErr := fn(flightCtx)
			flightCancel()
			g.mu.Lock()
			call.val = val
			call.rpcErr = rpcErr
			if g.calls[key] == call {
				delete(g.calls, key)
			}
			close(call.done)
			g.mu.Unlock()
		}()
	}

	select {
	case <-call.done:
		return call.val, call.rpcErr, nil
	case <-callerCtx.Done():
		g.mu.Lock()
		call.waiters--
		cancelFlight := call.waiters <= 0
		if cancelFlight && g.calls[key] == call {
			delete(g.calls, key)
		}
		g.mu.Unlock()
		if cancelFlight {
			call.cancel()
		}
		return nil, nil, callerCtx.Err()
	}
}
