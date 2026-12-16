package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// peerCtx is a request on a local connection whose peer is file (the kernel's view at accept).
func peerCtx(t *testing.T, file string) context.Context {
	t.Helper()
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	return localrpc.WithPeerForTest(context.Background(), &localrpc.Peer{Path: file, File: info})
}

func (e *mailEnv) local(t *testing.T, ctx context.Context, method string, params map[string]any) (map[string]any, *orcarpc.RPCError) {
	t.Helper()
	raw, _ := json.Marshal(params)
	out, rpcErr := e.srv.dispatchLocal(ctx, localrpc.Request{ID: "1", Method: method, Params: raw})
	if rpcErr != nil {
		return nil, rpcErr
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func TestTheDesktopIsKnownByItsFile(t *testing.T) {
	e := newMailEnv(t)
	desktop := filepath.Join(t.TempDir(), "GOrca")
	if err := os.WriteFile(desktop, []byte("desktop"), 0o700); err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(t.TempDir(), "GOrca")
	_ = os.WriteFile(cp, []byte("desktop"), 0o700)
	link := filepath.Join(t.TempDir(), "GOrca-link")
	if err := os.Symlink(desktop, link); err != nil {
		t.Fatal(err)
	}
	// Given through a link, orcad keeps where it really is, and keeps it for a later start.
	e.srv.initDesktopBinary(link)
	real, _ := filepath.EvalSymlinks(desktop)
	if e.srv.desktopBinary != real {
		t.Fatalf("desktop: %q", e.srv.desktopBinary)
	}
	e.srv.desktopBinary = ""
	e.srv.initDesktopBinary("")
	if e.srv.desktopBinary != real {
		t.Fatalf("not kept: %q", e.srv.desktopBinary)
	}
	if !e.srv.isDesktopPeer(peerCtx(t, desktop)) {
		t.Fatal("the desktop is not known")
	}
	for name, ctx := range map[string]context.Context{
		"a copy":        peerCtx(t, cp),
		"another file":  peerCtx(t, os.Args[0]),
		"no peer":       context.Background(),
		"an empty peer": localrpc.WithPeerForTest(context.Background(), nil),
	} {
		if e.srv.isDesktopPeer(ctx) {
			t.Errorf("%s passed as the desktop", name)
		}
	}
	// A failed signature check (when there is one) is not the desktop either.
	old := desktopCodeCheck
	desktopCodeCheck = func(string) error { return os.ErrPermission }
	if e.srv.isDesktopPeer(peerCtx(t, desktop)) {
		t.Error("an unsigned desktop passed")
	}
	desktopCodeCheck = old
}

func TestSensitiveActionsFromTheDesktopAskTheOwner(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("orcad's own dialog is macOS's")
	}
	e := newMailEnv(t)
	desktop := filepath.Join(t.TempDir(), "GOrca")
	_ = os.WriteFile(desktop, []byte("desktop"), 0o700)
	e.srv.initDesktopBinary(desktop)
	app := peerCtx(t, desktop)
	cli := peerCtx(t, os.Args[0])
	var asked []string
	answer := false
	old := confirmWithOwner
	confirmWithOwner = func(_ context.Context, title, detail string) (bool, error) {
		asked = append(asked, title+": "+detail)
		return answer, nil
	}
	t.Cleanup(func() { confirmWithOwner = old })

	// A webhook's key: the CLI never; the desktop only with the owner's yes.
	_, hook := e.webhookHook(t, "webhook.call")
	if _, err := e.local(t, cli, "webhooks.reveal", map[string]any{"hookId": hook}); err == nil || err.Code != "forbidden" {
		t.Fatalf("the CLI saw a key: %+v", err)
	}
	if _, err := e.local(t, app, "webhooks.reveal", map[string]any{"hookId": hook}); err == nil || err.Code != "not_confirmed" {
		t.Fatalf("a key without a yes: %+v", err)
	}
	if len(asked) != 1 || !containsAll(asked[0], "show a webhook key", hook) {
		t.Fatalf("asked: %q", asked)
	}
	answer = true
	if out, err := e.local(t, app, "webhooks.reveal", map[string]any{"hookId": hook}); err != nil || out["key"] == "" {
		t.Fatalf("a key with a yes: %+v %+v", out, err)
	}
	// Approving a command tool names the command and its env names.
	answer = false
	e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "name": "fetch", "source": "uvx mcp-server-fetch --flag"})
	if _, err := e.local(t, app, "bots.tools.update", map[string]any{"botId": e.alpha, "name": "fetch", "approve": true}); err == nil || err.Code != "not_confirmed" {
		t.Fatalf("approved without a yes: %+v", err)
	}
	if last := asked[len(asked)-1]; !containsAll(last, "approve a tool", "uvx mcp-server-fetch --flag") {
		t.Fatalf("asked: %q", last)
	}
	answer = true
	if out, err := e.local(t, app, "bots.tools.update", map[string]any{"botId": e.alpha, "name": "fetch", "approve": true}); err != nil || out["tool"].(map[string]any)["pending"] != nil {
		t.Fatalf("approved with a yes: %+v %+v", out, err)
	}
	// The listener off loopback, and a precheck on a bot's automation.
	answer = false
	if _, err := e.local(t, app, "webhooks.listener", map[string]any{"bind": "0.0.0.0:8787", "allowOtherAddress": true, "plainKeys": false}); err == nil || err.Code != "not_confirmed" {
		t.Fatalf("listener without a yes: %+v", err)
	}
	if last := asked[len(asked)-1]; !containsAll(last, "0.0.0.0:8787") {
		t.Fatalf("asked: %q", last)
	}
	if _, err := e.local(t, app, "webhooks.listener", map[string]any{"bind": "127.0.0.1:8899", "plainKeys": true}); err != nil {
		t.Fatalf("loopback asks nothing: %+v", err)
	}
	if _, err := e.local(t, app, "automation.create", map[string]any{
		"name": "Check", "prompt": "p", "trigger": "every-hour", "bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "resultsTo": "none"},
		"precheck": map[string]any{"command": "curl -s https://example.com", "timeoutSeconds": 5},
	}); err == nil || err.Code != "not_confirmed" {
		t.Fatalf("precheck without a yes: %+v", err)
	}
	if last := asked[len(asked)-1]; !containsAll(last, "set a precheck", "curl -s https://example.com") {
		t.Fatalf("asked: %q", last)
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}

// A "runtime" credential (the desktop's WebSocket one, or one a local caller minted) is not the
// owner's app; a paired phone is.
func TestOnlyAPhoneOrTheDesktopIsTheApp(t *testing.T) {
	e := newMailEnv(t)
	_, hook := e.webhookHook(t, "webhook.call")
	if _, err := e.callWebhooksAs(t, &paired.Principal{DeviceID: "desk-cred", Scope: "runtime", SourceClass: "loopback"}, "webhooks.reveal", map[string]any{"hookId": hook}); err == nil || err.Code != "forbidden" {
		t.Fatalf("a runtime credential saw a key: %+v", err)
	}
	if out, err := e.callWebhooksAs(t, &paired.Principal{DeviceID: "phone", Scope: "mobile"}, "webhooks.reveal", map[string]any{"hookId": hook}); err != nil || out["key"] == "" {
		t.Fatalf("the phone: %+v %+v", out, err)
	}
}

// On a computer with the desktop, only the desktop offers a phone's pairing; a headless server's
// terminal still does.
func TestOnlyTheDesktopPairsAPhoneWhereThereIsOne(t *testing.T) {
	e := newMailEnv(t)
	cli := peerCtx(t, os.Args[0])
	if e.srv.pairingOfferRefusal(cli, "mobile") != nil {
		t.Fatal("a headless server's terminal was refused")
	}
	desktop := filepath.Join(t.TempDir(), "GOrca")
	_ = os.WriteFile(desktop, []byte("desktop"), 0o700)
	e.srv.initDesktopBinary(desktop)
	if err := e.srv.pairingOfferRefusal(cli, "mobile"); err == nil || err.Code != "forbidden" {
		t.Fatalf("the CLI minted a phone's pairing: %+v", err)
	}
	if _, err := e.local(t, cli, "pairing.createOffer", map[string]any{"scope": "mobile", "address": "127.0.0.1"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("the CLI's offer: %+v", err)
	}
	if e.srv.pairingOfferRefusal(peerCtx(t, desktop), "mobile") != nil || e.srv.pairingOfferRefusal(cli, "runtime") != nil {
		t.Fatal("the desktop, or a runtime offer, was refused")
	}
}
