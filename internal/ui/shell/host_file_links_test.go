package shell

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

const apkPath = "/Users/dev/delivery/My App.apk"

// remoteFiles is the machine "studio", which Alpha runs on. This computer's own host is the active
// one, and must never be asked for studio's files.
type remoteFiles struct {
	*itemLinks
	apk     []byte
	breakAt int64 // when set, reads from here on fail
	offered string
	saveTo  string
}

func newRemoteFiles(t *testing.T) *remoteFiles {
	t.Helper()
	r := &remoteFiles{
		itemLinks: &itemLinks{App: sampleBotsApp(t), t: t, queued: make(chan func(), 256)},
		apk:       bytes.Repeat([]byte("apk\x00"), 250_000), // three reads
		saveTo:    filepath.Join(t.TempDir(), "saved.apk"),
	}
	r.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		if strings.HasPrefix(req.Method, "files.") {
			t.Errorf("asked this computer for a file of studio: %s", req.Params)
		}
		return nil, &orcarpc.RPCError{Code: "unavailable", Message: "not in this test"}
	})
	list := append([]bots.Bot(nil), r.Bots.Bots...)
	list[0].MachineID = "studio"
	r.Bots.SetBots(list)
	r.Bots.SelectedID = "b1"
	r.botClients["studio"] = remoteTestClient(t, r.answer)
	r.PickSavePath = func(name string) (string, error) { r.offered = name; return r.saveTo, nil }
	r.PostUI = func(fn func()) { r.queued <- fn }
	// The chat was opened before the host told which task it is for.
	r.ensureChatSessionOn("studio", splittree.Tab{SessionID: "sess_task", WorktreeID: "folder:ws1", Agent: "omp"}, 0)
	t.Cleanup(func() { r.mu.Lock(); r.stopChatStreamsLocked(nil); r.mu.Unlock() })
	r.Bots.Details["b1"].Work = []bots.Work{{SessionID: "sess_task", WorktreeID: "wt-cozy"}}
	return r
}

func (r *remoteFiles) answer(req orcarpc.Request) (any, *orcarpc.RPCError) {
	raw, _ := json.Marshal(req.Params)
	var p struct {
		Worktree, PathText, RelativePath, GrantID string
		Offset                                    int64
		Length                                    int
	}
	_ = json.Unmarshal(raw, &p)
	outside := func(path string) any {
		return map[string]any{
			"worktree": p.Worktree, "relativePath": nil, "absolutePath": path, "exists": true,
			"openTarget": map[string]any{"kind": "absolute-file", "absolutePath": path, "grantId": path, "readOnly": true},
		}
	}
	switch req.Method {
	case "files.resolveTerminalPath":
		switch at := p.Worktree + " " + p.PathText; at {
		case "id:wt-cozy ../delivery/My App.apk", "id:folder:ws1 " + apkPath:
			return outside(apkPath), nil
		case "id:wt-cozy ../delivery/report.md", "id:folder:ws1 /Users/dev/delivery/report.md":
			return outside("/Users/dev/delivery/report.md"), nil
		case "id:wt-cozy build/game.apk", "id:folder:ws1 /Users/dev/cozy/build/game.apk":
			if strings.HasPrefix(p.PathText, "/") {
				return outside(p.PathText), nil
			}
			return map[string]any{"worktree": "wt-cozy", "relativePath": "build/game.apk", "absolutePath": "/Users/dev/cozy/build/game.apk", "exists": true}, nil
		case "id:wt-cozy ../delivery":
			return map[string]any{"worktree": "wt-cozy", "absolutePath": "/Users/dev/delivery", "exists": true, "isDirectory": true}, nil
		}
		return map[string]any{"exists": false}, nil
	case "files.readTerminalArtifactPreview":
		if strings.HasSuffix(p.GrantID, ".md") {
			return map[string]any{"content": "# Phone checks"}, nil
		}
		return map[string]any{"content": "", "isBinary": true}, nil
	case "files.readTerminalArtifactChunk", "files.readChunk":
		if r.breakAt > 0 && p.Offset >= r.breakAt {
			return nil, &orcarpc.RPCError{Code: "runtime_error", Message: "The disk went away"}
		}
		end := min(p.Offset+int64(p.Length), int64(len(r.apk)))
		return map[string]any{"contentBase64": r.apk[p.Offset:end], "bytesRead": end - p.Offset, "eof": end == int64(len(r.apk))}, nil
	}
	return map[string]any{}, nil
}

func (r *remoteFiles) open(link string) { r.chatSession("sess_task").MDOpts.OnLink(link) }

// notice waits for a toast that starts so.
func (r *remoteFiles) notice(title string) ui.Toast {
	r.t.Helper()
	var got ui.Toast
	r.until("the toast "+title, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, n := range r.pendingNotices {
			if strings.HasPrefix(n.Title, title) {
				got = n
				return true
			}
		}
		if len(r.queued) == 0 {
			r.queued <- func() { time.Sleep(time.Millisecond) }
		}
		return false
	})
	return got
}

func remoteTestClient(t *testing.T, answer func(orcarpc.Request) (any, *orcarpc.RPCError)) *orcarpc.Client {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(paired.NewStreaming(key, func(string) bool { return true }, func(ctx context.Context, conn *paired.Connection, msg paired.Message) error {
		var req orcarpc.Request
		if err := json.Unmarshal(msg.Payload, &req); err != nil {
			return err
		}
		out, refused := answer(req)
		result, _ := json.Marshal(out)
		raw, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: refused == nil, Result: result, Error: refused})
		return conn.SendText(ctx, raw)
	}))
	t.Cleanup(server.Close)
	ws := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: "ws" + strings.TrimPrefix(server.URL, "http"), DeviceToken: "test-device",
		PinnedDesktopPub: key.PublicKey().Bytes(), DisableReconnect: true,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := ws.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	cl := &orcarpc.Client{WS: ws}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

func TestChatLinkDownloadsAFileOfTheBotsMachine(t *testing.T) {
	for link, name := range map[string]string{
		"../delivery/My%20App.apk": "My App.apk", // outside every workspace
		"build/game.apk":           "game.apk",   // in the task's workspace
	} {
		t.Run(name, func(t *testing.T) {
			r := newRemoteFiles(t)
			r.open(link)
			done := r.notice("Downloaded saved.apk")
			if got, err := os.ReadFile(r.saveTo); err != nil || !bytes.Equal(got, r.apk) {
				t.Fatalf("saved %d bytes of %d: %v", len(got), len(r.apk), err)
			}
			if r.offered != name {
				t.Errorf("offered to save as %q", r.offered)
			}
			// An installer could run: it is shown, not opened.
			if done.Type != uikit.ToastSuccess || done.Action != "Show in Folder" {
				t.Errorf("the toast is %q with %q", done.Type, done.Action)
			}
		})
	}
}

func TestChatLinkOpensTextOfTheBotsMachineBesideTheChat(t *testing.T) {
	r := newRemoteFiles(t)
	r.open("../delivery/report.md")
	r.until("the report", func() bool { return r.botsMeta.editorDoc != nil })
	doc := r.botsMeta.editorDoc
	if doc.FileText() != "# Phone checks" || !doc.ReadOnly || r.Bots.Editing != "/Users/dev/delivery/report.md" {
		t.Fatalf("%q, read-only %v, editing %q", doc.FileText(), doc.ReadOnly, r.Bots.Editing)
	}
}

func TestFailedDownloadKeepsTheFileItWouldReplace(t *testing.T) {
	r := newRemoteFiles(t)
	r.breakAt = 1
	if err := os.WriteFile(r.saveTo, []byte("older"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.open("../delivery/My%20App.apk")
	if n := r.notice("Failed to download saved.apk"); n.Type != uikit.ToastError || n.Description != "The disk went away" {
		t.Errorf("%q: %q", n.Type, n.Description)
	}
	if got, _ := os.ReadFile(r.saveTo); string(got) != "older" {
		t.Errorf("the file there became %d bytes", len(got))
	}
	if left, _ := os.ReadDir(filepath.Dir(r.saveTo)); len(left) != 1 {
		t.Errorf("a part of the download was left behind: %v", left)
	}
}

func TestCanceledDownloadSaysNothing(t *testing.T) {
	r := newRemoteFiles(t)
	r.saveTo = ""
	r.downloadLinkedFile(linkedFile{cl: r.botClients["studio"], HostFile: orcarpc.HostFile{WorktreeID: "w", AbsolutePath: apkPath, GrantID: apkPath}})
	if len(r.pendingNotices) != 0 {
		t.Fatalf("%+v", r.pendingNotices)
	}
}

func TestChatLinkSaysWhyAFileDidNotOpen(t *testing.T) {
	r := newRemoteFiles(t)
	r.open("../delivery/gone.apk")
	if n := r.notice("File not found"); n.Description != "../delivery/gone.apk" {
		t.Errorf("missing: %q", n.Description)
	}
	r.open("../delivery")
	if n := r.notice("This computer can't open the folder"); n.Description != "/Users/dev/delivery" {
		t.Errorf("folder: %q", n.Description)
	}
	r.tt = newAppTester(r.App, r.View, 1100, 820)
	r.tt.changed()
	if !r.tt.HasText("File not found") || !r.tt.HasText("../delivery/gone.apk") {
		t.Errorf("not on screen: %q", r.tt.Texts())
	}
	snapshot(t, r.tt, "file-link-toasts")

	// A host that does not answer is not a missing file.
	delete(r.botClients, "studio")
	r.ConnectMachine = func(context.Context, string) (*orcarpc.Client, error) { return nil, errors.New("studio is offline") }
	r.open("../delivery/My%20App.apk")
	if n := r.notice("Couldn't check ../delivery/My App.apk"); n.Description != "studio is offline" {
		t.Errorf("offline: %q", n.Description)
	}
}

func TestDownloadNameSuitsThisComputer(t *testing.T) {
	for path, want := range map[string]string{
		"/a/b/CozySort-package1-dev.apk": "CozySort-package1-dev.apk",
		`C:\builds\game.exe`:             "game.exe",
		"/a/what: now?.txt":              "what_ now_.txt",
		"/a/..":                          "download",
	} {
		if got := downloadName(path); got != want {
			t.Errorf("%q: %q, want %q", path, got, want)
		}
	}
}
