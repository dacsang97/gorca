package orcarpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const TailnetDialMethod = "gorca.tailnet.dial"

type TailnetStatus struct {
	Enabled           bool   `json:"enabled"`
	State             string `json:"state"`
	LoginURL          string `json:"loginUrl,omitempty"`
	Endpoint          string `json:"endpoint,omitempty"`
	DNSName           string `json:"dnsName,omitempty"`
	Account           string `json:"account,omitempty"`
	Tailnet           string `json:"tailnet,omitempty"`
	Tags              string `json:"tags,omitempty"`
	ControlServer     string `json:"controlServer,omitempty"`
	PreferredHostname string `json:"preferredHostname,omitempty"`
	AccountOnly       bool   `json:"accountOnly"`
}

type TailnetSettingsPatch struct {
	Hostname    *string `json:"hostname,omitempty"`
	AccountOnly *bool   `json:"accountOnly,omitempty"`
}

func (c *LocalClient) ConfigureTailnet(ctx context.Context, patch TailnetSettingsPatch) (TailnetStatus, error) {
	var status TailnetStatus
	err := c.Call(ctx, "gorca.tailnet.configure", patch, &status)
	return status, err
}

func (c *LocalClient) TailnetStatus(ctx context.Context) (TailnetStatus, error) {
	var st TailnetStatus
	err := c.Call(ctx, "gorca.tailnet.status", nil, &st)
	return st, err
}

func (c *LocalClient) SetTailnetEnabled(ctx context.Context, enabled bool) (TailnetStatus, error) {
	var st TailnetStatus
	err := c.Call(ctx, "gorca.tailnet.setEnabled", map[string]bool{"enabled": enabled}, &st)
	return st, err
}

func (c *LocalClient) SignOutTailnet(ctx context.Context) (TailnetStatus, error) {
	var st TailnetStatus
	err := c.Call(ctx, "gorca.tailnet.signOut", nil, &st)
	return st, err
}

// DialTailnetWithHostFallback tries dialEmbedded first when embeddedEnabled is
// true, falling back to the host OS network stack (for example host Tailscale)
// whenever embedded Tailscale is disabled, disconnected, or cannot reach the
// destination peer.
func DialTailnetWithHostFallback(
	ctx context.Context,
	network, address string,
	embeddedEnabled, hostTailnetActive bool,
	dialEmbedded func(context.Context, string) (net.Conn, error),
) (net.Conn, error) {
	if network == "" {
		network = "tcp"
	}
	hostDialer := &net.Dialer{Timeout: 10 * time.Second}
	if !embeddedEnabled || dialEmbedded == nil {
		return hostDialer.DialContext(ctx, network, address)
	}
	embCtx := ctx
	var cancel context.CancelFunc
	if hostTailnetActive {
		// Reserve budget for host Tailscale fallback during short probes (e.g. 5s sidebar refresh).
		capDur := 5 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			if half := time.Until(deadline) / 2; half < capDur {
				if half < 1500*time.Millisecond {
					capDur = 1500 * time.Millisecond
				} else {
					capDur = half
				}
			}
		}
		embCtx, cancel = context.WithTimeout(ctx, capDur)
	}
	conn, embErr := dialEmbedded(embCtx, address)
	if cancel != nil {
		cancel()
	}
	if embErr == nil {
		return conn, nil
	}
	if ctx.Err() != nil {
		return nil, embErr
	}
	hostConn, hostErr := hostDialer.DialContext(ctx, network, address)
	if hostErr == nil {
		return hostConn, nil
	}
	if hostTailnetActive {
		return nil, hostErr
	}
	return nil, embErr
}

// TailnetHTTPClient routes a tailnet WebSocket through the verified owner IPC
// of its embedded Orcad node when enabled, falling back to the normal host
// network (such as an active host Tailscale daemon) if the embedded node is
// disconnected or cannot reach the target peer. A nil result keeps the normal
// host route directly.
func TailnetHTTPClient(endpoint, root string, ensureRuntime func(context.Context) (*orcad.RuntimeMetadata, error)) *http.Client {
	u, err := url.Parse(endpoint)
	if err != nil || orcad.TailnetHost(u.Hostname()) == "" || !orcad.TailnetEnabled(root) {
		return nil
	}
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DisableKeepAlives:   true,
			TLSHandshakeTimeout: 10 * time.Second,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return DialTailnetWithHostFallback(
					ctx,
					network,
					address,
					orcad.TailnetEnabled(root),
					orcad.DetectTailscaleIPv4() != "",
					func(dCtx context.Context, addr string) (net.Conn, error) {
						var lc *LocalClient
						meta, mErr := orcad.ReadRuntimeMetadata(root)
						if mErr == nil && meta != nil && (meta.PID <= 0 || orcad.IsSameLiveProcess(meta.PID, meta.StartedAt)) {
							lc, mErr = NewLocalClientFromMetadata(meta)
							if mErr == nil && ensureRuntime != nil {
								lc.SetUserDataRoot(root)
							}
						} else if mErr == nil {
							mErr = errors.New("orcarpc/tailnet: stale local runtime metadata")
						}
						if mErr != nil && ensureRuntime != nil {
							startedMeta, startErr := ensureRuntime(dCtx)
							if startErr != nil {
								return nil, startErr
							}
							lc, mErr = NewLocalClientFromMetadata(startedMeta)
							if mErr == nil {
								lc.SetUserDataRoot(root)
							}
						}
						if mErr != nil {
							return nil, mErr
						}
						lc.SetEnsureRuntime(ensureRuntime)
						defer lc.Close()
						return lc.dialTailnet(dCtx, addr)
					},
				)
			},
		},
	}
}

type tailnetConn struct {
	net.Conn
	r *bufio.Reader
}

func (c tailnetConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func (c *LocalClient) dialTailnet(ctx context.Context, address string) (net.Conn, error) {
	c.mu.RLock()
	ep, expected := c.endpoint, c.expected
	c.mu.RUnlock()
	conn, err := dialLocalEndpoint(ctx, ep, expected)
	if err != nil {
		conn, err = c.recoverConn(ctx)
		if err != nil {
			return nil, err
		}
	}
	tunnel, err := c.beginTailnetTunnel(ctx, conn, address)
	if err != nil {
		_ = conn.Close()
	}
	return tunnel, err
}

func (c *LocalClient) beginTailnetTunnel(ctx context.Context, conn net.Conn, address string) (net.Conn, error) {
	c.mu.RLock()
	token, expected := c.authToken, c.expected
	c.mu.RUnlock()
	deadline := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	const id = "tailnet"
	if err := json.NewEncoder(conn).Encode(Request{
		ID: id, AuthToken: token, Method: TailnetDialMethod, Params: address,
	}); err != nil {
		return nil, err
	}
	r := bufio.NewReader(conn)
	line, err := r.ReadSlice('\n')
	if err != nil {
		return nil, err
	}
	var reply Response
	if json.Unmarshal(line, &reply) != nil || reply.ID != id || reply.Meta == nil || reply.Meta.RuntimeID != expected.RuntimeID {
		return nil, errors.New("invalid embedded Tailscale dial response")
	}
	if !reply.OK {
		if reply.Error != nil {
			return nil, reply.Error
		}
		return nil, errors.New("embedded Tailscale dial refused")
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	if !stop() || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if r.Buffered() == 0 {
		return conn, nil
	}
	return tailnetConn{Conn: conn, r: r}, nil
}

func isTailnetOwnerMethod(method string) bool { return strings.HasPrefix(method, "gorca.tailnet.") }
