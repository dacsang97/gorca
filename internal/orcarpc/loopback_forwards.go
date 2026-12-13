package orcarpc

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"
)

const loopbackForwardOpenTimeout = 20 * time.Second

// LoopbackForwards forwards this computer's loopback ports onto a paired
// server's loopback on demand, so a link the server's agent prints, such as
// http://localhost:3000, opens here. Forwards last as long as the connection.
type LoopbackForwards struct {
	env       ResolvedRemoteEnvironment
	supported bool

	openMu sync.Mutex // serializes the tunnel's start

	mu       sync.Mutex
	forwards map[string]*LoopbackForward
	sess     *PortForwardSession
	closed   bool
}

// LoopbackForward is one server port's forward, pending until done closes.
type LoopbackForward struct {
	done      chan struct{}
	localPort int
	err       error
}

func newLoopbackForwards(env ResolvedRemoteEnvironment, capabilities []string) *LoopbackForwards {
	return &LoopbackForwards{
		env:       env,
		supported: slices.Contains(capabilities, "network.portForward.v1"),
		forwards:  make(map[string]*LoopbackForward),
	}
}

// Ensure returns the forward of the server's host:port, starting it once.
// host is a loopback name the server dials (localhost, 127.0.0.1 or ::1).
// onDone, when set, runs after a forward this call started settles. A failed
// forward stays failed until Retry.
func (f *LoopbackForwards) Ensure(host string, port int, onDone func()) *LoopbackForward {
	key := net.JoinHostPort(host, strconv.Itoa(port))
	f.mu.Lock()
	if fw := f.forwards[key]; fw != nil {
		f.mu.Unlock()
		return fw
	}
	fw := &LoopbackForward{done: make(chan struct{})}
	if f.closed {
		f.mu.Unlock()
		fw.err = errors.New("the server connection is closed")
		close(fw.done)
		return fw
	}
	f.forwards[key] = fw
	f.mu.Unlock()
	go func() {
		fw.localPort, fw.err = f.open(host, port)
		close(fw.done)
		if onDone != nil {
			onDone()
		}
	}()
	return fw
}

// Remote names the server host:port this computer's localPort forwards to.
func (f *LoopbackForwards) Remote(localPort int) (host string, port int, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, fw := range f.forwards {
		if p, err, ready := fw.State(); ready && err == nil && p == localPort {
			h, ps, _ := net.SplitHostPort(key)
			n, _ := strconv.Atoi(ps)
			return h, n, true
		}
	}
	return "", 0, false
}

// Retry forgets a failed forward of host:port so the next Ensure tries again.
func (f *LoopbackForwards) Retry(host string, port int) {
	key := net.JoinHostPort(host, strconv.Itoa(port))
	f.mu.Lock()
	defer f.mu.Unlock()
	if fw := f.forwards[key]; fw != nil {
		if _, err, ready := fw.State(); ready && err != nil {
			delete(f.forwards, key)
		}
	}
}

func (f *LoopbackForwards) open(host string, port int) (int, error) {
	if !f.supported {
		return 0, errors.New("this server cannot forward ports; update GOrca on it")
	}
	if _, ok := NormalizeLoopbackForwardHost(host); !ok || port < 1 || port > 65535 {
		return 0, errors.New("only localhost ports on a paired server can be forwarded")
	}
	f.openMu.Lock()
	defer f.openMu.Unlock()
	f.mu.Lock()
	sess := f.sess
	f.mu.Unlock()
	if sess == nil {
		ctx, cancel := context.WithTimeout(context.Background(), loopbackForwardOpenTimeout)
		opened, err := OpenPortForwardSession(ctx, f.env, nil)
		cancel()
		if err != nil {
			return 0, err
		}
		f.mu.Lock()
		closed := f.closed
		if !closed {
			f.sess = opened
		}
		f.mu.Unlock()
		if closed {
			_ = opened.Close()
			return 0, errors.New("the server connection is closed")
		}
		sess = opened
	}
	// An ephemeral port: a forward never takes a port this computer's own servers use.
	return sess.listen(PortForwardSpec{RemoteHost: host, RemotePort: port})
}

// Close stops every forward.
func (f *LoopbackForwards) Close() error {
	f.mu.Lock()
	f.closed = true
	sess := f.sess
	f.sess = nil
	f.mu.Unlock()
	if sess != nil {
		return sess.Close()
	}
	return nil
}

// State reports the forward's local port once ready, or why it failed.
func (fw *LoopbackForward) State() (localPort int, err error, ready bool) {
	select {
	case <-fw.done:
		return fw.localPort, fw.err, true
	default:
		return 0, nil, false
	}
}

// Wait blocks until the forward settles or ctx ends.
func (fw *LoopbackForward) Wait(ctx context.Context) (int, error) {
	select {
	case <-fw.done:
		return fw.localPort, fw.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}
