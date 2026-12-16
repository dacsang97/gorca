package orcadserver

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

// No test reaches a real gh: a call that no test's fake answers fails at once, instead of
// running gh (network, sign-in, its 8-second timeout per call) on whatever machine runs the suite.
func init() {
	botWorkGH = func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("gh is not run in tests: install a fake")
	}
	ghAPI = func(context.Context, string, ghRequest) (ghReply, error) {
		return ghReply{}, errors.New("gh is not run in tests: install a fake")
	}
	// No test shows orcad's confirmation on the machine running the suite, or takes an installed
	// GOrca there for the test server's desktop: a test that needs them installs its own.
	ownerDialog = func(context.Context, string, string, string) error { return errNoOwnerDialog }
	fixedDesktopPaths = func() []string { return nil }
	verifyBundle = func(string) bool { return true } // a test's fake bundle is not signed
}

// botWorkWaitLimit bounds how long a test waits, as it ends, for the bot work it started.
const botWorkWaitLimit = 10 * time.Second

// waitBotWork waits for the server's background bot work to finish; past the limit the test fails
// at once with every goroutine's stack, so a stuck one names itself instead of hanging the suite.
func waitBotWork(t *testing.T, srv *runtimeServer) {
	t.Helper()
	// Automation runs a test started stop with it (a run waits up to an hour for its turn).
	srv.metaMu.Lock()
	svc := srv.automations
	srv.metaMu.Unlock()
	if svc != nil {
		svc.drainAllLanes()
	}
	srv.stopGroupRooms() // group turns a test started stop with it too
	done := make(chan struct{})
	go func() {
		srv.botWork.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(botWorkWaitLimit):
		buf := make([]byte, 1<<20)
		n := runtime.Stack(buf, true)
		t.Errorf("bot background work still running %v after the test:\n%s", botWorkWaitLimit, buf[:n])
	}
}
