//go:build darwin || linux

package ptyhost

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func resumeFixtureWorker(t *testing.T, dir, epoch string, processes map[int]resumeProcess, uncertain map[int]bool) *resumeWorker {
	t.Helper()
	t.Setenv("GORCA_ENABLE_OSC7577", "1")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return &resumeWorker{
		dir: root, uid: os.Getuid(), epoch: epoch,
		scope:  resumeScope{Boot: "boot", Namespace: "namespace", Machine: "machine"},
		worker: resumeProcessID{PID: 9100001, Start: 10},
		active: make(map[*resumePane]struct{}),
		probe: func(pid, _ int) (resumeProcess, resumePresence) {
			if uncertain[pid] {
				return resumeProcess{}, resumeUnknown
			}
			if p, exists := processes[pid]; exists {
				return p, resumeAlive
			}
			return resumeProcess{}, resumeGone
		},
	}
}

func resumeFixtureFrame(pid int, stamp int64, token, extra string) string {
	body := fmt.Sprintf("pid=%d:time=%d:%s", pid, stamp, extra)
	return fmt.Sprintf("%s:mac=%x", body, sha256.Sum256([]byte(body+":"+token)))
}

func resumeFixtureArgv(args ...string) string {
	encoded := make([]string, len(args))
	for i, arg := range args {
		encoded[i] = base64.StdEncoding.EncodeToString([]byte(arg))
	}
	return "argv=" + strings.Join(encoded, ",")
}

func TestResumeWorkerPrivateOneShot(t *testing.T) {
	dir := t.TempDir()
	const now int64 = 1795543200
	root := resumeProcessID{PID: 9100002, Start: 20}
	owner := resumeProcessID{PID: 9100003, Start: 30}
	unrelated := resumeProcessID{PID: 9100004, Start: 40}
	otherUID := resumeProcessID{PID: 9100005, Start: 50}
	procs := map[int]resumeProcess{
		root.PID:      {resumeProcessID: root, parent: 1, owned: true},
		owner.PID:     {resumeProcessID: owner, parent: root.PID, owned: true},
		unrelated.PID: {resumeProcessID: unrelated, parent: 1, owned: true},
		otherUID.PID:  {resumeProcessID: otherUID, parent: root.PID, owned: false},
	}
	uncertain := make(map[int]bool)
	old := resumeFixtureWorker(t, dir, "old", procs, uncertain)
	procs[old.worker.PID] = resumeProcess{resumeProcessID: old.worker, parent: 1, owned: true}
	pane := old.newPane("term_original", "incarnation")
	path := filepath.Join(dir, pane.file)
	arg := `'; $(printf unwanted); * "`
	first := resumeFixtureFrame(owner.PID, now, pane.token, resumeFixtureArgv("/bin/sh", "old"))
	latest := resumeFixtureFrame(owner.PID, now, pane.token, resumeFixtureArgv("/bin/sh", arg))
	old.capture(pane, first, now)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("saved report before validating PTY start identity: %v", err)
	}
	old.ready(pane, root)
	old.capture(pane, latest, now) // Different legitimate reports can share a second.
	old.capture(pane, first, now)  // An exact replay cannot replace a later report.
	old.capture(pane, resumeFixtureFrame(owner.PID, now-1, pane.token, "clear=1"), now)
	old.capture(pane, resumeFixtureFrame(owner.PID, now+1, "wrong-token", "clear=1"), now)
	old.capture(pane, resumeFixtureFrame(unrelated.PID, now+1, pane.token, resumeFixtureArgv("unrelated")), now)
	old.capture(pane, resumeFixtureFrame(otherUID.PID, now+1, pane.token, resumeFixtureArgv("other-user")), now)

	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 {
		t.Fatalf("resume was not saved to an owner-only regular file: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), pane.token) || strings.Contains(string(raw), ":mac=") {
		t.Fatalf("report authentication material was stored, or record unreadable: %v", err)
	}
	fresh := resumeFixtureWorker(t, dir, "new", procs, uncertain)
	if old.consume(&pane.source) != nil || fresh.consume(&pane.source) != nil {
		t.Fatal("a current epoch or live previous worker could restore the command")
	}
	delete(procs, old.worker.PID)
	if fresh.consume(&pane.source) != nil {
		t.Fatal("restored over a live PTY root and owner")
	}
	procs[root.PID] = resumeProcess{resumeProcessID: resumeProcessID{PID: root.PID, Start: root.Start + 100}, owned: true}
	if fresh.consume(&pane.source) != nil {
		t.Fatal("restored over live owner after root PID reuse")
	}
	delete(procs, owner.PID)
	uncertain[owner.PID] = true
	if fresh.consume(&pane.source) != nil {
		t.Fatal("restored without checking that the owner was gone")
	}
	delete(uncertain, owner.PID)
	if fresh.consume(&ResumeSource{Handle: pane.source.Handle, IncarnationID: "wrong"}) != nil {
		t.Fatal("a different incarnation could consume the source")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if fresh.consume(&pane.source) != nil {
		t.Fatal("a record readable to other users must not be used")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	var readers sync.WaitGroup
	var resumed atomic.Int32
	for range 8 {
		readers.Go(func() {
			if saved := fresh.consume(&pane.source); saved != nil {
				resumed.Add(1)
				if !slices.Equal(saved.Argv, []string{"/bin/sh", arg}) {
					t.Error("record did not preserve the latest literal argument")
				}
			}
		})
	}
	readers.Wait()
	if count := resumed.Load(); count != 1 {
		t.Fatalf("exactly one replacement may consume a previous incarnation; got %d", count)
	}
	if fresh.consume(&pane.source) != nil {
		t.Fatal("a previously consumed record was restored again")
	}
}

func TestResumeWorkerClearGraceAndExit(t *testing.T) {
	const now int64 = 1795543200
	dir := t.TempDir()
	root := resumeProcessID{PID: 9100002, Start: 20}
	owner := resumeProcessID{PID: 9100003, Start: 30}
	procs := map[int]resumeProcess{
		root.PID:  {resumeProcessID: root, parent: 1, owned: true},
		owner.PID: {resumeProcessID: owner, parent: root.PID, owned: true},
	}
	r := resumeFixtureWorker(t, dir, "epoch", procs, nil)
	pane := r.newPane("term_closed", "incarnation")
	r.ready(pane, root)
	assertExists := func(want bool) {
		t.Helper()
		_, err := os.Stat(filepath.Join(dir, pane.file))
		if want && err != nil || !want && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("record exists = %t, want %t (stat error: %v)", err == nil, want, err)
		}
	}

	frame := resumeFixtureFrame(owner.PID, now, pane.token, resumeFixtureArgv("/bin/sh"))
	r.capture(pane, frame, now)
	assertExists(true)
	r.capture(pane, resumeFixtureFrame(root.PID, now, pane.token, "clear=1"), now)
	assertExists(true) // An authenticated clear is owner-local.
	r.capture(pane, resumeFixtureFrame(owner.PID, now, pane.token, "argv=!"), now)
	assertExists(false) // Authenticated malformed payload also withdraws this owner's record.
	r.capture(pane, frame, now)
	assertExists(false)

	r.capture(pane, resumeFixtureFrame(owner.PID, now+1, pane.token, resumeFixtureArgv("new")), now+1)
	assertExists(true)
	r.capture(pane, resumeFixtureFrame(owner.PID, now+1, pane.token, "clear=1"), now+1)
	assertExists(false)

	r.capture(pane, resumeFixtureFrame(owner.PID, now+2, pane.token, resumeFixtureArgv("live")), now+2)
	assertExists(true)
	delete(procs, owner.PID)
	gone := time.Unix(now+2, 0)
	r.prune(gone)
	r.prune(gone.Add(resumeOwnerGrace - time.Nanosecond))
	assertExists(true)
	r.prune(gone.Add(resumeOwnerGrace))
	assertExists(false)

	r.capture(pane, resumeFixtureFrame(root.PID, now+3, pane.token, resumeFixtureArgv("exiting")), now+3)
	assertExists(true)
	sess := &workerSession{ptyID: 1, sessionID: pane.source.Handle, resume: pane, alive: true, vt: newVTState(80, 24, dir)}
	w := &daemonWorker{resume: r, sessionsByPtyID: map[uint32]*workerSession{1: sess}}
	w.onPtyEvent(BridgeEvent{Event: "exit", PtyID: 1})
	assertExists(false)
	r.capture(pane, resumeFixtureFrame(root.PID, now+4, pane.token, resumeFixtureArgv("late-output")), now+4)
	assertExists(false)
}

func TestResumeWorkerScrubsInheritedAndRequestedToken(t *testing.T) {
	t.Setenv(resumeTokenEnv, "inherited")
	t.Setenv("osc7577_token", "variant")
	pairs := buildBridgeEnvPairs(map[string]string{
		resumeTokenEnv: "requested", "Osc7577_Token": "variant", "OSC7577_TOKEN=bad": "key-injection",
		"GorcaResumeUntouched": "kept",
	}, nil)
	found := false
	for _, pair := range pairs {
		if strings.HasPrefix(strings.ToLower(pair[0]), "osc7577_token") {
			t.Fatal("untrusted token survived PTY environment assembly")
		}
		found = found || pair == [2]string{"GorcaResumeUntouched", "kept"}
	}
	if !found {
		t.Fatal("ordinary requested environment was lost")
	}
	scrubResumeToken()
	if os.Getenv(resumeTokenEnv) != "" || os.Getenv("osc7577_token") != "" {
		t.Fatal("inherited token could reach the bridge process")
	}
}

func TestResumeShellLiteralArgvAndFallback(t *testing.T) {
	dir := t.TempDir()
	shell := filepath.Join(dir, "sh")
	cwd := filepath.Join(dir, "cwd")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	// This controlled startup fixture initializes PATH before running the
	// fixed source. The external has the same name as a shell builtin.
	if err := os.WriteFile(shell, []byte(`#!/bin/sh
case "$1" in
  -lic) shift; export PATH="$GORCA_TEST_BINDIR:$PATH"; export GORCA_STARTUP=ready; exec /bin/sh -c "$@" ;;
  -l) printf 'plain:%s\n' "$(pwd -P)" ;;
esac
`), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "printf"), []byte(`#!/bin/sh
printf 'external:%s:%s:<%s>:<%s>\n' "$GORCA_STARTUP" "$(pwd -P)" "$1" "$2"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	// macOS temp directories can be reached by a symlink; compare physical paths.
	physicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	physicalCWD := filepath.Join(physicalDir, "cwd")
	const literal = `$(printf INJECTED); ' " * \`
	run := func(saved savedResume) string {
		t.Helper()
		args := resumeShellArgs(shell, &saved)
		if args == nil {
			args = []string{"-l"}
		}
		cmd := exec.CommandContext(t.Context(), shell, args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "GORCA_TEST_BINDIR=" + dir}
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("run fixed shell launcher: %v: %s", err, out)
		}
		return string(out)
	}
	if got := run(savedResume{Argv: []string{"printf", literal, ""}, CWD: cwd, CWDReported: true}); got != "external:ready:"+physicalCWD+":<"+literal+">:<>\n" {
		t.Fatalf("external command did not receive literal positional args after startup: %q", got)
	}
	if got := run(savedResume{Argv: []string{"printf", literal, ""}, CWD: filepath.Join(dir, "missing")}); got != "external:ready:"+physicalDir+":<"+literal+">:<>\n" {
		t.Fatalf("missing inferred cwd should use the ordinary directory: %q", got)
	}
	for _, saved := range []savedResume{
		{Argv: []string{"not-an-executable"}},
		{Argv: []string{"printf", "must-not-run"}, CWD: filepath.Join(dir, "missing"), CWDReported: true},
	} {
		if got := run(saved); got != "plain:"+physicalDir+"\n" {
			t.Fatalf("invalid restore should start only the ordinary shell: %q", got)
		}
	}
}
