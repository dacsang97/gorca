package ptyhost

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The original endpoint stays at native-pty for upgrades from single-host
// builds. Additional workers each own a private child directory. Never move a
// live endpoint: the worker uses its original paths for ownership checks.
const generationPrefix = "worker-"

func workerRoot(dir string) string {
	if strings.HasPrefix(filepath.Base(dir), generationPrefix) && filepath.Base(filepath.Dir(dir)) == "native-pty" {
		return filepath.Dir(dir)
	}
	return dir
}

// The routing table is frozen before publication. Session handles are unique;
// only the primary can create new ones. Keep old entries through exit delivery
// so a late snapshot or fenced kill can never hit a replacement shell.
type drainingHosts struct {
	hosts  []*drainingHost
	owners map[string]*Client
	events chan StreamFrame
}

type drainingHost struct {
	*Client
	gate    chan struct{} // serialize inventory with shutdownIfIdle, never input
	wake    chan struct{}
	retired bool
}

// ForSession selects the authenticated transport for a session-scoped RPC.
func (c *Client) ForSession(id string) *Client {
	if c.draining != nil {
		if owner := c.draining.owners[id]; owner != nil {
			return owner
		}
	}
	return c
}

func startManaged(ctx context.Context, workerExe, binary, root string) (*Client, error) {
	worker, err := resolveWorkerExecutable(workerExe, binary)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	dirs := []string{root}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), generationPrefix) {
			dirs = append(dirs, filepath.Join(root, entry.Name()))
		}
	}
	var current *Client
	var older []*drainingHost
	var owners map[string]*Client
	var rootOccupied, committed bool
	defer func() {
		if !committed {
			if current != nil {
				_ = current.Close()
			}
			for _, host := range older {
				_ = host.Close()
			}
		}
	}()
	for _, dir := range dirs {
		client, err := discoverWorker(ctx, dir)
		if err != nil {
			return nil, err
		}
		if client == nil {
			if dir != root {
				_ = os.Remove(dir) // empty, retired generations only
			}
			continue
		}
		// Even an idle worker acknowledges retirement before closing its
		// socket. Do not reuse its endpoint for this launch.
		if dir == root {
			rootOccupied = true
		}
		if current == nil && managedDaemonMatchesCurrentBuild(client.Identity(), binary, worker) {
			current = client
			continue
		}
		probe, cancel := context.WithTimeout(ctx, hostProbeTimeout)
		list, err := client.ListSessions(probe)
		cancel()
		if err != nil {
			_ = client.Close()
			return nil, fmt.Errorf("inventory existing PTY worker %d: %w", client.identity.PID, err)
		}
		if len(list.Sessions) == 0 {
			retired, err := client.RetireIdle(ctx, client.Identity())
			_ = client.Close()
			if err != nil || !retired {
				return nil, fmt.Errorf("could not confirm idle PTY worker %d retirement: %v", client.identity.PID, err)
			}
			continue
		}
		older = append(older, &drainingHost{
			Client: client, gate: make(chan struct{}, 1), wake: make(chan struct{}, 1),
		})
		if owners == nil {
			owners = make(map[string]*Client, len(list.Sessions))
		}
		for _, session := range list.Sessions {
			if owners[session.SessionID] != nil {
				return nil, errors.New("conflicting PTY session owners")
			}
			owners[session.SessionID] = client
		}
	}
	if current == nil {
		dir := root
		if rootOccupied {
			dir, err = os.MkdirTemp(root, generationPrefix)
			if err != nil {
				return nil, err
			}
		}
		current, err = startSingle(ctx, worker, binary, dir, true)
		if err != nil {
			return nil, err
		}
	} else if len(older) != 0 {
		list, err := current.ListSessions(ctx)
		if err != nil {
			return nil, err
		}
		for _, session := range list.Sessions {
			if owners[session.SessionID] != nil {
				return nil, errors.New("conflicting PTY session owners")
			}
		}
	}
	if len(older) != 0 {
		current.draining = &drainingHosts{hosts: older, owners: owners, events: make(chan StreamFrame)}
		current.draining.start(current)
	}
	committed = true
	return current, nil
}

// Never treat an authentication failure or a live but unresponsive worker as
// an empty inventory. Doing so can launch duplicate programs in saved panes.
func discoverWorker(ctx context.Context, dir string) (*Client, error) {
	endpoint, err := hostEndpoint(dir)
	if err != nil {
		return nil, err
	}
	pidPath := filepath.Join(dir, "host.pid")
	if client, ok := dialPublishedHost(ctx, endpoint, filepath.Join(dir, "host.token"), pidPath); ok {
		return client, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(pidPath)
	if err == nil {
		id, parseErr := parseDaemonPidRecord(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		if alive, unknown := checkPidRecordStillAlive(id, int64(math.Round(id.StartedAtMS))); alive || unknown {
			return nil, fmt.Errorf("cannot authenticate live PTY worker %d", id.PID)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if daemonEndpointListening(ctx, endpoint) {
		return nil, errors.New("unverified PTY worker endpoint is occupied")
	}
	return nil, nil
}

func (d *drainingHosts) start(current *Client) {
	var readers sync.WaitGroup
	forward := func(c *Client, old *drainingHost) {
		for frame := range c.events {
			select {
			case d.events <- frame:
			case <-current.done:
				return
			}
			if old != nil && (frame.Event.Event == "exit" || frame.Event.Event == "overflow") {
				old.checkIdle()
			}
		}
		if old != nil {
			old.checkIdle()
		}
	}
	readers.Go(func() { forward(current, nil) })
	for _, old := range d.hosts {
		readers.Go(func() { forward(old.Client, old) })
		go old.retireWhenIdle()
	}
	go func() {
		readers.Wait()
		close(d.events)
	}()
}

func (h *drainingHost) checkIdle() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// A long-running terminal.wait must not extend another caller's deadline
// (especially while the runtime has closed admission for an update).
func (h *drainingHost) inventory(ctx context.Context) (ListResult, error) {
	select {
	case h.gate <- struct{}{}:
		defer func() { <-h.gate }()
	case <-ctx.Done():
		return ListResult{}, ctx.Err()
	}
	if h.retired {
		return ListResult{}, nil
	}
	list, err := h.ListSessions(ctx)
	if err != nil && ctx.Err() == nil {
		id := h.Identity()
		alive, unknown := checkPidRecordStillAlive(id, int64(math.Round(id.StartedAtMS)))
		if !alive && !unknown && !daemonEndpointListening(ctx, h.endpoint) {
			h.retired = true
			_ = h.Close()
			return ListResult{}, nil
		}
	}
	return list, err
}

func (h *drainingHost) appendSessions(ctx context.Context, result *ListResult) error {
	list, err := h.inventory(ctx)
	if err != nil {
		return err
	}
	if len(list.Sessions) == 0 {
		h.checkIdle()
	}
	result.Sessions = append(result.Sessions, list.Sessions...)
	result.LiveRelays += list.LiveRelays
	result.RunningRelays += list.RunningRelays
	return nil
}

// Older binaries have no drain command. After a confirmed empty inventory,
// leave the final snapshot available for automation and tab exit processing.
// shutdownIfIdle atomically refuses retirement if a session appeared meanwhile.
func (h *drainingHost) retireWhenIdle() {
	fallback := time.NewTicker(time.Minute) // missed exit or disconnected stream
	defer fallback.Stop()
	for {
		select {
		case <-h.done:
			return
		case <-h.wake:
		case <-fallback.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), hostProbeTimeout)
		list, err := h.inventory(ctx)
		cancel()
		if err != nil || len(list.Sessions) != 0 {
			continue
		}
		select {
		case <-h.done:
			return
		case <-time.After(exitedSnapshotTTL):
		}
		select {
		case <-h.done:
			return
		case h.gate <- struct{}{}:
		}
		retired, _ := h.RetireIdle(context.Background(), h.Identity())
		if retired {
			h.retired = true
			_ = h.Close()
		}
		<-h.gate
		if retired {
			return
		}
	}
}
