package orcad

import (
	"os"
	"os/exec"
)

// companionProcess is a launched orcad, whichever way it was started.
type companionProcess struct {
	pid       int
	startedAt int64
	exit      <-chan error
	proc      *os.Process
}

func (p *companionProcess) terminate() error {
	if p.proc == nil {
		return nil // Already exited before its PID was known.
	}
	return signalTerminate(p.proc)
}

// startChildCompanion starts orcad as a detached child of this process.
func startChildCompanion(cmd *exec.Cmd) (*companionProcess, error) {
	if err := StartCompanionDetached(cmd); err != nil {
		return nil, err
	}
	exit := make(chan error, 1)
	go func() { exit <- cmd.Wait() }()
	startedAt, _ := ProcessStartTimeMS(cmd.Process.Pid)
	return &companionProcess{pid: cmd.Process.Pid, startedAt: startedAt, exit: exit, proc: cmd.Process}, nil
}
