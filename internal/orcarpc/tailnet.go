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

// TailnetHTTPClient routes a tailnet WebSocket through the verified owner IPC
// of its embedded Orcad node. A nil result keeps the normal host route.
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
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				lc, err := ConnectLocal(ctx, root)
				if err != nil && ensureRuntime != nil {
					meta, startErr := ensureRuntime(ctx)
					if startErr != nil {
						return nil, startErr
					}
					lc, err = NewLocalClientFromMetadata(meta)
					if err == nil {
						lc.SetUserDataRoot(root)
					}
				}
				if err != nil {
					return nil, err
				}
				lc.SetEnsureRuntime(ensureRuntime)
				return lc.dialTailnet(ctx, address)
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
