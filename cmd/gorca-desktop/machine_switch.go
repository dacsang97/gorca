package main

import (
	"context"
	"crypto/sha256"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

// Keep only the two most recently used destinations, long enough for a quick
// round trip between this computer and a pair of remote desktops.
const (
	parkedRuntimeLimit    = 2
	parkedRuntimeLifetime = time.Minute
)

type remoteBinding struct {
	endpoint, device, hostKey string
	token, forwards           [sha256.Size]byte
}

func bindingFor(remote orcarpc.ResolvedRemoteEnvironment, forwards []byte) remoteBinding {
	return remoteBinding{
		endpoint: remote.URL, device: remote.PairedDeviceID, hostKey: remote.HostKeyFingerprint,
		token: sha256.Sum256([]byte(remote.DeviceToken)), forwards: sha256.Sum256(forwards),
	}
}

type desktopRuntime struct {
	machineID   string
	client      *orcarpc.Client // stable transport identity for the terminal manager
	status      state.RuntimeStatus
	binding     remoteBinding
	interrupted atomic.Bool
	owner       atomic.Pointer[orcarpc.Client]
	stopEvents  context.CancelFunc
}

// Shell workers use pointer equality to reject late responses. Give a resumed
// transport a fresh shell identity so a response from the last visit stays stale.
func (r *desktopRuntime) activate() *orcarpc.Client {
	view := *r.client
	r.owner.Store(&view)
	return &view
}

func (r *desktopRuntime) reusable() bool {
	return !r.interrupted.Load() && r.client.PortForwards == nil && r.client.WS.IsConnected()
}

// Never reuse an old pairing after a server is removed, re-paired or edited.
// An uninterrupted authenticated socket already proved its runtime identity;
// the caller must still validate the chosen space or project on that socket.
func (r *desktopRuntime) canResume(ctx context.Context, sup *orcad.Supervisor, goProfile string) bool {
	if !r.reusable() {
		return false
	}
	if r.machineID == "" {
		info, err := sup.Start(ctx)
		return err == nil && info.Metadata.RuntimeID == r.status.RuntimeID && info.PID == r.status.PID && r.reusable()
	}
	root, err := resolveRemoteCatalogRoot(goProfile)
	if err != nil {
		return false
	}
	catalog, err := orcarpc.ReadSavedRemoteCatalog(root)
	if err != nil {
		return false
	}
	resolved, err := catalog.Resolve(r.machineID)
	return err == nil && bindingFor(resolved, savedForwards(root)) == r.binding && r.reusable()
}

type parkedRuntime struct {
	runtime *desktopRuntime
	timer   *time.Timer
}

// A transport belongs to exactly one of: the workbench, a switch in flight,
// or this cache. Taking it out before validation prevents expiry during use.
type runtimeCache struct {
	mu     sync.Mutex
	parked []*parkedRuntime
	forget func(*orcarpc.Client)
}

func (c *runtimeCache) discard(r *desktopRuntime) {
	if r.stopEvents != nil {
		r.stopEvents()
	}
	// Cancel the writer before retiring its panes: an unsubscribe can
	// otherwise wait for the very socket this goroutine needs to close.
	// The disconnect callback itself can't wait for Close.
	go func() {
		_ = r.client.Close()
		c.forget(r.client)
	}()
}

func (c *runtimeCache) park(r *desktopRuntime) {
	c.mu.Lock()
	if !r.reusable() {
		c.mu.Unlock()
		c.discard(r)
		return
	}
	entry := &parkedRuntime{runtime: r}
	entry.timer = time.AfterFunc(parkedRuntimeLifetime, func() { c.drop(r.machineID, entry) })
	old := c.takeLocked(r.machineID, nil)
	if len(c.parked) == parkedRuntimeLimit {
		old = c.takeLocked(c.parked[0].runtime.machineID, nil)
	}
	c.parked = append(c.parked, entry)
	c.mu.Unlock()
	if old != nil {
		c.discard(old)
	}
}

func (c *runtimeCache) takeLocked(id string, expected *parkedRuntime) *desktopRuntime {
	for i, entry := range c.parked {
		if entry.runtime.machineID == id && (expected == nil || entry == expected) {
			entry.timer.Stop()
			c.parked = slices.Delete(c.parked, i, i+1)
			return entry.runtime
		}
	}
	return nil
}

func (c *runtimeCache) take(id string) *desktopRuntime {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.takeLocked(id, nil)
}

func (c *runtimeCache) drop(id string, expected *parkedRuntime) {
	c.mu.Lock()
	r := c.takeLocked(id, expected)
	c.mu.Unlock()
	if r != nil {
		c.discard(r)
	}
}

func (c *runtimeCache) disconnected(r *desktopRuntime) {
	r.interrupted.Store(true)
	c.mu.Lock()
	var old *desktopRuntime
	for _, entry := range c.parked {
		if entry.runtime == r {
			old = c.takeLocked(r.machineID, entry)
			break
		}
	}
	c.mu.Unlock()
	if old != nil {
		c.discard(old)
	}
}

func (c *runtimeCache) clear() {
	c.mu.Lock()
	parked := c.parked
	c.parked = nil
	c.mu.Unlock()
	for _, entry := range parked {
		entry.timer.Stop()
		c.discard(entry.runtime)
	}
}
