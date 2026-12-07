//go:build darwin

package orcadserver

import (
	"context"
	"errors"
	"os/exec"
	"os/user"
	"strings"
	"time"
)

// defaultLoginShellLookup reads the account's login shell from Directory
// Services, the source Terminal.app uses ("Default login shell").
func defaultLoginShellLookup() (string, error) {
	u, err := user.Current()
	if err != nil || u.Username == "" {
		return "", errors.New("current user unknown")
	}
	if s := directoryServicesField("UserShell:", "dscl", ".", "-read", "/Users/"+u.Username, "UserShell"); s != "" {
		return s, nil
	}
	// Network/AD accounts are absent from the local node; the cache resolves every node.
	if s := directoryServicesField("shell:", "dscacheutil", "-q", "user", "-a", "name", u.Username); s != "" {
		return s, nil
	}
	return "", errors.New("login shell not found in Directory Services")
}

func directoryServicesField(prefix, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(out)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), prefix); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
