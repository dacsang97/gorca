package sshhost

import (
	"errors"
	"regexp"
	"strings"
)

// Failure is why a host could not be connected, led by what to do about it.
type Failure struct {
	Text string
	// Auth: the host accepted none of the ways to sign in.
	Auth bool
	// Permanent: trying again without the user changing something gives the same.
	Permanent bool
}

func (f *Failure) Error() string { return f.Text }

var failures = []struct {
	pattern *regexp.Regexp
	next    string
	auth    bool
}{
	{regexp.MustCompile(`(?i)incorrect passphrase|bad passphrase|bad decrypt`), "GOrca couldn’t unlock the SSH key. Check its passphrase, then connect again.", true},
	{regexp.MustCompile(`(?i)permission denied|too many authentication failures|no supported authentication`), "The host didn’t accept any sign-in GOrca offered. Check the user name and the key, ssh-agent or password for this host, then connect again.", true},
	{regexp.MustCompile(`(?i)connection refused`), "Nothing accepted the SSH connection at this address. Check the host name and port, and that sshd is running on the host.", false},
	{regexp.MustCompile(`(?i)could not resolve hostname|name or service not known|nodename nor servname`), "The host name couldn’t be looked up. Check the name and your network connection.", false},
	{regexp.MustCompile(`(?i)no route to host|network is unreachable`), "There’s no network route to the host. Check your network or VPN, then connect again.", false},
	{regexp.MustCompile(`(?i)timed out|timeout`), "The connection didn’t finish in time. Check that the host is reachable from this computer (network, VPN, firewall), then connect again.", false},
}

// describeFailure reads ssh's own words. known is the name the host's key is remembered by.
func describeFailure(stderr, known string) *Failure {
	reason := lastReason(stderr)
	if strings.Contains(stderr, "REMOTE HOST IDENTIFICATION HAS CHANGED") {
		return &Failure{Permanent: true, Text: "The host’s SSH key changed since you last connected, so GOrca did not sign in. If you expected this, run ssh-keygen -R " + known + " in a terminal, then connect again. If not, someone may be intercepting the connection."}
	}
	if strings.Contains(strings.ToLower(stderr), "host key verification failed") {
		return &Failure{Permanent: true, Text: "SSH couldn’t confirm this host’s identity. Run ssh to this host in a terminal to see why and trust or update its key, then connect again. (" + reason + ")"}
	}
	for _, f := range failures {
		if f.pattern.MatchString(stderr) {
			return &Failure{Text: f.next + " (" + reason + ")", Auth: f.auth, Permanent: f.auth}
		}
	}
	if reason == "" {
		reason = "ssh ended without saying why."
	}
	return &Failure{Text: "The SSH connection failed: " + reason}
}

// lastReason is the last line ssh said that is not only a notice.
func lastReason(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" && !strings.HasPrefix(line, "Warning: Permanently added") {
			return line
		}
	}
	return ""
}

// permanent is a failure only the user can do something about.
func permanent(text string) error { return &Failure{Text: text, Permanent: true} }

// AsFailure is err as a Failure.
func AsFailure(err error) *Failure {
	var f *Failure
	if errors.As(err, &f) {
		return f
	}
	return &Failure{Text: err.Error()}
}
