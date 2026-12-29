package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/botbundle"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

// largeBundle does not compress, so its zip takes several messages.
func largeBundle(t *testing.T) []byte {
	t.Helper()
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ \n,.;:()"
	noise, r := make([]byte, 3*botbundle.ChunkBytes), rand.New(rand.NewPCG(1, 2))
	for i := range noise {
		noise[i] = letters[r.IntN(len(letters))]
	}
	zip, err := botbundle.Write(botbundle.Bundle{
		Manifest: botbundle.Manifest{Bot: botbundle.Bot{Name: "Scout", Agent: "codex"}},
		Files:    map[string][]byte{"SOUL.md": []byte("Keeps notes."), "skills/big/data.txt": noise},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(zip) < 2*botbundle.ChunkBytes {
		t.Fatalf("the zip is only %d bytes", len(zip))
	}
	return zip
}

func TestBotExportIsReadInPiecesAndSaved(t *testing.T) {
	zip := largeBundle(t)
	app := sampleBotsApp(t)
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		var p struct{ Offset int }
		_ = json.Unmarshal(req.Params, &p)
		switch req.Method {
		case "bots.export.start":
			return map[string]any{"exportId": "x", "size": len(zip)}, nil
		case "bots.export.read":
			return map[string]any{"data": zip[p.Offset:min(p.Offset+botbundle.ChunkBytes, len(zip))]}, nil
		}
		return map[string]any{}, nil
	})
	got, err := app.fetchBotExport(app.Bots.Bots[0], func() bool { return true })
	if err != nil || !bytes.Equal(got, zip) {
		t.Fatalf("%d of %d bytes: %v", len(got), len(zip), err)
	}
	if _, err := app.fetchBotExport(app.Bots.Bots[0], func() bool { return false }); !errors.Is(err, errExportClosed) {
		t.Fatalf("a closed dialog went on reading: %v", err)
	}

	opened, err := bots.ReadBundle(got)
	if err != nil {
		t.Fatal(err)
	}
	d := &bots.BundleDraft{Bot: app.Bots.Bots[0], Working: true}
	d.Opened(opened)
	app.Bots.Bundle = d
	to := filepath.Join(t.TempDir(), "saved.zip")
	offered := ""
	app.PickSavePath = func(name string) (string, error) { offered = name; return "", nil }
	app.saveBotExport(d)
	if offered != "Scout.gorca-bot.zip" || d.Working || app.Bots.Bundle != d {
		t.Fatalf("offered %q; after cancelling, working %v", offered, d.Working)
	}
	app.PickSavePath = func(string) (string, error) { return to, nil }
	app.saveBotExport(d)
	saved, err := os.ReadFile(to)
	if err != nil || app.Bots.Bundle != nil {
		t.Fatal(err)
	}
	if b, err := botbundle.Read(saved); err != nil || len(b.Files) != 2 {
		t.Fatalf("%v, %d files", err, len(b.Files))
	}
}

func TestBotImportSendsPiecesAndOpensTheBot(t *testing.T) {
	zip := largeBundle(t)
	var sent []byte
	pieces := 0
	app := sampleBotsApp(t)
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		if req.Method != "bots.import.bundle" {
			return nil, &orcarpc.RPCError{Code: "unavailable", Message: "not in this test"}
		}
		var p struct {
			UploadID     string
			Size, Offset int
			Data         []byte
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Offset != len(sent) || (pieces > 0) != (p.UploadID == "u1") {
			t.Errorf("piece %d at %d of %d, upload %q: %v", pieces, p.Offset, len(sent), p.UploadID, err)
		}
		pieces++
		if sent = append(sent, p.Data...); len(sent) < p.Size {
			return map[string]any{"uploadId": "u1", "received": len(sent)}, nil
		}
		return map[string]any{"bot": map[string]any{"id": "new", "name": "Scout 2"}, "notes": []string{"Tool fetch waits for your approval."}}, nil
	})
	from := filepath.Join(t.TempDir(), "scout.zip")
	if err := os.WriteFile(from, zip, 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickBotFiles = func() ([]string, error) { return []string{from}, nil }
	app.openBotBundle("")
	d := app.Bots.Bundle
	if d == nil || !d.Import || d.FileName != "scout.zip" || d.Where != "This computer" {
		t.Fatalf("%+v", d)
	}
	d.Working = true
	app.importBot(d)
	if pieces < 3 || app.Bots.Bundle != nil || app.Bots.SelectedID != "new" {
		t.Fatalf("%d pieces, problem %q, selected %q", pieces, d.Problem, app.Bots.SelectedID)
	}
	if b, err := botbundle.Read(sent); err != nil || len(b.Files) != 2 {
		t.Fatalf("%v, %d files", err, len(b.Files))
	}
}

func TestBotFileProblemsAreTold(t *testing.T) {
	app := sampleBotsApp(t)
	from := filepath.Join(t.TempDir(), "notes.zip")
	if err := os.WriteFile(from, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickBotFiles = func() ([]string, error) { return []string{from}, nil }
	app.openBotBundle("")
	if app.Bots.Bundle != nil || len(app.pendingNotices) != 1 || app.pendingNotices[0].Description != botbundle.ErrNotBundle.Error() {
		t.Fatalf("%+v", app.pendingNotices)
	}
	if got := bundleReason(&orcarpc.RPCError{Code: "method_not_found", Message: "bots.export.start"}); !strings.Contains(got, "Update GOrca") {
		t.Fatal(got)
	}
}
