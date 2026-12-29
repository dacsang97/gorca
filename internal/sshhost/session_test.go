//go:build !windows

package sshhost

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

var box = orcarpc.SSHTarget{Host: "box", Port: 22, Username: "dev"}

func open(t *testing.T, ask AskFunc, local, remote int) *Session {
	t.Helper()
	s, err := Open(t.Context(), box, ask, local, remote)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestSessionRunsScriptsAndCarriesFiles(t *testing.T) {
	useFakeSSH(t)
	s := open(t, nil, 0, 0)
	if out, err := s.Run(t.Context(), "echo one; echo two >&2; cat"); err != nil || out != "one\ntwo" {
		t.Fatalf("Run = %q, %v", out, err)
	}
	if _, err := s.Run(t.Context(), "echo no space left; exit 3"); err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Fatalf("a failing script gave %v", err)
	}
	// Bytes that would mean something to the shell arrive as they are.
	data := bytes.Repeat([]byte("exit 1\n\x00'\"$(\xff"), 40_000)
	path := filepath.Join(t.TempDir(), "file")
	last := 0
	if err := s.upload(t.Context(), "cat > "+quote(path), bytes.NewReader(data), int64(len(data)), func(p int) { last = p }); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, data) || last != 100 {
		t.Fatalf("received %d of %d bytes, progress %d", len(got), len(data), last)
	}
	if out, err := s.Run(t.Context(), "echo still here"); err != nil || out != "still here" {
		t.Fatalf("after an upload Run = %q, %v", out, err)
	}
}

func TestSessionForwardsAPort(t *testing.T) {
	useFakeSSH(t)
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		if c, err := server.Accept(); err == nil {
			_, _ = io.WriteString(c, "hello")
			c.Close()
		}
	}()
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	local := free.Addr().(*net.TCPAddr).Port
	free.Close()
	open(t, nil, local, server.Addr().(*net.TCPAddr).Port)
	c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", local))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got, _ := io.ReadAll(c); string(got) != "hello" {
		t.Fatalf("through the tunnel came %q", got)
	}
}

func TestSignInAsksUntilThePasswordIsRightAndRemembersIt(t *testing.T) {
	useFakeSSH(t)
	t.Setenv("FAKE_SSH_PASSWORD", "it's right")
	var secrets Secrets
	var asked []orcarpc.SSHPrompt
	ask := func(_ context.Context, p orcarpc.SSHPrompt) (string, bool) {
		asked = append(asked, p)
		if len(asked) == 1 {
			return "wrong", true
		}
		return "it's right", true
	}
	open(t, secrets.Asker(ask), 0, 0)
	if len(asked) != 2 || asked[0].Kind != "password" || asked[0].Text != "dev@box's password:" || asked[0].ID == asked[1].ID {
		t.Fatalf("asked %+v", asked)
	}
	open(t, secrets.Asker(nil), 0, 0)
	secrets.Forget()
	_, err := Open(t.Context(), box, secrets.Asker(nil), 0, 0)
	if f := AsFailure(err); !f.Auth {
		t.Fatalf("without the password: %v", err)
	}
}

func TestSessionSaysWhyItFailedOrEnded(t *testing.T) {
	useFakeSSH(t)
	s := open(t, nil, 0, 0)
	_ = s.cmd.Process.Kill()
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the session outlives its ssh")
	}
	if _, err := s.Run(t.Context(), "echo"); err == nil {
		t.Fatal("a script ran without a connection")
	}
	for says, want := range map[string]Failure{
		"ssh: connect to host box port 22: Connection refused":                                {Text: "Nothing accepted"},
		"ssh: Could not resolve hostname box: nodename nor servname provided, or not known":   {Text: "couldn’t be looked up"},
		"dev@box: Permission denied (publickey).":                                             {Text: "didn’t accept any sign-in", Auth: true, Permanent: true},
		"@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\nHost key verification failed.": {Text: "ssh-keygen -R '[resolved.example]:2200'", Permanent: true},
	} {
		t.Setenv("FAKE_SSH_FAILURE", says)
		_, err := Open(t.Context(), box, nil, 0, 0)
		f := AsFailure(err)
		if !strings.Contains(f.Text, want.Text) || f.Auth != want.Auth || f.Permanent != want.Permanent {
			t.Errorf("%q gave %+v", says, f)
		}
	}
}

func TestCancelEndsASignInThatWaitsForAnAnswer(t *testing.T) {
	useFakeSSH(t)
	t.Setenv("FAKE_SSH_PASSWORD", "x")
	ctx, cancel := context.WithCancel(t.Context())
	started := make(chan struct{})
	go func() { <-started; cancel() }()
	_, err := Open(ctx, box, func(ctx context.Context, _, _ string) (string, bool) {
		close(started)
		<-ctx.Done()
		return "", false
	}, 0, 0)
	if err == nil {
		t.Fatal("signed in")
	}
}
