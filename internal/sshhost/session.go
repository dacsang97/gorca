package sshhost

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// signInTimeout is how long a sign-in may take, the user's answers included.
const signInTimeout = 5 * time.Minute

// Session is a signed-in ssh process. Its standard streams are a shell on the host, and it carries
// the tunnel. When it ends, for any reason, so does the tunnel; when this program ends, its shell
// reads the end of its input and ends too.
type Session struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	lines   chan string
	marker  string
	stderr  *tail
	askpass *askpass
	known   string

	run      sync.Mutex
	done     chan struct{}
	closeOne sync.Once
}

// Open signs in to a host. With a localPort, connections to it reach remotePort on the host's
// loopback for as long as the session lives.
func Open(ctx context.Context, t orcarpc.SSHTarget, ask AskFunc, localPort, remotePort int) (*Session, error) {
	if _, err := exec.LookPath("ssh"); err != nil {
		return nil, permanent("GOrca uses this computer’s ssh command, which was not found. Install OpenSSH, then connect again.")
	}
	config, _ := resolveConfig(ctx, t)
	helper, err := startAskpass(context.WithoutCancel(ctx), ask)
	if err != nil {
		return nil, err
	}
	s := &Session{
		lines: make(chan string, 64), marker: "gorca-" + rand.Text(), stderr: &tail{}, askpass: helper,
		known: t.Destination(), done: make(chan struct{}),
	}
	if host := config["hostname"]; host != "" {
		s.known = host
		if port := config["port"]; port != "" && port != "22" {
			s.known = "'[" + host + "]:" + port + "'"
		}
	}
	s.cmd = exec.Command("ssh", sessionArgs(t, acceptsNewKeys(config), localPort, remotePort)...)
	hideWindow(s.cmd)
	s.cmd.WaitDelay = 2 * time.Second
	s.cmd.Stderr = s.stderr
	if s.cmd.Env, err = helper.environment(); err != nil {
		helper.close()
		return nil, err
	}
	stdout, err := s.cmd.StdoutPipe()
	if err == nil {
		s.stdin, err = s.cmd.StdinPipe()
	}
	if err == nil {
		err = s.cmd.Start()
	}
	if err != nil {
		helper.close()
		return nil, err
	}
	go s.read(stdout)
	signIn, cancel := context.WithTimeout(ctx, signInTimeout)
	defer cancel()
	// What the host prints at sign-in comes before the first marker.
	if _, err := s.Run(signIn, ":"); err != nil {
		s.Close()
		if ctx.Err() == nil && signIn.Err() != nil {
			err = &Failure{Text: "The SSH connection didn’t finish in time. Connect again."}
		}
		return nil, err
	}
	return s, nil
}

func (s *Session) read(stdout io.Reader) {
	exited := make(chan struct{})
	go func() {
		// Wait also closes our end of the pipes, which a process that ssh left behind may keep open.
		_ = s.cmd.Wait()
		close(exited)
	}()
	r := bufio.NewReaderSize(stdout, 64<<10)
	for {
		line, err := r.ReadString('\n')
		if line != "" {
			s.lines <- strings.TrimRight(line, "\r\n")
		}
		if err != nil {
			break
		}
	}
	_ = s.stdin.Close()
	<-exited
	close(s.done)
	close(s.lines)
	s.askpass.close()
}

// Done is closed when the connection has ended.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err says why the connection ended.
func (s *Session) Err() error { return describeFailure(s.stderr.String(), s.known) }

// Close ends the connection.
func (s *Session) Close() {
	s.closeOne.Do(func() {
		_ = s.stdin.Close()
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		// Let the reader finish, though nobody listens any more.
		go func() {
			for range s.lines {
			}
		}()
	})
	<-s.done
}

// Run runs a script in the host's /bin/sh and returns what it printed.
func (s *Session) Run(ctx context.Context, script string) (string, error) {
	s.run.Lock()
	defer s.run.Unlock()
	if _, err := fmt.Fprintf(s.stdin, "( %s\n) </dev/null 2>&1; printf '\\n%s %%s\\n' \"$?\"\n", script, s.marker); err != nil {
		return "", s.lost()
	}
	return s.result(ctx)
}

// upload gives r, of size bytes, to a one-line script as its input.
func (s *Session) upload(ctx context.Context, script string, r io.Reader, size int64, progress func(percent int)) error {
	s.run.Lock()
	defer s.run.Unlock()
	// The shell may read ahead of the line it runs, so the bytes follow only once that line runs.
	if _, err := fmt.Fprintf(s.stdin, "printf '\\n%s ready\\n'; head -c %d | ( %s ) 2>&1; printf '\\n%s %%s\\n' \"$?\"\n", s.marker, size, script, s.marker); err != nil {
		return s.lost()
	}
	if _, status, err := s.until(ctx); err != nil {
		return err
	} else if status != "ready" {
		return errors.New("the host could not receive GOrca’s server")
	}
	sent := make(chan error, 1)
	go func() {
		_, err := io.Copy(s.stdin, &progressReader{r: io.LimitReader(r, size), size: size, report: progress})
		sent <- err
	}()
	select {
	case <-ctx.Done():
		s.Close()
		<-sent
		return ctx.Err()
	case err := <-sent:
		if err != nil {
			return s.lost()
		}
	}
	_, err := s.result(ctx)
	return err
}

func (s *Session) result(ctx context.Context) (string, error) {
	out, status, err := s.until(ctx)
	if err != nil {
		return "", err
	}
	if code, cErr := strconv.Atoi(status); cErr != nil || code != 0 {
		reason := lastReason(out)
		if reason == "" {
			reason = "exit status " + status
		}
		return out, fmt.Errorf("the host answered: %s", reason)
	}
	return out, nil
}

// until reads to the next marker.
func (s *Session) until(ctx context.Context) (out, status string, err error) {
	var lines []string
	size := 0
	for {
		select {
		case <-ctx.Done():
			// The answer still to come would be taken for the next script's.
			s.Close()
			return "", "", ctx.Err()
		case line, ok := <-s.lines:
			if !ok {
				return "", "", s.lost()
			}
			if status, ok := strings.CutPrefix(line, s.marker+" "); ok {
				return strings.TrimSpace(strings.Join(lines, "\n")), status, nil
			}
			if size += len(line); size < 1<<20 {
				lines = append(lines, line)
			}
		}
	}
}

func (s *Session) lost() error {
	select {
	case <-s.done:
	case <-time.After(3 * time.Second):
	}
	return s.Err()
}

type progressReader struct {
	r          io.Reader
	size, done int64
	last       int
	report     func(int)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if percent := int(p.done * 100 / max(p.size, 1)); percent > p.last && p.report != nil {
		p.last = percent
		p.report(percent)
	}
	return n, err
}

// tail keeps the end of what is written to it.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if extra := len(t.buf) - 16<<10; extra > 0 {
		t.buf = append([]byte(nil), t.buf[extra:]...)
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

func quote(word string) string { return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'" }
