package orcadserver

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	// relayDiskFullWait is how long a relay holds its provider's output while the disk is full,
	// before it ends the provider.
	relayDiskFullWait  = time.Minute
	relayDiskFullRetry = 500 * time.Millisecond

	diskFullReason = "the disk is full on the computer this chat runs on. Free up space there, then send your message again."

	// relayDiskFullExitName holds the exit record of a relay the disk had no room for. It is
	// written at launch, because by then a new file could no longer be.
	relayDiskFullExitName = "exit-disk-full.json"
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

// relaySpool appends a provider's output lines to the file orcad follows. A line is written whole
// or not at all: one lost without a word (the turn's end, say) would leave its chat working forever.
type relaySpool struct {
	file        relaySpoolFile // opened for appending
	size        int64          // the end of the last whole line
	wait, retry time.Duration
}

// writeLine appends line, which ends in a newline. While the disk is full it tries again until
// wait is over or stop closes; the provider meanwhile blocks on its own output.
func (s *relaySpool) writeLine(line []byte, stop <-chan struct{}) error {
	var deadline time.Time
	for {
		n, err := s.file.Write(line)
		if err == nil {
			s.size += int64(n)
			return nil
		}
		if n > 0 {
			// Take the piece back, or the next try would continue in the middle of a line.
			if tErr := s.file.Truncate(s.size); tErr != nil {
				return errors.Join(err, tErr)
			}
		}
		if !orcad.IsDiskFull(err) {
			return err
		}
		now := time.Now()
		if deadline.IsZero() {
			deadline = now.Add(s.wait)
		}
		if !now.Before(deadline) {
			return err
		}
		select {
		case <-stop:
			return errRelaySpoolStopped
		case <-time.After(s.retry):
		}
	}
}

// prepareRelayDiskFullExit writes the record publishRelayExit falls back to.
func prepareRelayDiskFullExit(relayDir string) error {
	raw, _ := json.Marshal(relayExitRecord{ExitCode: 1, Error: diskFullReason})
	return orcad.WritePrivateFileAtomic(filepath.Join(relayDir, relayDiskFullExitName), raw)
}

// publishRelayExit leaves the relay's exit record for orcad. With no room for a new file, the
// record written at launch takes its place.
func publishRelayExit(relayDir string, rec relayExitRecord) {
	raw, _ := json.Marshal(rec)
	path := filepath.Join(relayDir, "exit.json")
	if err := orcad.WritePrivateFileAtomic(path, raw); orcad.IsDiskFull(err) {
		_ = os.Rename(filepath.Join(relayDir, relayDiskFullExitName), path)
	}
}
