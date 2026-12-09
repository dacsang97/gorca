//go:build darwin || linux

package ptyhost

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

func TestOSC7577RealBridgeRecovery(t *testing.T) {
	bridge := os.Getenv("GORCA_TEST_REAL_PTY_BRIDGE")
	if bridge == "" {
		t.Skip("set GORCA_TEST_REAL_PTY_BRIDGE to a pty-bridge-v1 helper")
	}
	if os.Geteuid() == 0 {
		t.Skip("resume must not run as root")
	}
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is needed to sign the fixture report")
	}
	t.Setenv("GORCA_PTY_WORKER_SELF_EXEC", "1")
	t.Setenv(orcad.ProgramResumeEnv, "")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := makeShortPtyTestDir(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	start := func() *Client {
		t.Helper()
		client, err := StartWithWorkerExec(ctx, self, bridge, filepath.Join(base, "native-pty"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			id := client.Identity()
			if orcad.IsSameLiveProcess(id.PID, int64(id.StartedAtMS)) {
				p, _ := os.FindProcess(id.PID)
				_ = p.Kill()
			}
			_ = client.Close()
		})
		return client
	}
	wait := func(description string, ready func() bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for !ready() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s", description)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	const literal = "literal ; $(not_a_command) ' quote"
	args := []string{"sh", "-c", `printf 'restored=<%s>\n' "$1"; sleep 10`, "resume", literal}
	for i, arg := range args {
		args[i] = base64.StdEncoding.EncodeToString([]byte(arg))
	}
	command := fmt.Sprintf(`read unused; [ -n "$OSC7577_TOKEN" ] || exit 3; body="pid=$$:time=$(date +%%s):argv=%s"; mac=$(printf '%%s:%%s' "$body" "$OSC7577_TOKEN" | openssl dgst -sha256); printf '\033]7577;%%s:mac=%%s\007registered\n' "$body" "${mac##* }"; sleep 30`, strings.Join(args, ","))
	old := start()
	if err := orcad.SetProgramResumeEnabled(base, true); err != nil {
		t.Fatal(err)
	}
	created, err := old.CreateOrAttach(ctx, CreateRequest{SessionID: "term_osc7577_source", ShellOverride: "/bin/sh", CWD: base, Command: command})
	if err != nil || created.PID == nil {
		t.Fatalf("create isolated terminal: %v", err)
	}
	if err := old.Write(ctx, "term_osc7577_source", "\n"); err != nil {
		t.Fatal(err)
	}
	wait("signed report received without leaking into the snapshot", func() bool {
		snapshot, err := old.Snapshot(ctx, "term_osc7577_source", 80)
		if strings.Contains(string(snapshot), "7577;pid=") {
			t.Fatal("resume payload leaked into terminal history")
		}
		return err == nil && strings.Contains(string(snapshot), "registered")
	})
	// Crash only the isolated worker; the bridge shuts down when its parent pipe closes.
	proc, _ := os.FindProcess(old.Identity().PID)
	if err := proc.Kill(); err != nil {
		t.Fatal(err)
	}
	wait("old PTY owner gone", func() bool {
		alive, unknown := orcad.ProbeProcessAlive(int(*created.PID))
		return !alive && !unknown
	})
	fresh := start()
	if _, err := fresh.CreateOrAttach(ctx, CreateRequest{
		SessionID: "term_osc7577_restored", ShellOverride: "/bin/sh", CWD: base,
		ResumeFrom: &ResumeSource{Handle: "term_osc7577_source", IncarnationID: created.IncarnationID},
	}); err != nil {
		t.Fatal(err)
	}
	wait("argv restored literally on the new worker", func() bool {
		snapshot, err := fresh.Snapshot(ctx, "term_osc7577_restored", 80)
		return err == nil && strings.Contains(string(snapshot), literal)
	})
	if err := fresh.Kill(ctx, "term_osc7577_restored"); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.CreateOrAttach(ctx, CreateRequest{
		SessionID: "term_osc7577_second_try", ShellOverride: "/bin/sh", CWD: base,
		ResumeFrom: &ResumeSource{Handle: "term_osc7577_source", IncarnationID: created.IncarnationID},
	}); err != nil {
		t.Fatal(err)
	}
	if err := fresh.Write(ctx, "term_osc7577_second_try", "printf 'plain-%s\\n' shell\n"); err != nil {
		t.Fatal(err)
	}
	wait("spent report falls back to a plain shell", func() bool {
		snapshot, err := fresh.Snapshot(ctx, "term_osc7577_second_try", 80)
		if strings.Contains(string(snapshot), literal) {
			t.Fatal("a consumed report ran again")
		}
		return err == nil && strings.Contains(string(snapshot), "plain-shell")
	})
	if err := fresh.Kill(ctx, "term_osc7577_second_try"); err != nil {
		t.Fatal(err)
	}
}
