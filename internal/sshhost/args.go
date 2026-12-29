// Package sshhost runs GOrca on a host reached over SSH, as Orca does: one system ssh process signs
// in, copies GOrca's server to the host, starts it there and carries the tunnel to it.
package sshhost

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// destinationArgs are the arguments that name a host, from its saved settings. What they leave
// out, the user's ssh config decides.
func destinationArgs(t orcarpc.SSHTarget) []string {
	var args []string
	if t.Port != 0 && t.Port != 22 {
		// A saved 22 is only the default: the config's Port wins over it.
		args = append(args, "-p", strconv.Itoa(t.Port))
	}
	if t.Username != "" {
		args = append(args, "-l", t.Username)
	}
	if t.IdentityFile != "" {
		args = append(args, "-i", expandHome(t.IdentityFile))
	}
	if t.ProxyCommand != "" {
		args = append(args, "-o", "ProxyCommand="+t.ProxyCommand)
	}
	if t.JumpHost != "" {
		args = append(args, "-o", "ProxyJump="+t.JumpHost)
	}
	return append(args, "--", t.Destination())
}

// sessionArgs are the arguments of the one ssh process a connection is.
func sessionArgs(t orcarpc.SSHTarget, acceptNewKeys bool, localPort, remotePort int) []string {
	args := []string{
		"-T",
		"-o", "ConnectTimeout=15",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3",
		// The tunnel must end with this process, so it never joins or becomes a shared connection.
		"-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "RemoteCommand=none", "-o", "RequestTTY=no",
		// A forward of the user's own config may be taken by another terminal of theirs.
		"-o", "ExitOnForwardFailure=no",
	}
	if acceptNewKeys {
		args = append(args, "-o", "StrictHostKeyChecking=accept-new")
	}
	if localPort > 0 {
		args = append(args, "-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, remotePort))
	}
	return append(append(args, destinationArgs(t)...), "exec /bin/sh")
}

func expandHome(path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return home + "/" + rest
		}
	}
	return path
}

// resolveConfig reads what ssh itself makes of a host's settings and the user's config.
func resolveConfig(ctx context.Context, t orcarpc.SSHTarget) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", append([]string{"-G"}, destinationArgs(t)...)...)
	hideWindow(cmd)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	config := map[string]string{}
	for lines := bufio.NewScanner(bytes.NewReader(out)); lines.Scan(); {
		key, value, _ := strings.Cut(lines.Text(), " ")
		if _, seen := config[key]; !seen {
			config[key] = value
		}
	}
	return config, nil
}

// acceptsNewKeys: a first connection remembers the host's key, unless the user's config says how
// keys are checked. A changed key is refused either way.
func acceptsNewKeys(config map[string]string) bool {
	v := config["stricthostkeychecking"]
	return v == "" || v == "ask"
}
