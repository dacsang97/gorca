package shell

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

type botsFixtureCall struct {
	Method string
	Params map[string]any
}

type botsFixture struct {
	sock  string
	mu    sync.Mutex
	calls []botsFixtureCall
	reply func(method string, params map[string]any) string
}

func startBotsFixture(t *testing.T, reply func(method string, params map[string]any) string) *botsFixture {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "gorca-bots-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "rpc.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Chmod(sock, 0o600); err != nil {
		t.Fatal(err)
	}
	f := &botsFixture{sock: sock, reply: reply}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveFixtureConn(conn, func(req orcarpc.Request) (orcarpc.Response, bool) {
				var params map[string]any
				raw, _ := json.Marshal(req.Params)
				_ = json.Unmarshal(raw, &params)
				f.mu.Lock()
				f.calls = append(f.calls, botsFixtureCall{Method: req.Method, Params: params})
				f.mu.Unlock()
				out := f.reply(req.Method, params)
				if out == "" {
					out = `{}`
				}
				return orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(out)}, true
			})
		}
	}()
	return f
}

func (f *botsFixture) client() *orcarpc.Client {
	return &orcarpc.Client{Local: orcarpc.NewLocalClient(f.sock, "fixture")}
}

func (f *botsFixture) methods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.Method)
	}
	return out
}

func (f *botsFixture) lastParams(method string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].Method == method {
			return f.calls[i].Params
		}
	}
	return nil
}

func (f *botsFixture) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Method == method {
			n++
		}
	}
	return n
}

func TestBotsReloadAggregatesHostsAndHeldAsks(t *testing.T) {
	local := startBotsFixture(t, func(method string, _ map[string]any) string {
		switch method {
		case "bots.list":
			return `{"bots":[{"id":"b1","name":"Alpha","agent":"claude","hostId":"local"}],"botsEnabled":true,"isDesktop":true}`
		case "bots.heldAsks":
			return `{"asks":[{"requestId":"ask_1","hostId":"studio","botId":"rb1","kind":"group_ask","state":"held"}]}`
		}
		return `{}`
	})
	remote := startBotsFixture(t, func(method string, _ map[string]any) string {
		if method == "bots.list" {
			return `{"bots":[{"id":"rb1","name":"Remote","agent":"codex","hostId":"local"}],"botsEnabled":true}`
		}
		return `{}`
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = local.client()
	app.machineOrder = []string{"", "studio"}
	app.machineNames = map[string]string{"studio": "Studio Mac"}
	app.ConnectMachine = func(_ context.Context, id string) (*orcarpc.Client, error) {
		if id == "studio" {
			return remote.client(), nil
		}
		return nil, errors.New("unexpected machine " + id)
	}
	app.reloadBots(false, "", false)
	if len(app.Bots.Bots) != 2 {
		t.Fatalf("aggregated bots = %+v", app.Bots.Bots)
	}
	byID := map[string]string{}
	for _, b := range app.Bots.Bots {
		byID[b.ID] = b.HostID
	}
	if byID["b1"] != "local" || byID["rb1"] != "studio" {
		t.Fatalf("bot host ids = %v", byID)
	}
	if len(app.Bots.Hosts) != 2 || app.Bots.HostLabel("studio") != "Studio Mac" {
		t.Fatalf("hosts = %+v", app.Bots.Hosts)
	}
	st := app.Bots.HostStatusOf("studio")
	if st.State != "ready" {
		t.Fatalf("studio status = %+v", st)
	}
	if len(st.Held) != 1 || st.Held[0].RequestID != "ask_1" || st.Held[0].State != "held" {
		t.Fatalf("held asks = %+v", st.Held)
	}

	// Routing: bot calls go to the host that owns the bot; host calls go to that machine.
	var out map[string]any
	if err := app.botsCall(2*time.Second, "bots.update", map[string]any{"botId": "rb1"}, &out); err != nil {
		t.Fatalf("remote bot update: %v", err)
	}
	if remote.count("bots.update") != 1 || local.count("bots.update") != 0 {
		t.Fatalf("routing remote update: remote=%v local=%v", remote.methods(), local.methods())
	}
	if err := app.botsCall(2*time.Second, "bots.update", map[string]any{"botId": "b1"}, &out); err != nil {
		t.Fatalf("local bot update: %v", err)
	}
	if local.count("bots.update") != 1 || remote.count("bots.update") != 1 {
		t.Fatalf("routing local update: remote=%v local=%v", remote.methods(), local.methods())
	}
	if err := app.botsCallForHost("studio", 2*time.Second, "bots.host.info", map[string]any{}, &out); err != nil {
		t.Fatalf("host info: %v", err)
	}
	if remote.count("bots.host.info") != 1 {
		t.Fatalf("host info did not hit studio: %v", remote.methods())
	}

	// An unreachable paired host turns into an offline host status while its held asks stay visible.
	app.ConnectMachine = func(_ context.Context, id string) (*orcarpc.Client, error) {
		return nil, errors.New("dial tcp: connection refused")
	}
	app.reloadBots(false, "", false)
	if !app.Bots.HostOffline("studio") {
		t.Fatalf("studio status after disconnect = %+v", app.Bots.HostStatusOf("studio"))
	}
	if held := app.Bots.HeldFor("studio"); len(held) != 1 {
		t.Fatalf("held asks lost while offline: %+v", held)
	}
}

func TestBotsReconnectHostRefreshes(t *testing.T) {
	local := startBotsFixture(t, func(method string, _ map[string]any) string {
		if method == "bots.list" {
			return `{"bots":[],"botsEnabled":true,"isDesktop":true}`
		}
		return `{"asks":[]}`
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = local.client()
	app.machineOrder = []string{"", "studio"}
	app.machineNames = map[string]string{"studio": "Studio"}
	app.ConnectMachine = func(_ context.Context, id string) (*orcarpc.Client, error) {
		if id != "studio" {
			return nil, errors.New("unexpected " + id)
		}
		return &orcarpc.Client{Local: orcarpc.NewLocalClient("/nonexistent/socket", "x")}, nil
	}
	app.reconnectBotHost("studio")
	if !strings.Contains(strings.Join(local.methods(), ","), "bots.list") {
		t.Fatalf("reconnect did not reload bots: %v", local.methods())
	}
}
