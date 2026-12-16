package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// peerCtx is a request on a local connection whose peer runs file (the kernel's view at accept).
func peerCtx(t *testing.T, file string) context.Context {
	t.Helper()
	id, err := orcad.FileIDOf(file)
	if err != nil {
		t.Fatal(err)
	}
	return localrpc.WithPeerForTest(context.Background(), &localrpc.Peer{Path: file, ID: id})
}

// withDesktop makes e's orcad know file as its desktop, and has orcad's dialog answer with answer.
func (e *mailEnv) withDesktop(t *testing.T) (string, *[]string, *error) {
	t.Helper()
	desktop := filepath.Join(t.TempDir(), "GOrca")
	_ = os.WriteFile(desktop, []byte("desktop"), 0o700)
	real, _ := filepath.EvalSymlinks(desktop)
	e.srv.desktopBinaries = []string{real}
	asked := &[]string{}
	answer := new(error)
	*answer = errOwnerDeclined
	old := ownerDialog
	ownerDialog = func(_ context.Context, title, detail string) error {
		*asked = append(*asked, title+": "+detail)
		return *answer
	}
	t.Cleanup(func() { ownerDialog = old })
	return real, asked, answer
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

func TestTheDesktopIsFoundWhereOrcadRuns(t *testing.T) {
	mk := func(p string) string {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, []byte("x"), 0o700)
		real, _ := filepath.EvalSymlinks(p)
		return real
	}
	old := fixedDesktopPaths
	fixed := mk(filepath.Join(t.TempDir(), "Applications", "GOrca.app", "Contents", "MacOS", "GOrca"))
	fixedDesktopPaths = func() []string { return []string{fixed} }
	t.Cleanup(func() { fixedDesktopPaths = old })
	root := t.TempDir()
	// In its app bundle: the bundle's desktop (and the installed one).
	orcad := mk(filepath.Join(root, "GOrca.app", "Contents", "Resources", "orcad"))
	bundled := mk(filepath.Join(root, "GOrca.app", "Contents", "MacOS", "GOrca"))
	if got := desktopCandidates(orcad); len(got) != 2 || !contains(got, bundled) || !contains(got, fixed) {
		t.Fatalf("bundle: %q", got)
	}
	// A packaged orcad runs from the profile's runtime image: only the installed desktop counts,
	// whatever sits beside it.
	img := mk(filepath.Join(root, "profile", "runtime-images", "current", "orcad"))
	mk(filepath.Join(root, "profile", "runtime-images", "current", "GOrca"))
	if got := desktopCandidates(img); len(got) != 1 || got[0] != fixed {
		t.Fatalf("runtime image: %q", got)
	}
	// A development orcad: the desktop beside it. A shell put there under the desktop's name is
	// not taken for it.
	dev := mk(filepath.Join(root, "dev", "orcad"))
	devDesk := mk(filepath.Join(root, "dev", "gorca"))
	if got := desktopCandidates(dev); !contains(got, devDesk) {
		t.Fatalf("dev: %q", got)
	}
	shellDir := filepath.Join(root, "shell")
	sh := mk(filepath.Join(shellDir, "orcad"))
	_ = os.Symlink("/bin/sh", filepath.Join(shellDir, "GOrca"))
	if got := desktopCandidates(sh); contains(got, "/bin/sh") || len(got) != 1 {
		t.Fatalf("a shell taken for the desktop: %q", got)
	}
	// None found: headless.
	fixedDesktopPaths = func() []string { return nil }
	if got := desktopCandidates(img); len(got) != 0 {
		t.Fatalf("headless: %q", got)
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func TestTheDesktopIsKnownByItsRunningImage(t *testing.T) {
	e := newMailEnv(t)
	desktop, _, _ := e.withDesktop(t)
	cp := filepath.Join(t.TempDir(), "GOrca")
	_ = os.WriteFile(cp, []byte("desktop"), 0o700)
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
	old := desktopCodeCheck
	desktopCodeCheck = func(string) error { return os.ErrPermission }
	if e.srv.isDesktopPeer(peerCtx(t, desktop)) {
		t.Error("an unsigned desktop passed")
	}
	desktopCodeCheck = old
}

func TestSensitiveActionsFromTheDesktopAskTheOwner(t *testing.T) {
	e := newMailEnv(t)
	desktop, askedP, answerP := e.withDesktop(t)
	app := peerCtx(t, desktop)
	cli := peerCtx(t, os.Args[0])

	// A webhook's key: the CLI never; the desktop only with the owner's yes.
	_, hook := e.webhookHook(t, "webhook.call")
	if _, err := e.local(t, cli, "webhooks.reveal", map[string]any{"hookId": hook}); err == nil || err.Code != "forbidden" {
		t.Fatalf("the CLI saw a key: %+v", err)
	}
	if _, err := e.local(t, app, "webhooks.reveal", map[string]any{"hookId": hook}); err == nil || err.Code != "not_confirmed" {
		t.Fatalf("a key without a yes: %+v", err)
	}
	if len((*askedP)) != 1 || !containsAll((*askedP)[0], "show a webhook key", hook) {
		t.Fatalf("(*askedP): %q", (*askedP))
	}
	*answerP = nil
	if out, err := e.local(t, app, "webhooks.reveal", map[string]any{"hookId": hook}); err != nil || out["key"] == "" {
		t.Fatalf("a key with a yes: %+v %+v", out, err)
	}
	// Approving a command tool names the command and its env names.
	*answerP = errOwnerDeclined
	e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "name": "fetch", "source": "uvx mcp-server-fetch --flag"})
	if _, err := e.local(t, app, "bots.tools.update", map[string]any{"botId": e.alpha, "name": "fetch", "approve": true}); err == nil || err.Code != "not_confirmed" {
		t.Fatalf("approved without a yes: %+v", err)
	}
	if last := (*askedP)[len((*askedP))-1]; !containsAll(last, "approve a tool", "uvx mcp-server-fetch --flag") {
		t.Fatalf("(*askedP): %q", last)
	}
	*answerP = nil
	if out, err := e.local(t, app, "bots.tools.update", map[string]any{"botId": e.alpha, "name": "fetch", "approve": true}); err != nil || out["tool"].(map[string]any)["pending"] != nil {
		t.Fatalf("approved with a yes: %+v %+v", out, err)
	}
	// The listener off loopback, and a precheck on a bot's automation.
	*answerP = errOwnerDeclined
	if _, err := e.local(t, app, "webhooks.listener", map[string]any{"bind": "0.0.0.0:8787", "allowOtherAddress": true, "plainKeys": false}); err == nil || err.Code != "not_confirmed" {
		t.Fatalf("listener without a yes: %+v", err)
	}
	if last := (*askedP)[len((*askedP))-1]; !containsAll(last, "0.0.0.0:8787") {
		t.Fatalf("(*askedP): %q", last)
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
	if last := (*askedP)[len((*askedP))-1]; !containsAll(last, "set a precheck", "curl -s https://example.com") {
		t.Fatalf("(*askedP): %q", last)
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
func TestPairingAsksTheOwnerAndMakesAnApp(t *testing.T) {
	e := newMailEnv(t)
	cli := peerCtx(t, os.Args[0])
	// Headless (no desktop): the terminal pairs; orcad asks when it can show a dialog.
	old := ownerDialog
	ownerDialog = func(context.Context, string, string) error { return errNoOwnerDialog }
	if app, err := e.srv.pairingOfferConsent(cli, "mobile", "network"); err != nil || !app {
		t.Fatalf("headless with no screen: %v %+v", app, err)
	}
	ownerDialog = func(context.Context, string, string) error { return errOwnerDeclined }
	if _, err := e.srv.pairingOfferConsent(cli, "mobile", "network"); err == nil {
		t.Fatal("a headless pairing the owner declined")
	}
	ownerDialog = old
	desktop, askedP, answerP := e.withDesktop(t)
	app := peerCtx(t, desktop)
	// With a desktop: never from a terminal.
	if _, err := e.srv.pairingOfferConsent(cli, "runtime", "network"); err == nil || err.Code != "forbidden" {
		t.Fatalf("a terminal's pairing: %+v", err)
	}
	if _, err := e.local(t, cli, "pairing.createOffer", map[string]any{"scope": "mobile", "address": "127.0.0.1"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("the CLI's offer: %+v", err)
	}
	// The desktop's own local credential: no question, and never the owner's app.
	if ownerApp, err := e.srv.pairingOfferConsent(app, "runtime", "this-computer"); err != nil || ownerApp || len(*askedP) != 0 {
		t.Fatalf("the desktop's own credential: %v %+v %q", ownerApp, err, *askedP)
	}
	// A phone or another computer from the desktop: asked; declined refuses, allowed is an app.
	if _, err := e.srv.pairingOfferConsent(app, "mobile", "network"); err == nil || err.Code != "not_confirmed" {
		t.Fatalf("declined: %+v", err)
	}
	*answerP = nil
	if ownerApp, err := e.srv.pairingOfferConsent(app, "runtime", "network"); err != nil || !ownerApp || !strings.Contains((*askedP)[len(*askedP)-1], "pair a new device") {
		t.Fatalf("allowed: %v %+v %q", ownerApp, err, *askedP)
	}
	if !appGrade(&paired.Principal{Scope: "runtime", Grants: []string{"desktop-control", "owner-app"}}) || appGrade(&paired.Principal{Scope: "runtime", Grants: []string{"desktop-control"}}) {
		t.Fatal("owner-app grant")
	}
}

func TestOwnerDialogShowsWhatHides(t *testing.T) {
	var shown string
	old := ownerDialog
	ownerDialog = func(_ context.Context, _, detail string) error { shown = detail; return nil }
	t.Cleanup(func() { ownerDialog = old })
	if err := askOwner(context.Background(), "t", "run safe\u202e evil\u200b x"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shown, `\u202E`) || !strings.Contains(shown, `\u200B`) || strings.ContainsRune(shown, 0x202e) {
		t.Fatalf("shown: %q", shown)
	}
	if err := askOwner(context.Background(), "t", strings.Repeat("x", ownerDetailMax+1)); !errors.Is(err, errDetailTooLarge) {
		t.Fatalf("a long detail: %v", err)
	}
	if got := shellJoin([]string{"npx", "-y", "a b", "it's"}); got != `npx -y 'a b' 'it'\''s'` {
		t.Fatalf("shellJoin: %s", got)
	}
}
