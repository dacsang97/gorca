package orcad

import "os/exec"

// companionProcess is a launched orcad, whichever way it was started.
type companionProcess struct {
	pid       int
	startedAt int64
	exit      <-chan error
}

// startChildCompanion starts orcad as a detached child of this process.
func startChildCompanion(cmd *exec.Cmd) (*companionProcess, error) {
	if err := StartCompanionDetached(cmd); err != nil {
		return nil, err
	}
	exit := make(chan error, 1)
	go func() { exit <- cmd.Wait() }()
	startedAt, _ := ProcessStartTimeMS(cmd.Process.Pid)
	return &companionProcess{pid: cmd.Process.Pid, startedAt: startedAt, exit: exit}, nil
}
