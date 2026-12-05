package orcadserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/watcher"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

var defaultWatcherIgnoreDirs = []string{
	".git",
	"node_modules",
	"dist",
	"build",
	".next",
	".cache",
	"target",
	".venv",
	"__pycache__",
	".dart_tool",
	".gradle",
	".turbo",
}

var shallowGitMetadataInclude = []string{
	"HEAD",
	"packed-refs",
	"index",
	"config",
	"config.worktree",
	"logs/HEAD",
}

type watchLease struct {
	owner  *paired.Connection
	cancel context.CancelFunc
	done   chan struct{}
}

type fileWatches struct {
	binary string
	mu     sync.Mutex
	active map[string]watchLease
}

type fsWatchEvent struct {
	Kind      string `json:"kind"`
	Path      string `json:"absolutePath"`
	Directory *bool  `json:"isDirectory,omitempty"`
}

func canonicalWatchRoot(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(p)
}

// resolveGitWatchDirs returns up to two .git metadata directories for a worktree:
// the worktree's own gitdir (e.g. .git or .git/worktrees/<name>) and, for linked
// worktrees, the shared commondir so packed-refs/config changes also fire.
func resolveGitWatchDirs(worktreeRoot string) []string {
	dotGit := filepath.Join(worktreeRoot, ".git")
	st, err := os.Stat(dotGit)
	if err != nil {
		return nil
	}
	if st.IsDir() {
		return []string{canonicalWatchRoot(dotGit)}
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return nil
	}
	line := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(strings.ToLower(line), "gitdir:") {
		return nil
	}
	gitDir := strings.TrimSpace(line[len("gitdir:"):])
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(worktreeRoot, gitDir)
	}
	gitDir = canonicalWatchRoot(gitDir)
	if info, statErr := os.Stat(gitDir); statErr != nil || !info.IsDir() {
		return nil
	}
	dirs := []string{gitDir}
	if commonRaw, readErr := os.ReadFile(filepath.Join(gitDir, "commondir")); readErr == nil {
		commonRel := strings.TrimSpace(string(commonRaw))
		if commonRel != "" {
			commonDir := commonRel
			if !filepath.IsAbs(commonDir) {
				commonDir = filepath.Join(gitDir, commonDir)
			}
			commonDir = canonicalWatchRoot(commonDir)
			if commonDir != gitDir {
				if cInfo, cErr := os.Stat(commonDir); cErr == nil && cInfo.IsDir() {
					dirs = append(dirs, commonDir)
				}
			}
		}
	}
	return dirs
}

func (s *runtimeServer) dispatchWatch(ctx context.Context, c *paired.Connection, req localrpc.Request) error {
	var sendMu sync.Mutex
	send := func(ctx context.Context, payload any, streaming bool, failure *orcarpc.RPCError) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		var result json.RawMessage
		if payload != nil {
			var err error
			result, err = json.Marshal(payload)
			if err != nil {
				return err
			}
		}
		msg, err := json.Marshal(orcarpc.Response{ID: req.ID, OK: failure == nil, Streaming: streaming, Result: result, Error: failure, Meta: &orcarpc.EnvelopeMeta{RuntimeID: s.id}})
		if err != nil {
			return err
		}
		return c.SendText(ctx, msg)
	}
	if s.watches == nil {
		return send(ctx, nil, false, rpcError("runtime_error", "Rust file watcher is not configured"))
	}
	w := s.watches
	if req.Method == "files.unwatch" {
		var p struct {
			ID string `json:"subscriptionId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.ID == "" {
			return send(ctx, nil, false, rpcError("invalid_argument", "Missing subscription ID"))
		}
		w.mu.Lock()
		lease := w.active[p.ID]
		w.mu.Unlock()
		if lease.owner == c {
			lease.cancel()
			select {
			case <-lease.done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return send(ctx, map[string]bool{"unsubscribed": true}, false, nil)
	}
	var p struct {
		Worktree string `json:"worktree"`
	}
	if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
		return send(ctx, nil, false, rpcError("invalid_argument", "Missing worktree selector"))
	}
	row, rpcErr := s.catalog.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
	if rpcErr != nil {
		return send(ctx, nil, false, rpcErr)
	}
	watchRoot := canonicalWatchRoot(row.Path)
	id := "files-watch-" + rand.Text()
	watchCtx, cancel := context.WithCancel(c.Context())
	lease := watchLease{owner: c, cancel: cancel, done: make(chan struct{})}
	w.mu.Lock()
	if len(w.active) >= 32 {
		w.mu.Unlock()
		cancel()
		return send(ctx, nil, false, rpcError("runtime_busy", "File watch capacity reached"))
	}
	w.active[id] = lease
	w.mu.Unlock()
	release := func() {
		cancel()
		w.mu.Lock()
		delete(w.active, id)
		w.mu.Unlock()
		close(lease.done)
	}
	if err := send(ctx, map[string]string{"type": "starting", "subscriptionId": id}, true, nil); err != nil {
		release()
		return err
	}

	go func() {
		defer release()
		wsFilter := watcher.Filter{
			Ignore:                   defaultWatcherIgnoreDirs,
			IncludeDirectoryMetadata: true,
			MaxEventsPerBatch:        200,
		}
		native, err := watcher.Open(watchCtx, w.binary, watchRoot, wsFilter)
		if err != nil {
			if watchCtx.Err() == nil {
				_ = send(watchCtx, nil, false, rpcError("runtime_error", "Could not start Rust file watcher"))
			}
			return
		}
		defer func() {
			finalCtx, stop := context.WithTimeout(c.Context(), time.Second)
			defer stop()
			// Complete the subscription with one valid RPC success envelope.
			_ = send(finalCtx, map[string]string{"type": "end"}, false, nil)
		}()

		mergedBatches := make(chan []watcher.Event, 128)
		var subWG sync.WaitGroup

		// Supervise a target directory with automatic crash recovery + overflow emission while watchRoot exists.
		runSupervisedWatch := func(initial *watcher.Watcher, dir string, filter watcher.Filter, isPrimary bool) {
			defer subWG.Done()
			cur := initial
			for {
				if cur == nil {
					if watchCtx.Err() != nil {
						return
					}
					if st, statErr := os.Stat(dir); statErr != nil || !st.IsDir() {
						if isPrimary {
							cancel()
						}
						return
					}
					reopened, openErr := watcher.Open(watchCtx, w.binary, dir, filter)
					if openErr != nil {
						if watchCtx.Err() != nil {
							return
						}
						select {
						case <-watchCtx.Done():
							return
						case <-time.After(250 * time.Millisecond):
							continue
						}
					}
					cur = reopened
					select {
					case mergedBatches <- []watcher.Event{{Kind: watcher.EventOverflow, Path: watchRoot}}:
					case <-watchCtx.Done():
						_ = cur.Close()
						return
					}
				}

				crashed := false
				for batch := range cur.Batches() {
					for _, ev := range batch {
						if ev.Err != nil {
							crashed = true
							break
						}
					}
					if crashed {
						break
					}
					select {
					case mergedBatches <- batch:
					case <-watchCtx.Done():
						_ = cur.Close()
						return
					}
				}
				_ = cur.Close()
				cur = nil
				if watchCtx.Err() != nil {
					return
				}
				if !crashed {
					// Clean EOF without context cancellation only happens on unexpected sidecar termination.
					if st, statErr := os.Stat(dir); statErr != nil || !st.IsDir() {
						if isPrimary {
							cancel()
						}
						return
					}
				}
			}
		}

		subWG.Add(1)
		go runSupervisedWatch(native, watchRoot, wsFilter, true)

		gitFilter := watcher.Filter{
			Mode:                     "shallow",
			Include:                  shallowGitMetadataInclude,
			IncludeDirectoryMetadata: true,
			MaxEventsPerBatch:        64,
		}
		for _, gitDir := range resolveGitWatchDirs(watchRoot) {
			gitWatcher, _ := watcher.Open(watchCtx, w.binary, gitDir, gitFilter)
			subWG.Add(1)
			go runSupervisedWatch(gitWatcher, gitDir, gitFilter, false)
		}

		go func() {
			subWG.Wait()
			close(mergedBatches)
		}()

		if send(watchCtx, map[string]string{"type": "ready", "subscriptionId": id}, true, nil) != nil {
			cancel()
			return
		}

		for {
			select {
			case <-watchCtx.Done():
				return
			case batch, ok := <-mergedBatches:
				if !ok {
					return
				}
				wireEvents := make([]fsWatchEvent, 0, len(batch))
				for _, ev := range batch {
					if ev.Err != nil {
						continue
					}
					path := ev.Path
					if ev.Kind == watcher.EventOverflow || path == "" {
						path = watchRoot
					}
					wireEvents = append(wireEvents, fsWatchEvent{
						Kind:      string(ev.Kind),
						Path:      path,
						Directory: ev.IsDirectory,
					})
				}
				if len(wireEvents) == 0 {
					continue
				}
				payload := struct {
					Type     string         `json:"type"`
					Worktree string         `json:"worktree"`
					Events   []fsWatchEvent `json:"events"`
				}{"changed", p.Worktree, wireEvents}
				if send(watchCtx, payload, true, nil) != nil {
					cancel()
					return
				}
			}
		}
	}()
	return nil
}
