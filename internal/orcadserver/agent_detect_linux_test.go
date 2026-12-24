//go:build linux

package orcadserver

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestParseProcStat(t *testing.T) {
	cases := []struct {
		name     string
		stat     string
		wantComm string
		wantPPID uint32
		wantOK   bool
	}{
		{"plain", "4242 (claude) S 100 4242 4242 0 -1 4194560", "claude", 100, true},
		{"spaces and parens in the command", "7 (a) b (c)) R 9 7 7 0", "a) b (c)", 9, true},
		{"zombie", "5 (dead) Z 1 5 5 0", "", 0, false},
		{"dead", "5 (dead) X 1 5 5 0", "", 0, false},
		{"truncated", "5 (x) S", "", 0, false},
		{"no command", "5 S 1", "", 0, false},
		{"bad parent", "5 (x) S nope 5", "", 0, false},
	}
	for _, c := range cases {
		comm, ppid, ok := parseProcStat(c.stat)
		if comm != c.wantComm || ppid != c.wantPPID || ok != c.wantOK {
			t.Errorf("%s: parseProcStat(%q) = %q, %d, %v; want %q, %d, %v", c.name, c.stat, comm, ppid, ok, c.wantComm, c.wantPPID, c.wantOK)
		}
	}
}

func TestParseProcCmdline(t *testing.T) {
	if got := parseProcCmdline([]byte("node\x00/usr/lib/claude/cli.js\x00--resume\x00")); got != "node /usr/lib/claude/cli.js --resume" {
		t.Fatalf("cmdline joined as %q", got)
	}
	if got := parseProcCmdline(nil); got != "" {
		t.Fatalf("empty cmdline (a kernel thread) read as %q", got)
	}
}

// The detection of an agent below a shell depends on the live process table: a child of this
// process shows with its name, its command line and this process as its parent.
func TestLinuxProcessReadsSeeAChildProcess(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skipf("sleep unavailable: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	// Before execve swaps mm/comm, Linux /proc/<child> still mirrors the forked test binary's comm and cmdline.
	entry, ok := readSingleProcess(cmd.Process.Pid)
	for deadline := time.Now().Add(5 * time.Second); (!ok || entry.comm != "sleep" || entry.args != "sleep 30") && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
		entry, ok = readSingleProcess(cmd.Process.Pid)
	}
	if !ok || entry.comm != "sleep" || entry.args != "sleep 30" || entry.ppid != uint32(os.Getpid()) {
		t.Fatalf("readSingleProcess(child) = %+v, %v", entry, ok)
	}
	snap, err := readProcessSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, child := range snap.byPP[uint32(os.Getpid())] {
		found = found || child.pid == uint32(cmd.Process.Pid)
	}
	if !found {
		t.Fatalf("the snapshot does not list the child %d under this process: %+v", cmd.Process.Pid, snap.byPP[uint32(os.Getpid())])
	}
	if got := readProcessArgs(cmd.Process.Pid); got != "sleep 30" {
		t.Fatalf("readProcessArgs = %q", got)
	}
	if !procOwnedBy("/proc/self", uint32(os.Getuid())) || procOwnedBy("/proc/self", uint32(os.Getuid())+1) {
		t.Fatal("process ownership is not decided by the owner of its /proc entry")
	}
	if _, ok := readSingleProcess(0); ok {
		t.Fatal("pid 0 was read")
	}
}
