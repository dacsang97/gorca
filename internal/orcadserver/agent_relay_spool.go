package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	// relayDiskFullWait is how long a relay that cannot pass its provider's output on waits
	// before it ends the provider.
	relayDiskFullWait  = time.Minute
	relayDiskFullRetry = 500 * time.Millisecond
	// relayHeldLimit bounds the output a relay keeps in memory while its file takes none.
	relayHeldLimit = 16 << 20
	relayHeldChunk = 256 << 10 // of one relay.readHeld reply

	diskFullReason = "the disk is full on the computer this chat runs on. Free up space there, then send your message again."

	// relayStateName is a file of one byte, made at launch and overwritten in place. On a full disk
	// nothing else can be relied on to get word to orcad: APFS then refuses even to rename or to
	// truncate a file.
	relayStateName        = "relay-state"
	relayStateNormal byte = '0'
	relayStateHolds  byte = '1' // lines are held in memory
	relayStateEnded  byte = '2' // the relay ended and had no room for its exit record
)

var errRelaySpoolStopped = errors.New("the relay is stopping")

// chatStartError says in words what a full disk kept a chat's agent from doing.
func chatStartError(err error) error {
	if orcad.IsDiskFull(err) {
		return errors.New(diskFullReason)
	}
	return err
}

type relaySpoolFile interface {
	io.Writer
	Truncate(size int64) error
}

// relaySpool keeps a provider's output lines for orcad: in the file it follows, and in memory from
// the first line the file could not take. Offsets count both as one stream. A line reaches the file
// whole or not at all: one lost without a word (the turn's end, say) would leave its chat working
// forever.
type relaySpool struct {
	file        relaySpoolFile // opened for appending
	wait, retry time.Duration
	limit       int // bytes held in memory before the provider has to wait
	// mark tells orcad whether lines are held here. It must not need room on the disk.
	mark func(held bool) error

	mu     sync.Mutex
	size   int64  // the end of the last whole line in the file
	held   []byte // the lines after size
	marked bool
	torn   bool  // the file ends inside a line that could not be taken back yet
	taken  int64 // how far orcad has read
	err    error // why the last write failed
}

// flushLocked moves held lines to the file, as many as it takes.
func (s *relaySpool) flushLocked() {
	if s.torn && s.file.Truncate(s.size) == nil {
		s.torn = false
	}
	if len(s.held) > 0 && !s.torn {
		n, err := s.file.Write(s.held)
		whole := n
		if err != nil {
			// Take back the piece of a line, or the next write would continue in the middle of it.
			whole = bytes.LastIndexByte(s.held[:n], '\n') + 1
			if n > whole {
				s.torn = s.file.Truncate(s.size+int64(whole)) != nil
			}
		}
		s.err = err
		s.size += int64(whole)
		s.held = append(s.held[:0], s.held[whole:]...)
	}
	if held := len(s.held) > 0; held != s.marked && s.mark(held) == nil {
		s.marked = held
	}
	if len(s.held) == 0 && cap(s.held) > 1<<20 {
		s.held = nil
	}
}

// writeLine adds line, which ends in a newline. Once memory is full too it waits for room; the
// provider meanwhile blocks on its own output.
func (s *relaySpool) writeLine(line []byte, stop <-chan struct{}) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	failing := len(s.held) > 0
	s.held = append(s.held, line...)
	if !failing {
		s.flushLocked() // otherwise retryUntil does, at its own pace
	}
	return s.waitLocked(stop, func() bool { return len(s.held) <= s.limit })
}

// finish waits, after the last line, until the file or orcad has all of them.
func (s *relaySpool) finish(stop <-chan struct{}) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitLocked(stop, func() bool {
		return len(s.held) == 0 || s.taken >= s.size+int64(len(s.held))
	})
}

// waitLocked waits until done, for as long as wait passes without lines moving on.
func (s *relaySpool) waitLocked(stop <-chan struct{}, done func() bool) error {
	last, size, taken := time.Now(), s.size, s.taken
	for !done() {
		if s.size != size || s.taken != taken {
			last, size, taken = time.Now(), s.size, s.taken
		}
		if time.Since(last) >= s.wait {
			return s.err
		}
		s.mu.Unlock()
		stopped := false
		select {
		case <-stop:
			stopped = true
		case <-time.After(min(s.retry, 50*time.Millisecond)):
		}
		s.mu.Lock()
		if stopped {
			return errRelaySpoolStopped
		}
	}
	return nil
}

// retryUntil keeps trying to move held lines to the file until done closes.
func (s *relaySpool) retryUntil(done <-chan struct{}) {
	ticker := time.NewTicker(s.retry)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
		}
		s.mu.Lock()
		if len(s.held) > 0 || s.marked {
			s.flushLocked()
		}
		s.mu.Unlock()
	}
}

// readHeld returns up to limit bytes of the stream from offset on, or none when they are in the file.
func (s *relaySpool) readHeld(offset int64, limit int) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := offset - s.size
	if at < 0 || at > int64(len(s.held)) {
		return nil
	}
	s.taken = max(s.taken, offset)
	rest := s.held[at:]
	return bytes.Clone(rest[:min(limit, len(rest))])
}

// relayHeldReader reads the lines a relay holds in memory, from offset on.
type relayHeldReader struct {
	ctx    context.Context
	cli    *orcarpc.LocalClient
	offset int64
	rest   []byte
}

func (r *relayHeldReader) Read(p []byte) (int, error) {
	if len(r.rest) == 0 {
		ctx, cancel := context.WithTimeout(r.ctx, relayWriteTimeout)
		defer cancel()
		var out relayHeldLines
		if err := r.cli.Call(ctx, "relay.readHeld", relayHeldParams{Offset: r.offset}, &out); err != nil {
			return 0, err
		}
		if len(out.Data) == 0 {
			return 0, io.EOF
		}
		r.rest = out.Data
		r.offset += int64(len(out.Data))
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

type relayHeldParams struct {
	Offset int64 `json:"offset"`
}

type relayHeldLines struct {
	Data []byte `json:"data"`
}

// prepareRelayForFullDisk writes the state file of a relay about to start.
func prepareRelayForFullDisk(relayDir string) error {
	return orcad.WritePrivateFileAtomic(filepath.Join(relayDir, relayStateName), []byte{relayStateNormal})
}

// setRelayState overwrites the one byte in the relay's state file.
func setRelayState(relayDir string, state byte) error {
	f, err := os.OpenFile(filepath.Join(relayDir, relayStateName), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteAt([]byte{state}, 0)
	return errors.Join(err, f.Close())
}

func relayState(relayDir string) byte {
	raw, err := os.ReadFile(filepath.Join(relayDir, relayStateName))
	if err != nil || len(raw) == 0 {
		return relayStateNormal
	}
	return raw[0]
}

// markRelayHeld is relaySpool.mark for relayDir.
func markRelayHeld(relayDir string) func(held bool) error {
	return func(held bool) error {
		if held {
			return setRelayState(relayDir, relayStateHolds)
		}
		return setRelayState(relayDir, relayStateNormal)
	}
}

// relayHoldsLines reports whether the relay of relayDir has lines its file does not.
func relayHoldsLines(relayDir string) bool { return relayState(relayDir) == relayStateHolds }

// publishRelayExit leaves the relay's exit record for orcad, or with no room for it, the word that
// the relay ended for that reason.
func publishRelayExit(relayDir string, rec relayExitRecord) {
	raw, _ := json.Marshal(rec)
	if err := orcad.WritePrivateFileAtomic(filepath.Join(relayDir, "exit.json"), raw); orcad.IsDiskFull(err) {
		_ = setRelayState(relayDir, relayStateEnded)
	}
}

// readRelayExit returns what publishRelayExit left; ok is false while there is nothing.
func readRelayExit(relayDir string) (rec relayExitRecord, ok bool) {
	raw, err := os.ReadFile(filepath.Join(relayDir, "exit.json"))
	if err == nil {
		return rec, json.Unmarshal(raw, &rec) == nil
	}
	if relayState(relayDir) == relayStateEnded {
		return relayExitRecord{ExitCode: 1, Error: diskFullReason}, true
	}
	return rec, false
}
