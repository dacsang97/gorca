package orcadserver

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestRPCFlightGroupCoalescesAndRefCountsCancellation(t *testing.T) {
	var g rpcFlightGroup
	var runs atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	fn := func(ctx context.Context) (any, *orcarpc.RPCError) {
		if runs.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return "ok", nil
		case <-ctx.Done():
			return nil, rpcError("canceled", "flight canceled")
		}
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()

	type res struct {
		val    any
		rpcErr *orcarpc.RPCError
		ctxErr error
	}
	ch1 := make(chan res, 1)
	ch2 := make(chan res, 1)

	go func() {
		v, re, ce := g.do(ctx1, context.Background(), "k", fn)
		ch1 <- res{v, re, ce}
	}()
	<-started

	go func() {
		v, re, ce := g.do(ctx2, context.Background(), "k", fn)
		ch2 <- res{v, re, ce}
	}()
	time.Sleep(20 * time.Millisecond)

	// Canceling caller 1 must not abort the shared flight while caller 2 still waits.
	cancel1()
	r1 := <-ch1
	if r1.ctxErr == nil {
		t.Fatalf("expected caller 1 context error, got %+v", r1)
	}

	close(release)
	r2 := <-ch2
	if r2.ctxErr != nil || r2.rpcErr != nil || r2.val != "ok" {
		t.Fatalf("expected caller 2 to receive coalesced result, got %+v", r2)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("expected 1 underlying flight execution, got %d", got)
	}

	// When every waiter cancels, the shared flight context must cancel immediately.
	flightCanceled := make(chan struct{})
	flightStarted := make(chan struct{})
	soloCtx, soloCancel := context.WithCancel(context.Background())
	soloDone := make(chan res, 1)
	go func() {
		v, re, ce := g.do(soloCtx, context.Background(), "solo", func(fCtx context.Context) (any, *orcarpc.RPCError) {
			close(flightStarted)
			<-fCtx.Done()
			close(flightCanceled)
			return nil, nil
		})
		soloDone <- res{v, re, ce}
	}()
	<-flightStarted
	soloCancel()
	select {
	case <-flightCanceled:
	case <-time.After(time.Second):
		t.Fatal("shared flight context did not cancel when last waiter canceled")
	}
	<-soloDone
}

func TestNestedScanBypassesGitSemaphoreForStandardReposAndLinkedWorktrees(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	base := t.TempDir()
	parentPath := filepath.Join(base, "group")
	repoA := filepath.Join(parentPath, "repo-a")
	repoB := filepath.Join(parentPath, "repo-b")
	linkedWT := filepath.Join(parentPath, "linked-wt")
	plainDir := filepath.Join(parentPath, "plain")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initNestedGitRepoTest(t, repoA)
	initNestedGitRepoTest(t, repoB)
	runNestedGitTest(t, repoA, "worktree", "add", "-b", "wt-branch", linkedWT)

	server, _ := newTestParityServer(t)
	server.catalog.server = server
	call := spaceRPCCaller(t, server)
	call("repo.add", map[string]string{"path": parentPath, "kind": "folder"})

	// Saturate gitGeneralSem completely to simulate heavy Git/disk contention:
	// pure-Go nested repository scanning must still complete promptly without
	// waiting for a Git subprocess slot.
	occupied := 0
	for range cap(gitGeneralSem) {
		select {
		case gitGeneralSem <- struct{}{}:
			occupied++
		default:
		}
	}
	defer func() {
		for range occupied {
			<-gitGeneralSem
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	raw, _ := json.Marshal(orcarpc.NestedScanParams{ParentPath: parentPath})
	out, rpcErr := server.scanNestedProjects(ctx, raw)
	if rpcErr != nil {
		t.Fatalf("scanNestedProjects failed under saturated gitGeneralSem: %+v", rpcErr)
	}
	repos := out.(orcarpc.NestedScanResult).Repos
	if len(repos) != 2 {
		t.Fatalf("expected 2 direct Git roots (excluding linked worktree and plain dir), got %+v", repos)
	}
}

func TestFilesWatchDoesNotBlockPairedReadLoopWhenGitSemaphoreSaturated(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initNestedGitRepoTest(t, dir)
	invalidateWorktreeCache("")

	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tok := rand.Text()
	server, _ := newTestParityServer(t)
	server.catalog.server = server
	addOut := spaceRPCCaller(t, server)("repo.add", map[string]string{"path": dir, "kind": "git"}).(map[string]any)
	repo := addOut["repo"].(orcarpc.RepoInfo)
	invalidateWorktreeCache("")

	mux := &multiplex{server: server}
	listener := httptest.NewServer(paired.NewStreaming(key, func(c string) bool { return c == tok }, mux.dispatch))
	defer listener.Close()

	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         "ws" + strings.TrimPrefix(listener.URL, "http"),
		DeviceToken:      tok,
		PinnedDesktopPub: key.PublicKey().Bytes(),
	})
	defer client.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := client.Connect(ctx); err != nil {
		t.Fatal(err)
	}

	// Exhaust gitGeneralSem so files.watch's resolveWorktree -> git worktree list blocks.
	occupied := 0
	for range cap(gitGeneralSem) {
		select {
		case gitGeneralSem <- struct{}{}:
			occupied++
		default:
		}
	}
	var releaseOnce sync.Once
	releaseSem := func() {
		releaseOnce.Do(func() {
			for range occupied {
				<-gitGeneralSem
			}
		})
	}
	defer releaseSem()

	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		watchCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		_, _ = client.Subscribe(watchCtx, "files.watch", map[string]string{
			"worktree": "id:" + repo.ID + "::" + dir,
		})
	}()
	time.Sleep(40 * time.Millisecond)

	// While files.watch is blocked on gitGeneralSem, subsequent unary RPCs on the
	// same WebSocket connection must still dispatch and reply immediately.
	pingCtx, pingCancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer pingCancel()
	var repoOut struct {
		Repos []orcarpc.RepoInfo `json:"repos"`
	}
	if err := client.Call(pingCtx, "repo.list", map[string]any{}, &repoOut); err != nil {
		t.Fatalf("repo.list blocked behind stalled files.watch on read loop: %v", err)
	}
	releaseSem()
	<-watchDone
}
