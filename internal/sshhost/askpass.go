package sshhost

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

const askpassVariable = "GORCA_SSH_ASKPASS"

// AskFunc answers what ssh asks while it signs in; false gives up.
type AskFunc func(ctx context.Context, kind, text string) (answer string, ok bool)

// askpass answers the helper ssh starts for each question. The helper is this program again,
// which finds its way back by an address and a token in its environment.
type askpass struct {
	listener net.Listener
	token    string
	ctx      context.Context
	cancel   context.CancelFunc
	ask      AskFunc
	serving  sync.WaitGroup
}

type askpassRequest struct {
	Token, Text string
}

type askpassReply struct {
	Answer string
	OK     bool
}

func startAskpass(ctx context.Context, ask AskFunc) (*askpass, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	a := &askpass{listener: listener, token: rand.Text(), ask: ask}
	a.ctx, a.cancel = context.WithCancel(ctx)
	a.serving.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			a.serving.Go(func() { a.serve(conn) })
		}
	})
	return a, nil
}

func (a *askpass) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var req askpassRequest
	if json.NewDecoder(io.LimitReader(conn, 64<<10)).Decode(&req) != nil || subtle.ConstantTimeCompare([]byte(req.Token), []byte(a.token)) != 1 {
		return
	}
	// The helper ends with its ssh, and with it the question.
	_ = conn.SetReadDeadline(time.Time{})
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	go func() {
		buf := make([]byte, 16)
		for {
			if _, err := conn.Read(buf); err != nil {
				cancel()
				return
			}
		}
	}()
	answer, ok := a.ask(ctx, promptKind(req.Text), strings.TrimSpace(req.Text))
	_ = json.NewEncoder(conn).Encode(askpassReply{Answer: answer, OK: ok})
}

func (a *askpass) close() {
	a.cancel()
	_ = a.listener.Close()
	a.serving.Wait()
}

// environment is ssh's: it names the helper and how the helper gets back here.
func (a *askpass) environment() ([]string, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	vars := append(os.Environ(), askpassVariable+"="+a.listener.Addr().String()+" "+a.token,
		"SSH_ASKPASS="+self, "SSH_ASKPASS_REQUIRE=force")
	if os.Getenv("DISPLAY") == "" {
		// An ssh older than 8.4 uses the helper only with a display.
		vars = append(vars, "DISPLAY=:0")
	}
	return vars, nil
}

// promptKind tells a password and a key's passphrase, which stay the same, from a code that is
// good once.
func promptKind(text string) string {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "passphrase"):
		return "passphrase"
	case strings.Contains(lower, "one-time"), strings.Contains(lower, "verification"), strings.Contains(lower, "passcode"):
		return "verification"
	case strings.Contains(lower, "password"):
		return "password"
	}
	return "verification"
}

// RunAskpass is this program as ssh's helper. It reports false when it was not started as one.
func RunAskpass(args []string, out io.Writer) (code int, handled bool) {
	address, token, ok := strings.Cut(os.Getenv(askpassVariable), " ")
	if !ok || len(args) != 2 {
		return 0, false
	}
	if os.Getenv("SSH_ASKPASS_PROMPT") == "none" {
		// Only a notice, as to touch a security key: ssh ends the helper when it is done.
		time.Sleep(time.Minute)
		return 0, true
	}
	conn, err := net.DialTimeout("tcp4", address, 5*time.Second)
	if err != nil {
		return 1, true
	}
	defer conn.Close()
	var reply askpassReply
	if json.NewEncoder(conn).Encode(askpassRequest{Token: token, Text: args[1]}) != nil || json.NewDecoder(conn).Decode(&reply) != nil || !reply.OK {
		return 1, true
	}
	fmt.Fprintln(out, reply.Answer)
	return 0, true
}

// Secrets remembers, for as long as this program runs, the passwords and passphrases given for a
// host, so that a dropped connection comes back without asking.
type Secrets struct {
	mu    sync.Mutex
	known map[string]string
}

// Asker returns the AskFunc of one attempt to sign in. ask may be nil: nobody is there to answer.
func (s *Secrets) Asker(ask func(ctx context.Context, prompt orcarpc.SSHPrompt) (string, bool)) AskFunc {
	used := map[string]bool{}
	return func(ctx context.Context, kind, text string) (string, bool) {
		s.mu.Lock()
		known, ok := s.known[text]
		if ok && used[text] {
			// Asked again: it was wrong.
			delete(s.known, text)
			ok = false
		}
		used[text] = true
		s.mu.Unlock()
		if ok {
			return known, true
		}
		if ask == nil {
			return "", false
		}
		answer, ok := ask(ctx, orcarpc.SSHPrompt{ID: rand.Text(), Kind: kind, Text: text})
		if ok && kind != "verification" {
			s.mu.Lock()
			if s.known == nil {
				s.known = map[string]string{}
			}
			s.known[text] = answer
			s.mu.Unlock()
		}
		return answer, ok
	}
}

// Forget drops what was remembered.
func (s *Secrets) Forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.known = nil
}
