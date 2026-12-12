package orcadserver

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// The desktop opens an agent's screenshot outside every workspace in a tab:
// resolve the clicked path, then read it through the grant the resolve minted.
// Workspace images read through files.readPreview.
func TestLocalClientPreviewsOutsideAndWorkspaceImages(t *testing.T) {
	ctx, local, _, _, _, wtA, _, fakeHome := startPairedMobileServerFixture(t)
	lc := &orcarpc.Client{Local: local}
	pngBytes := sampleTestPNG(t)

	outsideDir := filepath.Join(fakeHome, "tmp-shots")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(outsideDir, "experimental-program-resume.png")
	if err := os.WriteFile(shot, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := lc.FilesResolveTerminalPath(ctx, wtA.ID, "", "file://"+filepath.ToSlash(shot))
	if err != nil || res == nil || !res.Exists {
		t.Fatalf("resolve outside file URL: %v %+v", err, res)
	}
	if res.RelativePath != "" || res.OpenTarget == nil || res.OpenTarget.Kind != "absolute-file" || res.OpenTarget.GrantID == "" {
		t.Fatalf("outside file must come back as an absolute-file grant: %+v", res)
	}
	prev, err := lc.FilesReadTerminalArtifactPreview(ctx, wtA.ID, res.OpenTarget.GrantID, res.OpenTarget.AbsolutePath)
	if err != nil || !prev.IsImage {
		t.Fatalf("read outside image through grant: %v %+v", err, prev)
	}
	if data, err := prev.Bytes(); err != nil || !bytes.Equal(data, pngBytes) {
		t.Fatalf("outside image bytes differ: %v", err)
	}

	if err := os.WriteFile(filepath.Join(wtA.Path, "logo.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := lc.FilesReadPreview(ctx, wtA.ID, "logo.png")
	if err != nil || !ws.IsImage {
		t.Fatalf("workspace image preview: %v %+v", err, ws)
	}
	if data, err := ws.Bytes(); err != nil || !bytes.Equal(data, pngBytes) {
		t.Fatalf("workspace image bytes differ: %v", err)
	}
}
