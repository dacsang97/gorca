package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	ownerDialog = func(_ context.Context, title, summary, detail string) error {
		*asked = append(*asked, title+": "+summary+" | "+detail)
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
	mk := func(p, body string) string {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, []byte(body), 0o700)
		real, _ := filepath.EvalSymlinks(p)
		return real
	}
	installed := mk(filepath.Join(t.TempDir(), "Applications", "GOrca.app", "Contents", "MacOS", "GOrca"), "desktop")
	oldFixed, oldRoot, oldDigest, oldDev := fixedDesktopPaths, fileOwnedByRoot, expectedDesktopDigest, devBuild
	fixedDesktopPaths = func() []string { return []string{installed} }
	fileOwnedByRoot = func(string) bool { return false }
	expectedDesktopDigest, devBuild = "", true // a development build, where location alone is enough
	t.Cleanup(func() {
		fixedDesktopPaths, fileOwnedByRoot, expectedDesktopDigest, devBuild = oldFixed, oldRoot, oldDigest, oldDev
	})
	root := t.TempDir()
	// In its app bundle: the bundle's desktop. The installed one is not taken on its word.
	orcadPath := mk(filepath.Join(root, "GOrca.app", "Contents", "Resources", "orcad"), "orcad")
	bundled := mk(filepath.Join(root, "GOrca.app", "Contents", "MacOS", "GOrca"), "desktop")
	if got := desktopCandidates(orcadPath); len(got) != 1 || got[0] != bundled {
		t.Fatalf("bundle: %q", got)
	}
	// A packaged orcad runs from the profile's runtime image: the installed desktop only when it
	// is the one recorded as having made the image (or root's).
	img := mk(filepath.Join(root, "profile", "runtime-images", "current", "orcad"), "orcad")
	mk(filepath.Join(root, "profile", "runtime-images", "current", "GOrca"), "desktop") // never beside it
	if got := desktopCandidates(img); len(got) != 0 {
		t.Fatalf("runtime image with no record: %q", got)
	}
	id, _ := orcad.FileIDOf(installed)
	rec, _ := json.Marshal(map[string]any{"dev": id.Dev, "ino": id.Ino})
	_ = os.WriteFile(filepath.Join(filepath.Dir(img), orcad.DesktopSourceFile), rec, 0o600)
	if got := desktopCandidates(img); len(got) != 1 || got[0] != installed {
		t.Fatalf("runtime image with its record: %q", got)
	}
	_ = os.Remove(filepath.Join(filepath.Dir(img), orcad.DesktopSourceFile))
	fileOwnedByRoot = func(p string) bool { return p == installed }
	if got := desktopCandidates(img); len(got) != 1 {
		t.Fatalf("a root-owned installed desktop: %q", got)
	}
	fileOwnedByRoot = func(string) bool { return false }
	// A development orcad: the desktop beside it (development builds only).
	dev := mk(filepath.Join(root, "dev", "orcad"), "orcad")
	devDesk := mk(filepath.Join(root, "dev", "gorca"), "desktop")
	if got := desktopCandidates(dev); !contains(got, devDesk) {
		t.Fatalf("dev: %q", got)
	}
	nsDaemon, nsApp := "gorcad-dev", filepath.Join("GOrca Dev.app", "Contents", "MacOS", "GOrca Dev")
	if runtime.GOOS == "windows" {
		nsDaemon, nsApp = "gorcad-dev.exe", "GOrca Dev.exe"
	}
	ns := mk(filepath.Join(root, ".ns-dev", "bin", nsDaemon), "daemon")
	app := mk(filepath.Join(root, ".mygo", "dev", runtime.GOOS+"-"+runtime.GOARCH, nsApp), "desktop")
	if runtime.GOOS != "linux" && !contains(desktopCandidates(ns), app) {
		t.Fatal("ns dev app not found")
	}
	devBuild = false
	if contains(desktopCandidates(ns), app) {
		t.Fatal("release trusted ns dev app")
	}
	if got := desktopCandidates(dev); contains(got, devDesk) {
		t.Fatalf("a release took the desktop beside it: %q", got)
	}
	devBuild = true
	// A shell put where the desktop goes, under its name: by link it is refused by name; as a
	// renamed copy, a release (which knows its desktop's digest) refuses it.
	shellDir := filepath.Join(root, "shell")
	sh := mk(filepath.Join(shellDir, "orcad"), "orcad")
	_ = os.Symlink("/bin/sh", filepath.Join(shellDir, "GOrca"))
	if got := desktopCandidates(sh); contains(got, "/bin/sh") {
		t.Fatalf("a linked shell taken for the desktop: %q", got)
	}
	zsh, _ := os.ReadFile("/bin/zsh")
	fake := mk(filepath.Join(root, "fake", "GOrca.app", "Contents", "MacOS", "GOrca"), string(zsh))
	fakeOrcad := mk(filepath.Join(root, "fake", "GOrca.app", "Contents", "Resources", "orcad"), "orcad")
	realDigest, _ := orcad.SignatureInvariantDigestHex(bundled)
	expectedDesktopDigest = realDigest
	if got := desktopCandidates(fakeOrcad); contains(got, fake) {
		t.Fatalf("a renamed zsh taken for the release's desktop: %q", got)
	}
	if got := desktopCandidates(orcadPath); len(got) != 1 || got[0] != bundled {
		t.Fatalf("the release's own desktop: %q", got)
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
	if last := (*askedP)[len((*askedP))-1]; !containsAll(last, "run a tool", "uvx mcp-server-fetch --flag") {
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

// Asking for a pairing is the consent, as in Orca: nobody is asked in a dialog. What the desktop, or
// a headless server's terminal, offers is the owner's app; what a terminal beside the desktop does is not.
func TestPairingNeverAsksAndOnlyTheOwnersAppMakesAnApp(t *testing.T) {
	e := newMailEnv(t)
	cli := peerCtx(t, os.Args[0])
	if c := e.srv.pairingOfferCaller(cli, "mobile", "network"); !c.ownerApp || c.terminal || c.desktop {
		t.Fatalf("a headless server's terminal: %+v", c)
	}
	desktop, askedP, _ := e.withDesktop(t)
	app := peerCtx(t, desktop)
	for _, scope := range []string{"mobile", "runtime"} {
		if c := e.srv.pairingOfferCaller(cli, scope, "network"); c.ownerApp || !c.terminal || c.desktop {
			t.Fatalf("a terminal beside the desktop, %s: %+v", scope, c)
		}
		if c := e.srv.pairingOfferCaller(app, scope, "network"); !c.ownerApp || c.terminal || !c.desktop {
			t.Fatalf("the desktop, %s: %+v", scope, c)
		}
	}
	if c := e.srv.pairingOfferCaller(app, "runtime", "this-computer"); c.ownerApp {
		t.Fatalf("the desktop's own credential: %+v", c)
	}
	if len(*askedP) != 0 {
		t.Fatalf("asked: %q", *askedP)
	}
	for _, scope := range []string{"mobile", "runtime"} {
		p := &paired.Principal{Scope: scope, PairingReach: "network", DeviceID: "d", Grants: []string{paired.GrantTerminalOffer}}
		if appGrade(p) || e.srv.isBotPermissionPersonCaller(withRPCPrincipal(context.Background(), p)) {
			t.Fatalf("a %s device a terminal paired acts as the owner", scope)
		}
	}
	if !appGrade(&paired.Principal{Scope: "runtime", Grants: []string{"desktop-control", "owner-app"}}) || appGrade(&paired.Principal{Scope: "runtime", Grants: []string{"desktop-control"}}) {
		t.Fatal("owner-app grant")
	}
}

func TestOwnerDialogShowsWhatHides(t *testing.T) {
	var shown string
	old := ownerDialog
	ownerDialog = func(_ context.Context, _, summary, detail string) error { shown = summary + " | " + detail; return nil }
	t.Cleanup(func() { ownerDialog = old })
	if err := askOwner(context.Background(), "t", "s", "run safe\u202e evil\u200b x"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shown, `\u202E`) || !strings.Contains(shown, `\u200B`) || strings.ContainsRune(shown, 0x202e) {
		t.Fatalf("shown: %q", shown)
	}
	if err := askOwner(context.Background(), "t", "s", strings.Repeat("x", ownerDetailMax+1)); !errors.Is(err, errDetailTooLarge) {
		t.Fatalf("a long detail: %v", err)
	}
	if got := shellJoin([]string{"npx", "-y", "a b", "it's"}); got != `npx -y 'a b' 'it'\''s'` {
		t.Fatalf("shellJoin: %s", got)
	}
}

// From the desktop, a command tool that would run at once is confirmed with its command as typed
// and its env names; a Mac that can't check the owner refuses.
func TestCommandToolsFromTheDesktopAskTheOwner(t *testing.T) {
	e := newMailEnv(t)
	desktop, askedP, answerP := e.withDesktop(t)
	app := peerCtx(t, desktop)
	add := map[string]any{"botId": e.alpha, "name": "fetch", "config": map[string]any{"command": "uvx", "args": []string{"mcp-server-fetch", "a b"}, "env": map[string]any{"API_KEY": "SECRETVALUE"}}}
	if _, err := e.local(t, app, "bots.tools.add", add); err == nil || err.Code != "not_confirmed" {
		t.Fatalf("added without a yes: %+v", err)
	}
	last := (*askedP)[len(*askedP)-1]
	if !strings.Contains(last, `uvx mcp-server-fetch 'a b'`) || !strings.Contains(last, "with env: API_KEY") || strings.Contains(last, "SECRETVALUE") || !strings.Contains(last, "run tool fetch: uvx") {
		t.Fatalf("asked: %q", last)
	}
	if tools, _ := e.srv.botTools(context.Background(), e.alpha); len(tools) != 0 {
		t.Fatalf("a declined tool was kept: %+v", tools)
	}
	*answerP = nil
	if out, err := e.local(t, app, "bots.tools.add", add); err != nil || out["tool"].(map[string]any)["pending"] != nil {
		t.Fatalf("with a yes: %+v %+v", out, err)
	}
	// Changing it asks again.
	*answerP = errOwnerDeclined
	if _, err := e.local(t, app, "bots.tools.update", map[string]any{"botId": e.alpha, "name": "fetch", "config": map[string]any{"command": "uvx", "args": []string{"other"}}}); err == nil || err.Code != "not_confirmed" {
		t.Fatalf("changed without a yes: %+v", err)
	}
	// No way to check it is the owner: refused, said as such.
	*answerP = errNoOwnerCheck
	if _, err := e.local(t, app, "bots.tools.update", map[string]any{"botId": e.alpha, "name": "fetch", "config": map[string]any{"command": "uvx", "args": []string{"other"}}}); err == nil || err.Code != "confirm_unavailable" || !strings.Contains(err.Message, "login password") {
		t.Fatalf("no owner check: %+v", err)
	}
}

// A desktop bundle whose code or resources were changed after signing (a library swapped in) is no
// desktop, though its main executable is the same file.
func TestATamperedDesktopBundleIsNoDesktop(t *testing.T) {
	if _, err := os.Stat("/usr/bin/codesign"); err != nil {
		t.Skip("codesign")
	}
	old := verifyBundle
	verifyBundle = realVerifyBundle
	t.Cleanup(func() { verifyBundle = old })
	root := t.TempDir()
	app := filepath.Join(root, "GOrca.app")
	exe := filepath.Join(app, "Contents", "MacOS", "GOrca")
	lib := filepath.Join(app, "Contents", "Resources", "libghostty-vt.dylib")
	orcadPath := filepath.Join(app, "Contents", "Resources", "orcad")
	for _, d := range []string{filepath.Dir(exe), filepath.Dir(lib)} {
		_ = os.MkdirAll(d, 0o755)
	}
	self, _ := os.ReadFile("/usr/bin/true")
	_ = os.WriteFile(exe, self, 0o755)
	_ = os.WriteFile(lib, []byte("library v1"), 0o644)
	_ = os.WriteFile(orcadPath, []byte("orcad"), 0o755)
	_ = os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleExecutable</key><string>GOrca</string><key>CFBundleIdentifier</key><string>io.gnas.gorca.test</string></dict></plist>`), 0o644)
	if out, err := exec.Command("/usr/bin/codesign", "--force", "-s", "-", app).CombinedOutput(); err != nil {
		t.Skipf("codesign: %v %s", err, out)
	}
	real, _ := filepath.EvalSymlinks(exe)
	oldDigest := expectedDesktopDigest
	t.Cleanup(func() { expectedDesktopDigest = oldDigest })
	expectedDesktopDigest, _ = orcad.SignatureInvariantDigestHex(real) // a release knows its desktop
	if got := desktopCandidates(orcadPath); len(got) != 1 || got[0] != real {
		t.Fatalf("a signed bundle: %q", got)
	}
	_ = os.WriteFile(lib, []byte("library v2: someone else's code"), 0o644)
	if got := desktopCandidates(orcadPath); len(got) != 0 {
		t.Fatalf("a tampered bundle: %q", got)
	}
	e := newMailEnv(t)
	e.srv.desktopBinaries = []string{real}
	if e.srv.isDesktopPeer(peerCtx(t, real)) {
		t.Fatal("the desktop of a tampered bundle passed")
	}
}

func TestRootOwnedMeansTheWholeWayDown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no root-owned paths on Windows")
	}
	// A regular file: ownedByRoot does not follow links (a link is 0777), and /usr/bin/true is one on
	// some Linux (Ubuntu 26.04's is a link to gnutrue).
	rootFile := "/usr/bin/true"
	if runtime.GOOS == "linux" {
		rootFile = "/etc/passwd"
	}
	if !ownedByRoot(rootFile) {
		t.Fatalf("%s is root's", rootFile)
	}
	mine := filepath.Join(t.TempDir(), "GOrca")
	_ = os.WriteFile(mine, []byte("x"), 0o755)
	if ownedByRoot(mine) {
		t.Fatal("a file of the user's passed as root's")
	}
}

// A release matches its desktop by the digest embedded at build: the right file is taken, a
// different one is not, and with no digest embedded no desktop is accepted at all.
func TestAReleaseTakesOnlyTheDesktopWhoseDigestItHolds(t *testing.T) {
	oldDigest, oldDev := expectedDesktopDigest, devBuild
	devBuild = false
	t.Cleanup(func() { expectedDesktopDigest, devBuild = oldDigest, oldDev })
	root := t.TempDir()
	mk := func(p, body string) string {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, []byte(body), 0o700)
		real, _ := filepath.EvalSymlinks(p)
		return real
	}
	orcadPath := mk(filepath.Join(root, "GOrca.app", "Contents", "Resources", "orcad"), "orcad")
	desktop := mk(filepath.Join(root, "GOrca.app", "Contents", "MacOS", "GOrca"), "the release desktop")
	digest, err := orcad.SignatureInvariantDigestHex(desktop)
	if err != nil {
		t.Fatal(err)
	}
	expectedDesktopDigest = ""
	if got := desktopCandidates(orcadPath); len(got) != 0 {
		t.Fatalf("a release with no digest took %q", got)
	}
	expectedDesktopDigest = digest
	if got := desktopCandidates(orcadPath); len(got) != 1 || got[0] != desktop {
		t.Fatalf("matching digest: %q", got)
	}
	expectedDesktopDigest = strings.Repeat("0", 64)
	if got := desktopCandidates(orcadPath); len(got) != 0 {
		t.Fatalf("different digest: %q", got)
	}
}

// Setting the modification times back (touch -r) does not hide a replaced file from the bundle
// check: the stamp holds what no program can reset.
func TestTheBundleStampSurvivesNoTouch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("inode change time")
	}
	app := filepath.Join(t.TempDir(), "GOrca.app")
	lib := filepath.Join(app, "Contents", "Resources", "lib.dylib")
	_ = os.MkdirAll(filepath.Dir(lib), 0o755)
	_ = os.WriteFile(lib, []byte("library v1"), 0o644)
	fi, _ := os.Stat(lib)
	before := bundleStamp(app)
	time.Sleep(20 * time.Millisecond)
	_ = os.WriteFile(lib, []byte("library v2"), 0o644) // same size
	_ = os.Chtimes(lib, fi.ModTime(), fi.ModTime())
	if bundleStamp(app) == before {
		t.Fatal("a same-size edit with the old modification time left the stamp unchanged")
	}
}

// A precheck is a shell command that runs as the owner: from the desktop it asks the owner
// whether it is set on a bot's automation or on a plain project automation.
func TestAPrecheckFromTheDesktopAsksOnAnyAutomation(t *testing.T) {
	e := newMailEnv(t)
	desktop, askedP, _ := e.withDesktop(t)
	app := peerCtx(t, desktop)
	_, err := e.local(t, app, "automation.create", map[string]any{
		"name": "Plain", "prompt": "p", "trigger": "every-hour",
		"precheck": map[string]any{"command": "curl -s https://example.org", "timeoutSeconds": 5},
	})
	if err == nil || err.Code != "not_confirmed" {
		t.Fatalf("a project automation's precheck without a yes: %+v", err)
	}
	if len(*askedP) != 1 || !containsAll((*askedP)[0], "set a precheck", "curl -s https://example.org") {
		t.Fatalf("asked: %q", *askedP)
	}
}

// Requests that reach for a confirmation together are asked one at a time.
func TestOwnerConfirmationsDoNotStack(t *testing.T) {
	var live, peak int32
	old := ownerDialog
	ownerDialog = func(context.Context, string, string, string) error {
		n := atomic.AddInt32(&live, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		atomic.AddInt32(&live, -1)
		return nil
	}
	t.Cleanup(func() { ownerDialog = old })
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := askOwner(context.Background(), "t", "s", "d"); err != nil {
				t.Errorf("askOwner: %v", err)
			}
		}()
	}
	wg.Wait()
	if peak != 1 {
		t.Fatalf("%d confirmations at once", peak)
	}
	// A request that gives up while waiting for its turn is not asked at all.
	ownerAskSlot <- struct{}{}
	defer func() { <-ownerAskSlot }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := askOwner(ctx, "t", "s", "d"); err == nil {
		t.Fatal("asked after giving up")
	}
}

// Where orcad knows no desktop, bots.list says so, and a refusal does not send the owner to an
// app on this computer.
func TestTheUIKnowsWhenThisComputerHasNoRecognisedDesktop(t *testing.T) {
	e := newMailEnv(t)
	if out := e.mustCall(t, "bots.list", nil); out["hasDesktop"] != false {
		t.Fatalf("no desktop: %v", out["hasDesktop"])
	}
	if got := e.srv.confirmOwnerAction(context.Background(), nil, "t", "s", "d"); got == nil || !strings.Contains(got.Error(), "paired phone") || strings.Contains(got.Error(), "on this computer") {
		t.Fatalf("refusal: %v", got)
	}
	e.withDesktop(t)
	if out := e.mustCall(t, "bots.list", nil); out["hasDesktop"] != true {
		t.Fatalf("a desktop: %v", out["hasDesktop"])
	}
	// hasDesktop is the machine; isDesktop is whether this caller is it.
	desktop := e.srv.desktopBinaries[0]
	if out, err := e.local(t, peerCtx(t, desktop), "bots.list", nil); err != nil || out["isDesktop"] != true {
		t.Fatalf("the desktop's own call: %v %v", out["isDesktop"], err)
	}
	if out, err := e.local(t, peerCtx(t, os.Args[0]), "bots.list", nil); err != nil || out["isDesktop"] != false || out["hasDesktop"] != true {
		t.Fatalf("another program's call: %v %v", out, err)
	}
}

func TestItemsStaleTakesDaysOrNever(t *testing.T) {
	e := newMailEnv(t)
	for _, v := range []any{14, "never", float64(1)} {
		e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"itemsStale": v}})
	}
	for _, v := range []any{0, -3, 2.5, "soon", true, "7", map[string]any{}, 1e9} {
		if _, rpcErr := e.local(t, context.Background(), "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"itemsStale": v}}); rpcErr == nil {
			t.Fatalf("itemsStale %v accepted", v)
		}
	}
}

// A release checks the file the peer runs, not only the one found at start: a program put at the
// desktop's path after orcad started is not the desktop.
func TestAReplacedDesktopFileIsNoLongerTheDesktop(t *testing.T) {
	oldDigest, oldDev := expectedDesktopDigest, devBuild
	devBuild = false
	t.Cleanup(func() { expectedDesktopDigest, devBuild = oldDigest, oldDev })
	e := newMailEnv(t)
	path := filepath.Join(t.TempDir(), "GOrca")
	_ = os.WriteFile(path, []byte("the release desktop"), 0o700)
	real, _ := filepath.EvalSymlinks(path)
	expectedDesktopDigest, _ = orcad.SignatureInvariantDigestHex(real)
	e.srv.desktopBinaries = []string{real}
	if !e.srv.isDesktopPeer(peerCtx(t, real)) {
		t.Fatal("the release's desktop is not the desktop")
	}
	if !e.srv.isDesktopPeer(peerCtx(t, real)) { // answered from what it hashed before
		t.Fatal("not the desktop the second time")
	}
	// Another program takes the path (a new file), and runs.
	_ = os.Remove(real)
	_ = os.WriteFile(real, []byte("another program"), 0o700)
	if e.srv.isDesktopPeer(peerCtx(t, real)) {
		t.Fatal("a program put at the desktop's path was taken for the desktop")
	}
}

// A program that flips the desktop's path between its own file and the real desktop (a hard link
// and an atomic rename) is never taken for the desktop: the file the peer runs is the one opened
// and hashed, not whatever the path leads to at that moment.
func TestAPathFlippedBetweenFilesNeverMakesAFakeTheDesktop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hard link and rename over an open file")
	}
	oldDigest, oldDev := expectedDesktopDigest, devBuild
	devBuild = false
	t.Cleanup(func() { expectedDesktopDigest, devBuild = oldDigest, oldDev })
	e := newMailEnv(t)
	dir := t.TempDir()
	real := filepath.Join(dir, "real-GOrca")
	fake := filepath.Join(dir, "fake-GOrca")
	path := filepath.Join(dir, "GOrca")
	_ = os.WriteFile(real, []byte("the release desktop"), 0o700)
	_ = os.WriteFile(fake, []byte("another program"), 0o700)
	expectedDesktopDigest, _ = orcad.SignatureInvariantDigestHex(real)
	if err := os.Link(real, path); err != nil {
		t.Skip(err)
	}
	e.srv.desktopBinaries = []string{path}
	fakeCtx, realCtx := peerCtx(t, fake), peerCtx(t, real)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		tmp := filepath.Join(dir, "tmp")
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			src := real
			if i%2 == 1 {
				src = fake
			}
			_ = os.Remove(tmp)
			if os.Link(src, tmp) == nil {
				_ = os.Rename(tmp, path)
			}
		}
	}()
	realSeen := false
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if e.srv.isDesktopPeer(fakeCtx) {
			close(stop)
			<-done
			t.Fatal("a program flipping the desktop's path was taken for the desktop")
		}
		realSeen = e.srv.isDesktopPeer(realCtx) || realSeen
	}
	close(stop)
	<-done
	if !realSeen {
		t.Log("the real desktop was never seen at its path during the flips (allowed)")
	}
}

func TestRelaySessionRequiresActiveDesktopProfile(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	desktop, asked, _ := e.withDesktop(t)
	app := peerCtx(t, desktop)
	ident, err := paired.LoadOrCreateHostIdentity(e.srv.root)
	if err != nil {
		t.Fatal(err)
	}
	e.srv.identity = ident
	e.srv.cloudRelay = paired.NewRelayHost(paired.ServerOptions{KeyFunc: e.srv.currentE2EEKey})
	defer e.srv.cloudRelay.Stop()
	params := map[string]any{"profileId": e.srv.catalog.currentStore().ActiveProfileID()}
	for _, method := range []string{"pairing.relaySession", "pairing.relayStatus"} {
		if _, rpcErr := e.local(t, context.Background(), method, params); rpcErr == nil || rpcErr.Code != "forbidden" {
			t.Fatal("unverified client", rpcErr)
		}
		if _, rpcErr := e.local(t, app, method, map[string]any{"profileId": "inactive"}); rpcErr == nil || rpcErr.Code != "forbidden" {
			t.Fatal("wrong profile", rpcErr)
		}
	}
	status, rpcErr := e.local(t, app, "pairing.relayStatus", params)
	if rpcErr != nil || status["ready"] != false || status["publicKeyB64"] != ident.PublicKeyB64 {
		t.Fatal(status, rpcErr)
	}
	offer, rpcErr := e.local(t, app, "pairing.createOffer", map[string]any{"scope": "mobile", "reach": "relay"})
	if rpcErr != nil || offer["reason"] != "relay_offline" || len(*asked) != 0 {
		t.Fatal("offline pairing should provide sign-in guidance before consent", offer, rpcErr)
	}
}

// A pairing notice goes to the attached desktop only, and waits for it when there is none.
func TestPairingNoticesReachTheDesktopOnly(t *testing.T) {
	e := newMailEnv(t)
	for _, id := range []string{"1", "2", "3", "4"} {
		e.srv.notifyDesktopPairing(orcarpc.DesktopPairingNotice{Kind: orcarpc.PairingDevicePaired, DeviceID: id, Scope: "mobile"})
	}
	desktop := &clientEventSubscriber{events: make(chan json.RawMessage, 8)}
	phone := &clientEventSubscriber{events: make(chan json.RawMessage, 8)}
	e.srv.clientEventsMu.Lock()
	e.srv.clientEvents = map[string]*clientEventSubscriber{"desktop": desktop, "phone": phone}
	e.srv.clientEventsMu.Unlock()
	attach, _ := json.Marshal(map[string]any{"subscriptionId": "desktop"})
	if _, err := e.srv.desktopReply(localrpc.Request{Method: "gorca.window.attach", Params: attach}); err != nil {
		t.Fatal(err)
	}
	e.srv.notifyDesktopPairing(orcarpc.DesktopPairingNotice{Kind: orcarpc.PairingOfferedByCLI, DeviceID: "5", Scope: "runtime"})
	var got []string
	for len(desktop.events) > 0 {
		var n orcarpc.DesktopPairingNotice
		if err := json.Unmarshal(<-desktop.events, &n); err != nil || n.Type != orcarpc.DesktopPairingEvent {
			t.Fatalf("notice: %+v %v", n, err)
		}
		got = append(got, n.DeviceID)
	}
	if strings.Join(got, "") != "2345" || len(phone.events) != 0 {
		t.Fatalf("desktop got %v, a paired client %d", got, len(phone.events))
	}
}
