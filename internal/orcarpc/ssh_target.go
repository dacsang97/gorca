package orcarpc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// The connection statuses of an SSH host, as Orca names them.
const (
	SSHDisconnected       = "disconnected"
	SSHConnecting         = "connecting"
	SSHAuthFailed         = "auth-failed"
	SSHConnected          = "connected"
	SSHReconnecting       = "reconnecting"
	SSHReconnectionFailed = "reconnection-failed"
	SSHError              = "error"
)

// The steps of connecting to an SSH host, in SSHTarget.Phase.
const (
	SSHPhaseConnecting = "connecting"
	SSHPhaseDeploying  = "deploying"
	SSHPhaseStarting   = "starting"
	SSHPhasePairing    = "pairing"
)

// SSHTarget is a saved SSH host and, while the runtime runs, how its connection does.
type SSHTarget struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Host     string `json:"host"`
	Port     int    `json:"port,omitempty"`
	Username string `json:"username,omitempty"`
	// ConfigHost is the Host of ~/.ssh/config to connect as, when it is not Host itself.
	ConfigHost   string `json:"configHost,omitempty"`
	IdentityFile string `json:"identityFile,omitempty"`
	ProxyCommand string `json:"proxyCommand,omitempty"`
	JumpHost     string `json:"jumpHost,omitempty"`
	// ReconnectOnLaunch is on unless it is false.
	ReconnectOnLaunch *bool `json:"reconnectOnLaunch,omitempty"`
	// MachineID is the saved machine the host became when it first connected.
	MachineID string `json:"machineId,omitempty"`

	ConnectionStatus string `json:"connectionStatus,omitempty"`
	Connected        bool   `json:"connected,omitempty"`
	Phase            string `json:"phase,omitempty"`
	// Progress is how much of the server was copied to the host, in percent.
	Progress int    `json:"progress,omitempty"`
	Error    string `json:"error,omitempty"`
	// Notice is something about a working connection the user should know.
	Notice string     `json:"notice,omitempty"`
	Prompt *SSHPrompt `json:"prompt,omitempty"`
}

// SSHPrompt is a question ssh asks while it signs in. Its answer is never stored.
type SSHPrompt struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // "password", "passphrase" or "verification"
	Text string `json:"text"`
}

// Reconnects reports whether the host is connected again when GOrca starts.
func (t SSHTarget) Reconnects() bool { return t.ReconnectOnLaunch == nil || *t.ReconnectOnLaunch }

// Busy reports whether the host's connection is changing.
func (t SSHTarget) Busy() bool {
	return t.Prompt != nil || t.ConnectionStatus == SSHConnecting || t.ConnectionStatus == SSHReconnecting
}

// Destination is what ssh connects to: the config's Host, or else the host name.
func (t SSHTarget) Destination() string {
	if t.ConfigHost != "" {
		return t.ConfigHost
	}
	return t.Host
}

// Address is the host as a person writes it: user@host:port.
func (t SSHTarget) Address() string {
	host := t.Host
	if t.Port != 0 && t.Port != 22 {
		host = net.JoinHostPort(host, strconv.Itoa(t.Port))
	}
	if t.Username != "" {
		host = t.Username + "@" + host
	}
	return host
}

// SSHConfigHost is a Host of the user's ~/.ssh/config.
type SSHConfigHost struct {
	Alias    string `json:"alias"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Username string `json:"username,omitempty"`
}

var sshURLPort = regexp.MustCompile(`(?i)^ssh://(?:([^@/?#]*)@)?(\[[^\]]+\]|[^:/?#]+)(?::([^/?#]*))?(?:[/?#]|$)`)

// ParseSSHHost reads what a person types for a host: a name or alias, user@host, host:port,
// [ipv6]:port or an ssh:// URL. port is 0 when it names none.
func ParseSSHHost(input string) (host, username string, port int, err error) {
	input = strings.TrimSpace(input)
	portText, hasPort := "", false
	if m := sshURLPort.FindStringSubmatch(input); m != nil {
		username, host, portText = m[1], strings.Trim(m[2], "[]"), m[3]
		hasPort = portText != ""
		if decoded, dErr := url.PathUnescape(username); dErr == nil {
			username = decoded
		}
	} else {
		if at := strings.LastIndexByte(input, '@'); at > 0 {
			username, input = strings.TrimSpace(input[:at]), strings.TrimSpace(input[at+1:])
		}
		host = input
		if end := strings.IndexByte(input, ']'); strings.HasPrefix(input, "[") && end > 1 {
			host = input[1:end]
			portText, hasPort = strings.CutPrefix(input[end+1:], ":")
		} else if strings.Count(input, ":") == 1 {
			host, portText, hasPort = strings.Cut(input, ":")
		}
	}
	if host == "" {
		return "", "", 0, errors.New("Host or SSH config alias is required.")
	}
	if hasPort {
		if port, err = ParseSSHPort(portText); err != nil {
			return "", "", 0, err
		}
	}
	return host, username, port, nil
}

// ParseSSHPort reads a port a person types.
func ParseSSHPort(text string) (int, error) {
	port, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("Port must be between 1 and 65535.")
	}
	return port, nil
}

// Normalize checks a host to save and fills in what follows from the rest.
func (t *SSHTarget) Normalize() error {
	host, user, port, err := ParseSSHHost(t.Host)
	if err != nil {
		return err
	}
	t.Host = host
	if t.Username = strings.TrimSpace(t.Username); t.Username == "" {
		t.Username = user
	}
	if port != 0 && (t.Port == 0 || t.Port == 22) {
		t.Port = port
	}
	if t.Port == 0 {
		t.Port = 22
	}
	if t.Port < 1 || t.Port > 65535 {
		return errors.New("Port must be between 1 and 65535.")
	}
	if t.ConfigHost = strings.TrimSpace(t.ConfigHost); strings.EqualFold(t.ConfigHost, t.Host) {
		t.ConfigHost = ""
	}
	t.IdentityFile, t.ProxyCommand, t.JumpHost = strings.TrimSpace(t.IdentityFile), strings.TrimSpace(t.ProxyCommand), strings.TrimSpace(t.JumpHost)
	for _, word := range []string{t.Host, t.Username, t.ConfigHost, t.JumpHost} {
		// ssh would read these as options, or split them.
		if strings.HasPrefix(word, "-") || strings.ContainsAny(word, " \t\r\n\x00") {
			return errors.New("Host, username and jump host cannot start with “-” or contain spaces.")
		}
	}
	if strings.ContainsAny(t.IdentityFile+t.ProxyCommand, "\r\n\x00") {
		return errors.New("Identity file and proxy command must be a single line.")
	}
	if t.Label = strings.TrimSpace(t.Label); t.Label == "" {
		t.Label = t.ConfigHost
	}
	if t.Label == "" {
		t.Label = t.Address()
	}
	return nil
}

// SameSSHHost reports whether two saved hosts are one: the same config alias, or the same address.
func SameSSHHost(a, b SSHTarget) bool {
	if a.ConfigHost != "" || b.ConfigHost != "" {
		return strings.EqualFold(a.Destination(), b.Destination())
	}
	return strings.EqualFold(a.Host, b.Host) && a.Port == b.Port &&
		(a.Username == "" || b.Username == "" || a.Username == b.Username)
}

func sshTargetInput(target SSHTarget) map[string]any {
	reconnect := target.Reconnects()
	return map[string]any{
		"label": target.Label, "host": target.Host, "port": target.Port, "username": target.Username,
		"configHost": target.ConfigHost, "identityFile": target.IdentityFile, "proxyCommand": target.ProxyCommand,
		"jumpHost": target.JumpHost, "reconnectOnLaunch": reconnect,
	}
}

func (c *Client) SSHListEditableTargets(ctx context.Context) ([]SSHTarget, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "ssh.listEditableTargets", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var direct []SSHTarget
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Targets []SSHTarget `json:"targets"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Targets, nil
}

func (c *Client) SSHAddTarget(ctx context.Context, target SSHTarget) (*SSHTarget, error) {
	var res struct {
		Target *SSHTarget `json:"target"`
	}
	if err := c.Call(ctx, "ssh.addTarget", map[string]any{"target": sshTargetInput(target)}, &res); err != nil {
		return nil, err
	}
	if res.Target == nil || res.Target.ID == "" {
		return nil, errors.New("the runtime did not save the SSH host")
	}
	return res.Target, nil
}

func (c *Client) SSHUpdateTarget(ctx context.Context, target SSHTarget) error {
	return c.Call(ctx, "ssh.updateTarget", map[string]any{"targetId": target.ID, "target": sshTargetInput(target)}, nil)
}

func (c *Client) SSHRemoveTarget(ctx context.Context, targetID string) error {
	return c.Call(ctx, "ssh.removeTarget", map[string]any{"targetId": targetID}, nil)
}

// SSHConnect begins connecting to a host and returns at once: the host's status tells how it goes,
// and its Prompt what ssh asks the user.
func (c *Client) SSHConnect(ctx context.Context, targetID string) error {
	return c.Call(ctx, "gorca.ssh.connect", map[string]any{"targetId": targetID}, nil)
}

// SSHDisconnect ends a host's connection, or the attempt to make one. What runs on the host goes on.
func (c *Client) SSHDisconnect(ctx context.Context, targetID string) error {
	return c.Call(ctx, "gorca.ssh.disconnect", map[string]any{"targetId": targetID}, nil)
}

// SSHTest signs in to a host and out again.
func (c *Client) SSHTest(ctx context.Context, targetID string) error {
	return c.Call(ctx, "gorca.ssh.test", map[string]any{"targetId": targetID}, nil)
}

// SSHAnswerPrompt answers a host's prompt, or gives it up.
func (c *Client) SSHAnswerPrompt(ctx context.Context, targetID, promptID, answer string, cancel bool) error {
	return c.Call(ctx, "gorca.ssh.answerPrompt", map[string]any{"targetId": targetID, "promptId": promptID, "answer": answer, "cancel": cancel}, nil)
}

// SSHConfigHosts lists the Hosts of this computer's ~/.ssh/config.
func (c *Client) SSHConfigHosts(ctx context.Context) ([]SSHConfigHost, error) {
	var res struct {
		Hosts []SSHConfigHost `json:"hosts"`
	}
	err := c.Call(ctx, "gorca.ssh.configHosts", map[string]any{}, &res)
	return res.Hosts, err
}
