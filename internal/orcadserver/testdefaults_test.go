package orcadserver

import (
	"context"
	"errors"
)

// No test reaches a real gh: a call that no test's fake answers fails at once, instead of
// running gh (network, sign-in, its 8-second timeout per call) on whatever machine runs the suite.
func init() {
	botWorkGH = func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("gh is not run in tests: install a fake")
	}
}
