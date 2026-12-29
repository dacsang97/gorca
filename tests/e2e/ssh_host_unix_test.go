//go:build !windows

package e2e

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// TestSSHHostBecomesAMachine adds a host behind a real sshd, unlocks its key, works on it, loses
// the connection and removes it.
func TestSSHHostBecomesAMachine(t *testing.T) {
	bin := strings.TrimSpace(os.Getenv("GORCA_TEST_GO_ORCAD_BIN"))
	sshd, err := exec.LookPath("sshd")
	if err != nil {
		sshd = "/usr/sbin/sshd"
	}
	if _, err := os.Stat(sshd); bin == "" || err != nil {
		t.Skip("set GORCA_TEST_GO_ORCAD_BIN and install sshd")
	}
	base := makeShortTempDir(t, "gssh-")
	hostHome := filepath.Join(base, "host")
	port := startSSHD(t, sshd, base, hostHome)
	pids := filepath.Join(base, "ssh-pids")
	useSSHConfig(t, base, port, pids)
	t.Setenv("HOME", filepath.Join(base, "client"))
	t.Setenv("SSH_AUTH_SOCK", "")
	profile, hostProfile := filepath.Join(base, "client", "profile"), filepath.Join(hostHome, ".gorca", "ssh-server", "profile")
	if err := os.MkdirAll(filepath.Dir(profile), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			log, _ := os.ReadFile(filepath.Join(filepath.Dir(hostProfile), "server.log"))
			t.Logf("the host's server said:\n%s", log)
		}
		if meta, err := orcad.ReadRuntimeMetadata(hostProfile); err == nil {
			stopTestRuntime(t, meta)
		}
	})

	_, _, meta, _ := startGoOrcadProcess(t, bin, "", "", profile, "-empty-profile", "-bind", "127.0.0.1", "-no-pairing")
	t.Cleanup(func() { stopTestRuntime(t, meta) })
	owner, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	client := &orcarpc.Client{Local: owner}
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()

	added, err := client.SSHAddTarget(ctx, orcarpc.SSHTarget{Label: "Build box", Host: "gorca-test-box"})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SSHConnect(ctx, added.ID); err != nil {
		t.Fatal(err)
	}
	wait := func(what string, done func(orcarpc.SSHTarget) bool) orcarpc.SSHTarget {
		t.Helper()
		seen := ""
		for {
			targets, err := client.SSHListEditableTargets(ctx)
			if err != nil || len(targets) != 1 {
				t.Fatalf("%s: hosts %+v, %v; seen%s", what, targets, err, seen)
			}
			now := targets[0]
			if state := fmt.Sprintf(" %s/%s", now.ConnectionStatus, now.Phase); !strings.HasSuffix(seen, state) {
				seen += state
			}
			if done(now) {
				t.Logf("%s:%s", what, seen)
				return now
			}
			if !now.Busy() && now.Prompt == nil && now.Error != "" {
				t.Fatalf("%s: %s; seen%s", what, now.Error, seen)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	asked := wait("key", func(t orcarpc.SSHTarget) bool { return t.Prompt != nil })
	if asked.Prompt.Kind != "passphrase" {
		t.Fatalf("ssh asked %+v", asked.Prompt)
	}
	if err := client.SSHAnswerPrompt(ctx, added.ID, asked.Prompt.ID, testKeyPassphrase, false); err != nil {
		t.Fatal(err)
	}
	connected := func(t orcarpc.SSHTarget) bool { return t.Connected }
	first := wait("connect", connected)

	hostMeta, err := orcad.ReadRuntimeMetadata(hostProfile)
	if err != nil || hostMeta.RuntimeID == meta.RuntimeID {
		t.Fatalf("the host's runtime: %+v, %v", hostMeta, err)
	}
	work := func(tag string) {
		t.Helper()
		catalog, err := orcarpc.ReadSavedRemoteCatalog(profile)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := catalog.Resolve(first.MachineID)
		if err != nil || saved.Name != "Build box" {
			t.Fatalf("saved machine %+v, %v", saved, err)
		}
		remote, err := catalog.Connect(ctx, first.MachineID, orcarpc.ConnectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer remote.Close()
		folder := filepath.Join(hostHome, tag)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := remote.Call(ctx, "repo.add", map[string]string{"path": folder, "kind": "folder"}, nil); err != nil {
			t.Fatalf("%s: add a folder on the host: %v", tag, err)
		}
	}
	work("before")

	// The connection drops: it comes back alone, to the same server.
	raw, err := os.ReadFile(pids)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(raw))
	pid, _ := strconv.Atoi(lines[len(lines)-1])
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	wait("drop", func(t orcarpc.SSHTarget) bool { return t.ConnectionStatus == orcarpc.SSHReconnecting })
	again := wait("reconnect", connected)
	if now, err := orcad.ReadRuntimeMetadata(hostProfile); err != nil || now.PID != hostMeta.PID || again.MachineID != first.MachineID {
		t.Fatalf("after a drop: server %+v (was %d), machine %s (was %s), %v", now, hostMeta.PID, again.MachineID, first.MachineID, err)
	}
	work("after")

	if err := client.SSHRemoveTarget(ctx, added.ID); err != nil {
		t.Fatal(err)
	}
	if catalog, err := orcarpc.ReadSavedRemoteCatalog(profile); err != nil {
		t.Fatal(err)
	} else if _, err := catalog.Resolve(first.MachineID); err == nil {
		t.Fatal("the machine of a removed host is still saved")
	}
	if !orcad.IsSameLiveProcess(hostMeta.PID, hostMeta.StartedAt) {
		t.Fatal("removing a host ended its server")
	}
}

const testKeyPassphrase = "test passphrase"

func stopTestRuntime(t *testing.T, meta *orcad.RuntimeMetadata) {
	if !orcad.IsSameLiveProcess(meta.PID, meta.StartedAt) {
		return
	}
	_ = syscall.Kill(meta.PID, syscall.SIGTERM)
	for deadline := time.Now().Add(10 * time.Second); orcad.IsSameLiveProcess(meta.PID, meta.StartedAt); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(meta.PID, syscall.SIGKILL)
			return
		}
	}
}

// startSSHD serves this user on a free loopback port, with home as their home.
func startSSHD(t *testing.T, sshd, base, home string) int {
	t.Helper()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, secret := range map[string]string{"host_key": "", "user_key": testKeyPassphrase} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", secret, "-f", filepath.Join(base, name)).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v: %s", err, out)
		}
	}
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	_ = free.Close()
	config := fmt.Sprintf(`Port %d
ListenAddress 127.0.0.1
HostKey %[2]s/host_key
AuthorizedKeysFile %[2]s/user_key.pub
PidFile none
StrictModes no
UsePAM no
PasswordAuthentication no
KbdInteractiveAuthentication no
SetEnv HOME=%[3]s
`, port, base, home)
	path := filepath.Join(base, "sshd_config")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sshd, "-D", "-e", "-f", path)
	log, err := os.Create(filepath.Join(base, "sshd.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			said, _ := os.ReadFile(log.Name())
			t.Logf("sshd said:\n%s", said)
		}
	})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if c, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
			_ = c.Close()
			return port
		} else if time.Now().After(deadline) {
			t.Fatalf("sshd does not listen: %v", err)
		}
	}
}

// useSSHConfig makes ssh read a config of the test, not the user's, and note its process.
func useSSHConfig(t *testing.T, base string, port int, pids string) {
	t.Helper()
	real, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh")
	}
	config := fmt.Sprintf("Host gorca-test-box\n  HostName 127.0.0.1\n  Port %d\n  IdentityFile %[2]s/user_key\n  IdentitiesOnly yes\n  UserKnownHostsFile %[2]s/known_hosts\n", port, base)
	bin := filepath.Join(base, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\n[ \"$1\" = -G ] || echo $$ >> %s\nexec %s -F %s/ssh_config \"$@\"\n", pids, real, base)
	if os.WriteFile(filepath.Join(base, "ssh_config"), []byte(config), 0o600) != nil || os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o700) != nil {
		t.Fatal("cannot write the test's ssh")
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}
