package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestTerminalFolderLinkRevealsNestedDirectory(t *testing.T) {
	const runtimeID, token = "terminal-folder-fixture", "fixture-owner"
	const wtID, handle, raw = "wt1", "term_source", "./ref/orca"
	ln, kind, err := localrpc.Listen(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		_ = localrpc.Serve(t.Context(), ln, runtimeID, token, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			var params map[string]string
			if req.Method != "files.resolveTerminalPath" || json.Unmarshal(req.Params, &params) != nil ||
				params["worktree"] != "id:"+wtID || params["terminal"] != handle || params["pathText"] != raw {
				t.Errorf("wrong terminal path request: %s %s", req.Method, req.Params)
				return nil, &orcarpc.RPCError{Code: "invalid_argument", Message: "unexpected request"}
			}
			return orcarpc.ResolvedTerminalPath{Worktree: wtID, RelativePath: "ref/orca", Exists: true, IsDirectory: true}, nil
		})
	}()
	startedAt, _ := orcad.ProcessStartTimeMS(os.Getpid())
	local, err := orcarpc.NewLocalClientFromMetadata(&orcad.RuntimeMetadata{
		RuntimeID: runtimeID, AuthToken: token, PID: os.Getpid(), StartedAt: startedAt,
		Transports: []orcad.RuntimeTransport{{Kind: kind, Endpoint: ln.Addr().String()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{Local: local}
	posted := make(chan func(), 1)
	app.PostUI = func(fn func()) { posted <- fn }
	app.Layout.RightPanelVisible = false
	app.Explorer.ResetForWorktree(wtID, "workspace", "/workspace")
	root := []orcarpc.DirEntry{{Name: "ref", IsDirectory: true}}
	for i := range 40 {
		root = append(root, orcarpc.DirEntry{Name: fmt.Sprintf("folder-%02d", i), IsDirectory: true})
	}
	for folder, entries := range map[string][]orcarpc.DirEntry{
		"":         root,
		"ref":      {{Name: "orca", IsDirectory: true}},
		"ref/orca": {{Name: "README.md"}},
	} {
		app.Explorer.LoadDirectory(wtID, folder, false, func() ([]orcarpc.DirEntry, error) { return entries, nil }, nil)
	}

	app.OpenTerminalFileLink(wtID, handle, raw)
	select {
	case apply := <-posted:
		apply()
	case <-time.After(2 * time.Second):
		t.Fatal("directory link did not schedule a reveal")
	}
	if !app.Layout.RightPanelVisible || app.RightTab != RightTabFiles {
		t.Fatal("directory link did not open Files")
	}
	tt := ui.NewTester(func(c *ui.Context) { app.renderRightPanel(c, app.Store.Snapshot(), theme.Dark) }, 400, 300)
	tt.Frame()
	if !tt.HasText("README.md") {
		t.Fatalf("directory was not expanded in Files: %v", tt.Texts())
	}
}
