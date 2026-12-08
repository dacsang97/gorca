//go:build unix

package orcad

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// The child re-runs this test binary with a 256 soft limit, as launchd gives a
// GUI app, then checks that a grandchild it starts inherits the raised limit.
func TestRaiseNofileLimitIsInheritedByChildren(t *testing.T) {
	if os.Getenv("GORCA_RLIMIT_CHILD") == "1" {
		RaiseNofileLimit()
		out, err := exec.Command("sh", "-c", "ulimit -n").Output()
		if err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(string(out))
		if got != "unlimited" {
			n, err := strconv.ParseUint(got, 10, 64)
			if err != nil || n < 8192 {
				t.Fatalf("grandchild soft RLIMIT_NOFILE = %q, want >= 8192", got)
			}
		}
		return
	}

	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		t.Skip(err)
	}
	if lim.Max != 0 && lim.Max < 8192 {
		t.Skipf("hard limit %d is below 8192", lim.Max)
	}
	cmd := exec.Command("sh", "-c", `ulimit -Sn 256 && exec "$0" -test.run '^TestRaiseNofileLimitIsInheritedByChildren$' -test.count=1`, os.Args[0])
	cmd.Env = append(os.Environ(), "GORCA_RLIMIT_CHILD=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
}
