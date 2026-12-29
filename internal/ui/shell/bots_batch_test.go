package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/botbundle"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func botZip(t *testing.T, name string) botbundle.Bundle {
	t.Helper()
	return botbundle.Bundle{Manifest: botbundle.Manifest{Bot: botbundle.Bot{Name: name, Agent: "claude"}}, Files: map[string][]byte{"SOUL.md": []byte(name)}}
}

func TestBatchImportGoesOnAfterAFailure(t *testing.T) {
	batch, err := botbundle.WriteBatch([]botbundle.Bundle{botZip(t, "One"), botZip(t, "Two"), botZip(t, "Three")}, []botbundle.BatchFolder{{Name: "Work", Bots: []int{0, 2}}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	from := filepath.Join(t.TempDir(), "bots.zip")
	if err := os.WriteFile(from, batch, 0o600); err != nil {
		t.Fatal(err)
	}
	app := sampleBotsApp(t)
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		if req.Method != "bots.import.bundle" {
			return nil, &orcarpc.RPCError{Code: "unavailable", Message: "not in this test"}
		}
		var p struct{ Data []byte }
		_ = json.Unmarshal(req.Params, &p)
		b, err := botbundle.Read(p.Data)
		if err != nil || b.Bot.Name == "Two" {
			return nil, &orcarpc.RPCError{Code: "invalid_argument", Message: "Not this one"}
		}
		return map[string]any{"bot": map[string]any{"id": "new-" + b.Bot.Name, "name": b.Bot.Name}, "notes": []string{}}, nil
	})
	app.PickBotFiles = func() ([]string, error) { return []string{from}, nil }
	app.openBotBundle("")
	d := app.Bots.Batch
	if d == nil || app.Bots.Bundle != nil {
		t.Fatal("no list of the three")
	}
	tester := newAppTester(app, func() {
		bots.RenderBatch(app.Bots, bots.Callbacks{Palette: theme.Dark, LocalActions: bots.LocalActions{OnBatchImport: app.importBatch}})
	}, 700, 700)
	tester.Frame()
	if err := tester.Click("Create 3 bots"); err != nil {
		t.Fatal(err, tester.Texts())
	}
	tester.changed()
	if d.Working || !tester.HasText("Not this one") || !tester.HasText("Try 1 bot again") {
		t.Fatal(tester.Texts())
	}
	folders := app.Bots.CurrentSidebarLayout().Folders
	if len(folders) != 1 || folders[0].Name != "Work" || len(folders[0].Keys) != 2 {
		t.Fatalf("%+v", folders)
	}
}
