package orcad

import (
	"fmt"
	"os"
	"os/exec"
)

// companionProcess is a launched orcad, whichever way it was started.
type companionProcess struct {
	pid  int
	exit <-chan error
	proc *os.Process
}

func (p *companionProcess) terminate() error {
	if p.proc == nil {
		return nil // Already exited before its PID was known.
	}
	return signalTerminate(p.proc)
}

// companionExitError reports the exit code of an orcad that is not our child.
type companionExitError struct{ code int }

func (e *companionExitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }
func (e *companionExitError) ExitCode() int { return e.code }

// startChildCompanion starts orcad as a detached child of this process.
func startChildCompanion(cmd *exec.Cmd) (*companionProcess, error) {
	if err := StartCompanionDetached(cmd); err != nil {
		return nil, err
	}
	exit := make(chan error, 1)
	go func() { exit <- cmd.Wait() }()
	return &companionProcess{pid: cmd.Process.Pid, exit: exit, proc: cmd.Process}, nil
}
