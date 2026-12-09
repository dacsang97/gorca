package orcadserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"tailscale.com/ipn"
)

// Default ports of the developer MCP server. Packaged GOrca and `ns dev`
// often run side by side on one computer, so each build gets its own. Both
// stay clear of the 6768–6799 range Orcad and Orca use for WebSockets.
const (
	DeveloperMCPProductionPort = 6820
	DeveloperMCPDevPort        = 6821
	developerConfigFile        = "gorca-developer.json"
	developerMCPPath           = "/mcp"
	developerReconcileInterval = 3 * time.Second
)

type developerConfig struct {
	DeveloperMode bool   `json:"developerMode"`
	MCPEnabled    bool   `json:"mcpEnabled"`
	MCPPort       int    `json:"mcpPort,omitempty"`
	MCPTailnet    bool   `json:"mcpTailnet"`
	MCPToken      string `json:"mcpToken,omitempty"`
}

// developerMCPService runs the token-protected MCP debug server of one Orcad
// profile on loopback and, when asked, on the profile's embedded Tailscale node.
type developerMCPService struct {
	ctx     context.Context
	server  *runtimeServer
	root    string
	nsDev   bool
	started time.Time
	// tokenValue is read by every request without taking mu, so a slow
	// reconcile never stalls authentication.
	tokenValue atomic.Pointer[string]
	// reconcileMu serializes reconciles; mu only guards state, not I/O.
	reconcileMu sync.Mutex

	mu     sync.Mutex
	cfg    developerConfig
	closed bool

	local     *http.Server
	localPort int
	localURL  string
	localErr  string

	tn        *http.Server
	tnNode    *tailnetNode
	tnPort    int
	tnGuarded bool
	tnURL     string
	tnErr     string
}

func newDeveloperMCPService(ctx context.Context, server *runtimeServer, root string, nsDev bool) *developerMCPService {
	d := &developerMCPService{
		ctx: ctx, server: server, root: root, nsDev: nsDev,
		started: time.Now(),
	}
	if raw, err := os.ReadFile(filepath.Join(root, developerConfigFile)); err == nil {
		_ = json.Unmarshal(raw, &d.cfg)
	}
	d.tokenValue.Store(&d.cfg.MCPToken)
	return d
}

func (d *developerMCPService) defaultPort() int {
	if d.nsDev {
		return DeveloperMCPDevPort
	}
	return DeveloperMCPProductionPort
}

func (d *developerMCPService) build() string {
	if d.nsDev {
		return "development"
	}
	return "production"
}

// port is called with d.mu held.
func (d *developerMCPService) port() int {
	if d.cfg.MCPPort > 0 {
		return d.cfg.MCPPort
	}
	return d.defaultPort()
}

func (d *developerMCPService) token() string { return *d.tokenValue.Load() }

// run keeps the listeners in line with the settings until ctx ends. It
// retries a busy port and follows the embedded Tailscale node as it restarts.
func (d *developerMCPService) run() {
	ticker := time.NewTicker(developerReconcileInterval)
	defer ticker.Stop()
	for {
		d.reconcile()
		select {
		case <-d.ctx.Done():
			d.close()
			return
		case <-ticker.C:
		}
	}
}

func (d *developerMCPService) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	d.stopLocal()
	d.stopTailnet()
}

func (d *developerMCPService) reconcile() {
	d.reconcileMu.Lock()
	defer d.reconcileMu.Unlock()
	d.mu.Lock()
	if d.closed || d.ctx.Err() != nil {
		d.mu.Unlock()
		return
	}
	want := d.cfg.DeveloperMode && d.cfg.MCPEnabled && d.cfg.MCPToken != ""
	port := d.port()
	if d.local != nil && (!want || d.localPort != port) {
		d.stopLocal()
	}
	d.localErr = ""
	if want && d.local == nil {
		d.startLocal(port)
	}
	wantTailnet := want && d.cfg.MCPTailnet
	d.mu.Unlock()
	d.reconcileTailnet(wantTailnet, port)
}

// startLocal is called with d.mu held.
func (d *developerMCPService) startLocal(port int) {
	ln, err := paired.ListenTCP4Exclusive(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		if paired.IsPortInUseError(err) {
			d.localErr = fmt.Sprintf("Port %d is in use by another process. Choose another port.", port)
		} else {
			d.localErr = "Could not listen on port " + strconv.Itoa(port) + ": " + err.Error()
		}
		return
	}
	srv := &http.Server{
		Handler:           d.handler(false),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return d.ctx },
	}
	d.local, d.localPort = srv, port
	d.localURL = "http://127.0.0.1:" + strconv.Itoa(port) + developerMCPPath
	go func() { _ = srv.Serve(ln) }()
	d.server.logDiag("developer_mcp", map[string]any{"event": "listening", "transport": "loopback", "port": port})
}

func (d *developerMCPService) stopLocal() {
	if d.local != nil {
		_ = d.local.Close()
		d.server.logDiag("developer_mcp", map[string]any{"event": "stopped", "transport": "loopback", "port": d.localPort})
	}
	d.local, d.localPort, d.localURL = nil, 0, ""
}

// reconcileTailnet runs without d.mu: it waits on the tailnet service and
// the node, then takes d.mu only to record the outcome.
func (d *developerMCPService) reconcileTailnet(want bool, port int) {
	var node *tailnetNode
	if d.server.tailnet != nil {
		node = d.server.tailnet.currentNode()
	}
	guarded := d.server.tailnet.accountOnly()
	setErr := func(msg string) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.stopTailnet()
		d.tnErr = msg
	}
	d.mu.Lock()
	if d.tn != nil && (!want || node != d.tnNode || port != d.tnPort || guarded != d.tnGuarded) {
		d.stopTailnet()
	}
	d.tnErr = ""
	running := d.tn != nil
	d.mu.Unlock()
	if !want {
		return
	}
	if node == nil {
		setErr("Enable Embedded Tailscale under Runtime to serve over Tailscale.")
		return
	}
	select {
	case <-node.ready:
	default:
		setErr("Waiting for the embedded Tailscale node to start.")
		return
	}
	if node.client == nil || node.server == nil {
		setErr("The embedded Tailscale node failed to start.")
		return
	}
	ctx, cancel := context.WithTimeout(d.ctx, 2*time.Second)
	st, err := node.client.StatusWithoutPeers(ctx)
	cancel()
	if err != nil || st.BackendState != ipn.Running.String() || len(st.TailscaleIPs) == 0 {
		setErr("The embedded Tailscale node is not connected.")
		return
	}
	if running {
		return
	}
	host := ""
	for _, ip := range st.TailscaleIPs {
		if host == "" || ip.Is4() {
			host = netip.AddrPortFrom(ip, uint16(port)).String()
		}
	}
	ln, err := node.server.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		setErr("Could not listen on the tailnet: " + err.Error())
		return
	}
	var handler http.Handler = d.handler(true)
	if guarded {
		handler = tailnetAccountGuard(node.client, handler)
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return d.ctx },
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		_ = ln.Close()
		return
	}
	d.tn, d.tnNode, d.tnPort, d.tnGuarded = srv, node, port, guarded
	d.tnURL = "http://" + host + developerMCPPath
	go func() { _ = srv.Serve(ln) }()
	d.server.logDiag("developer_mcp", map[string]any{"event": "listening", "transport": "tailnet", "port": port})
}

func (d *developerMCPService) stopTailnet() {
	if d.tn != nil {
		_ = d.tn.Close()
		d.server.logDiag("developer_mcp", map[string]any{"event": "stopped", "transport": "tailnet", "port": d.tnPort})
	}
	d.tn, d.tnNode, d.tnPort, d.tnURL = nil, nil, 0, ""
}

func (d *developerMCPService) status() orcarpc.DeveloperStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := orcarpc.DeveloperStatus{
		DeveloperMode:   d.cfg.DeveloperMode,
		Build:           d.build(),
		MCPEnabled:      d.cfg.MCPEnabled,
		MCPPort:         d.port(),
		MCPDefaultPort:  d.defaultPort(),
		MCPTailnet:      d.cfg.MCPTailnet,
		MCPToken:        d.cfg.MCPToken,
		MCPListening:    d.local != nil,
		MCPLocalURL:     d.localURL,
		MCPError:        d.localErr,
		MCPTailnetURL:   d.tnURL,
		MCPTailnetError: d.tnErr,
	}
	if st.MCPLocalURL == "" {
		st.MCPLocalURL = "http://127.0.0.1:" + strconv.Itoa(st.MCPPort) + developerMCPPath
	}
	st.Logs = developerLogFiles(d.root)
	return st
}

func (d *developerMCPService) configure(patch orcarpc.DeveloperPatch) error {
	d.mu.Lock()
	next := d.cfg
	if patch.DeveloperMode != nil {
		next.DeveloperMode = *patch.DeveloperMode
	}
	if patch.MCPEnabled != nil {
		next.MCPEnabled = *patch.MCPEnabled
	}
	if patch.MCPTailnet != nil {
		next.MCPTailnet = *patch.MCPTailnet
	}
	if patch.MCPPort != nil {
		port := *patch.MCPPort
		if port != 0 && (port < 1024 || port > 65535) {
			d.mu.Unlock()
			return errors.New("Port must be between 1024 and 65535")
		}
		if port == d.defaultPort() {
			port = 0
		}
		next.MCPPort = port
	}
	if patch.RotateToken || (next.MCPEnabled && next.MCPToken == "") {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			d.mu.Unlock()
			return errors.New("Could not create an access token")
		}
		next.MCPToken = "gorca_mcp_" + hex.EncodeToString(b[:])
	}
	if next == d.cfg {
		d.mu.Unlock()
		return nil
	}
	raw, err := json.Marshal(next)
	if err == nil {
		err = orcad.WritePrivateFileAtomic(filepath.Join(d.root, developerConfigFile), raw)
	}
	if err != nil {
		d.mu.Unlock()
		return errors.New("Could not save Developer settings")
	}
	d.cfg = next
	d.tokenValue.Store(&next.MCPToken)
	// Every request checks the token, so a new one needs no restart; idle
	// connections of clients holding the old one are dropped anyway.
	for _, srv := range []*http.Server{d.local, d.tn} {
		if srv != nil {
			srv.SetKeepAlivesEnabled(false)
			srv.SetKeepAlivesEnabled(true)
		}
	}
	d.mu.Unlock()
	d.reconcile()
	return nil
}

func (s *runtimeServer) dispatchOwnerDeveloper(req localrpc.Request) (any, *orcarpc.RPCError) {
	if s.developer == nil {
		return nil, rpcError("unavailable", "Developer settings are not available in this runtime")
	}
	switch req.Method {
	case "gorca.developer.status":
	case "gorca.developer.configure":
		var patch orcarpc.DeveloperPatch
		if json.Unmarshal(req.Params, &patch) != nil {
			return nil, rpcError("invalid_argument", "Expected Developer settings")
		}
		if err := s.developer.configure(patch); err != nil {
			return nil, rpcError("developer_settings_failed", err.Error())
		}
	default:
		return nil, rpcError("method_not_found", "Unknown Developer method")
	}
	return s.developer.status(), nil
}
