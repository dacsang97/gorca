package orcadserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
)

var detectHostTailscaleIPv4 = orcad.DetectTailscaleIPv4

type tailnetService struct {
	ctx           context.Context
	root          string
	port          int
	handler       http.Handler
	settings      tailnetSettings
	controlURL    string
	controlServer string
	mu            sync.Mutex
	node          *tailnetNode
}

type tailnetSettings struct {
	Hostname    string `json:"hostname"`
	AccountOnly bool   `json:"accountOnly"`
}

const tailnetSettingsFile = "embedded-tailnet-settings.json"

type tailnetNode struct {
	server *tsnet.Server
	cancel context.CancelFunc
	ready  chan struct{} // client is immutable once ready is closed
	done   chan struct{}
	client *local.Client
}

// start and stop are serialized so two nodes never share one state directory.
func (s *tailnetService) start() {
	if s.node != nil {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	n := &tailnetNode{cancel: cancel, ready: make(chan struct{}), done: make(chan struct{})}
	s.node = n
	settings := s.settings
	go func() {
		defer close(n.done)
		dir := filepath.Join(s.root, "embedded-tailnet")
		if err := orcad.EnsurePrivateDir(dir); err != nil {
			close(n.ready)
			return
		}
		server := &tsnet.Server{Dir: dir, Hostname: settings.Hostname, ControlURL: s.controlURL, UserLogf: func(string, ...any) {}}
		defer server.Close()
		client, err := server.LocalClient()
		if err != nil {
			close(n.ready)
			return
		}
		ln, err := server.Listen("tcp", ":"+strconv.Itoa(s.port))
		if err != nil {
			close(n.ready)
			return
		}
		handler := s.handler
		if settings.AccountOnly {
			handler = tailnetAccountGuard(client, s.handler)
		}
		h := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
			BaseContext:       func(net.Listener) context.Context { return ctx },
		}
		stop := context.AfterFunc(ctx, func() { _ = h.Close() })
		defer stop()
		n.server, n.client = server, client
		close(n.ready)
		_ = h.Serve(ln)
	}()
}

// tailnetAccountGuard admits only peers signed in to this node's own,
// untagged Tailscale account.
func tailnetAccountGuard(client *local.Client, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		self, err := client.StatusWithoutPeers(ctx)
		if err != nil || self.BackendState != ipn.Running.String() || self.Self == nil || self.Self.IsTagged() || self.Self.UserID == 0 {
			http.Error(w, "Tailscale account could not be verified", http.StatusForbidden)
			return
		}
		peer, err := client.WhoIs(ctx, r.RemoteAddr)
		if err != nil || peer.Node == nil || peer.Node.IsTagged() || peer.Node.User != self.Self.UserID {
			http.Error(w, "This node only accepts its own Tailscale account", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// accountOnly reports whether the node admits only its own Tailscale account.
func (s *tailnetService) accountOnly() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings.AccountOnly
}

func (s *tailnetService) stop() {
	if n := s.node; n != nil {
		n.cancel()
		<-n.done
		s.node = nil
	}
}

func (s *tailnetService) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop()
}

func (s *tailnetService) currentNode() *tailnetNode {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.node
}

func (s *tailnetService) status(ctx context.Context) orcarpc.TailnetStatus {
	out := orcarpc.TailnetStatus{State: "disabled"}
	if s == nil {
		return out
	}
	s.mu.Lock()
	n := s.node
	out.PreferredHostname, out.ControlServer, out.AccountOnly = s.settings.Hostname, s.controlServer, s.settings.AccountOnly
	s.mu.Unlock()
	if n == nil {
		return out
	}
	out.Enabled, out.State = true, "starting"
	select {
	case <-n.ready:
	default:
		return out
	}
	out.State = "error"
	if n.client == nil {
		return out
	}
	st, err := n.client.StatusWithoutPeers(ctx)
	if err != nil {
		return out
	}
	switch st.BackendState {
	case ipn.Running.String():
		for _, ip := range st.TailscaleIPs {
			// Prefer IPv4 for compatibility with mobile pairing clients.
			out.Endpoint = "ws://" + netip.AddrPortFrom(ip, uint16(s.port)).String()
			if ip.Is4() {
				break
			}
		}
		if out.Endpoint != "" {
			out.State = "running"
		}
	case ipn.NeedsLogin.String():
		out.State, out.LoginURL = "needs-login", st.AuthURL
	case ipn.NeedsMachineAuth.String():
		out.State = "needs-approval"
	case ipn.Starting.String(), ipn.NoState.String():
		out.State = "starting"
	case ipn.Stopped.String():
		out.State = "stopped"
	}
	if st.Self != nil {
		out.DNSName = strings.TrimSuffix(st.Self.DNSName, ".")
		if tags := st.Self.Tags; tags != nil && tags.Len() != 0 {
			var b strings.Builder
			for i, tag := range tags.All() {
				if i != 0 {
					b.WriteString(", ")
				}
				b.WriteString(tag)
			}
			out.Tags = b.String()
		} else {
			out.Account = st.User[st.Self.UserID].LoginName
		}
	}
	if tailnet := st.CurrentTailnet; tailnet != nil {
		out.Tailnet = firstNonempty(tailnet.MagicDNSSuffix, tailnet.Name)
	}
	return out
}

func (s *tailnetService) setEnabled(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if enabled {
		if err := orcad.WritePrivateFileAtomic(orcad.TailnetEnabledPath(s.root), []byte("enabled\n")); err != nil {
			return err
		}
		s.start()
		return nil
	}
	return s.disable()
}

// disable is called with s.mu held.
func (s *tailnetService) disable() error {
	if err := os.Remove(orcad.TailnetEnabledPath(s.root)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.stop()
	return nil
}

func (s *tailnetService) signOut(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.node
	if n == nil {
		return errors.New("Enable the embedded Tailscale node before signing out")
	}
	select {
	case <-n.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	if n.client == nil {
		return errors.New("The embedded Tailscale node is not ready")
	}
	if err := n.client.Logout(ctx); err != nil {
		return errors.New("Tailscale could not sign out; try again while the node is connected")
	}
	if err := s.disable(); err != nil {
		s.stop()
		return errors.New("Signed out, but could not clear the node's auto-start setting")
	}
	return nil
}

func (s *tailnetService) configure(patch orcarpc.TailnetSettingsPatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.settings
	if patch.Hostname != nil {
		host := strings.ToLower(strings.TrimSpace(*patch.Hostname))
		if host == "" || len(host) > 63 || strings.HasPrefix(host, "-") || strings.HasSuffix(host, "-") ||
			strings.ContainsFunc(host, func(r rune) bool {
				return r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9')
			}) {
			return errors.New("Hostname must be 1–63 letters, digits, or hyphens and cannot start or end with a hyphen")
		}
		next.Hostname = host
	}
	if patch.AccountOnly != nil {
		next.AccountOnly = *patch.AccountOnly
	}
	if next == s.settings {
		return nil
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := orcad.WritePrivateFileAtomic(filepath.Join(s.root, tailnetSettingsFile), raw); err != nil {
		return errors.New("Could not save embedded Tailscale settings")
	}
	restart := s.node != nil
	s.stop()
	s.settings = next
	if restart {
		s.start()
	}
	return nil
}

func (s *runtimeServer) dispatchOwnerTailnet(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	switch req.Method {
	case "gorca.tailnet.status":
	case "gorca.tailnet.setEnabled":
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if json.Unmarshal(req.Params, &in) != nil || in.Enabled == nil {
			return nil, rpcError("invalid_argument", "enabled is required")
		}
		if *in.Enabled && !profile.HasCommittedMigration(s.root) {
			return nil, rpcError("migration_required", "Complete profile setup before enabling Tailscale")
		}
		if err := s.tailnet.setEnabled(*in.Enabled); err != nil {
			return nil, rpcError("runtime_error", "Could not save the embedded Tailscale setting")
		}
		if !*in.Enabled && s.dynListener != nil && s.registry != nil && s.registry.HasActiveNetworkDevices() {
			_ = s.dynListener.WidenToNetwork()
		}
	case "gorca.tailnet.signOut":
		if err := s.tailnet.signOut(ctx); err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		if s.dynListener != nil && s.registry != nil && s.registry.HasActiveNetworkDevices() {
			_ = s.dynListener.WidenToNetwork()
		}
	case "gorca.tailnet.configure":
		var patch orcarpc.TailnetSettingsPatch
		if json.Unmarshal(req.Params, &patch) != nil || (patch.Hostname == nil && patch.AccountOnly == nil) {
			return nil, rpcError("invalid_argument", "Expected a hostname or account restriction")
		}
		if err := s.tailnet.configure(patch); err != nil {
			return nil, rpcError("tailnet_settings_failed", err.Error())
		}
	default:
		return nil, rpcError("method_not_found", "Unknown embedded Tailscale method")
	}
	return s.tailnet.status(ctx), nil
}

func (s *tailnetService) dial(ctx context.Context, address string) (net.Conn, error) {
	host, rawPort, err := net.SplitHostPort(address)
	host = orcad.TailnetHost(host)
	port, portErr := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || portErr != nil || port == 0 || host == "" {
		return nil, errors.New("expected a Tailscale IP or MagicDNS name and port")
	}
	n := s.currentNode()
	if n == nil {
		return nil, errors.New("embedded Tailscale is disabled")
	}
	select {
	case <-n.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if n.client == nil {
		return nil, errors.New("embedded Tailscale failed to start")
	}
	st, err := n.client.Status(ctx)
	if err != nil || st.BackendState != ipn.Running.String() {
		return nil, errors.New("embedded Tailscale is not connected")
	}
	ip := tailnetPeerIP(st, host)
	if !ip.IsValid() {
		return nil, errors.New("destination is not a peer in this tailnet")
	}
	// tsnet.Dial may fall back to the OS if the peer disappears between lookup
	// and dial. Use its userspace TCP dialer directly; no DNS or OS fallback.
	return n.server.Sys().Dialer.Get().NetstackDialTCP(ctx, netip.AddrPortFrom(ip, uint16(port)))
}

func tailnetPeerIP(st *ipnstate.Status, host string) netip.Addr {
	ip, _ := netip.ParseAddr(host)
	ip = ip.Unmap()
	for _, peer := range st.Peer {
		if ip.IsValid() {
			if slices.Contains(peer.TailscaleIPs, ip) {
				return ip
			}
		} else if len(peer.TailscaleIPs) != 0 && strings.EqualFold(strings.TrimSuffix(host, "."), strings.TrimSuffix(peer.DNSName, ".")) {
			for _, ip := range peer.TailscaleIPs {
				if ip.Is4() {
					return ip
				}
			}
			return peer.TailscaleIPs[0]
		}
	}
	return netip.Addr{}
}

func newTailnetService(ctx context.Context, root string, port int, handler http.Handler) *tailnetService {
	if port == 0 {
		port = paired.DefaultOrcaWSPort
	}
	controlURL := os.Getenv("TS_CONTROL_URL")
	controlServer := "Tailscale"
	if controlURL != "" && controlURL != ipn.DefaultControlURL {
		controlServer = "Custom server"
		if u, err := url.Parse(controlURL); err == nil && u.Host != "" {
			controlServer = u.Host
		}
	}
	settings := tailnetSettings{Hostname: defaultTailnetHostname(root)}
	if raw, err := os.ReadFile(filepath.Join(root, tailnetSettingsFile)); err == nil {
		if json.Unmarshal(raw, &settings) != nil || settings.Hostname == "" {
			settings = tailnetSettings{Hostname: defaultTailnetHostname(root), AccountOnly: true}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		settings.AccountOnly = true
	}
	return &tailnetService{
		ctx: ctx, root: root, port: port, handler: handler,
		settings: settings, controlURL: controlURL, controlServer: controlServer,
	}
}

func defaultTailnetHostname(root string) string {
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	host = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(host))
	host = strings.Trim(host[:min(len(host), 40)], "-")
	name := "gorca"
	if host != "" {
		name += "-" + host
	}
	id := sha256.Sum256([]byte(root))
	return name + "-" + hex.EncodeToString(id[:4])
}
