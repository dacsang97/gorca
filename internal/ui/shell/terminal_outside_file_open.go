package shell

import (
	"context"
	"path"
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui/markdown"
)

// viewOnlyExtensions are file types the OS opens in a viewer (Preview, a text
// viewer, the browser for SVG). Anything else — .command, .app, .pkg, scripts —
// could run code when opened, so a terminal link to it only reveals the file.
var viewOnlyExtensions = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".bmp": true, ".tif": true, ".tiff": true, ".heic": true, ".svg": true,
	".pdf": true, ".txt": true, ".log": true, ".md": true, ".json": true, ".csv": true,
}

func isViewOnlyFile(absPath string) bool {
	return viewOnlyExtensions[strings.ToLower(filepath.Ext(absPath))]
}

// openLocalFileOutsideWorkspace hands a local file the in-app viewer cannot
// show (a PDF, a HEIC photo) to the OS: opened when view-only, revealed otherwise.
func openLocalFileOutsideWorkspace(absPath string, openPath func(string) error, reveal func(string)) error {
	if isViewOnlyFile(absPath) {
		return openPath(absPath)
	}
	reveal(absPath)
	return nil
}

// isOutsideWorkspacePath reports whether an editor tab's path is absolute,
// which only files outside every workspace (read through a grant) have.
func isOutsideWorkspacePath(p string) bool {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\\`) {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

// isLocalWorktree reports whether cl's files of a workspace are this computer's. The snapshot knows
// only the active machine's workspaces.
func (a *App) isLocalWorktree(cl *orcarpc.Client, wtID string) bool {
	kind := a.Store.Snapshot().WorktreeByID[wtID].HostKind
	return cl != nil && cl.Local != nil && (kind == "" || kind == "local")
}

// loadWorkspaceDoc reads a workspace file for its tab: images decoded for the
// viewer, everything else as text (Markdown with its relative images).
func (a *App) loadWorkspaceDoc(cl *orcarpc.Client, wtID, relPath string) *editorpane.DocState {
	ctx := context.Background()
	if editorpane.IsImagePath(relPath) {
		res, err := cl.FilesReadPreview(ctx, wtID, relPath)
		if err == nil && res.IsImage {
			if data, dErr := res.Bytes(); dErr == nil {
				return editorpane.NewImageDocState(wtID, relPath, data)
			}
		}
		// Not a real image (or an old host): fall through to the text read.
	}
	res, err := cl.FilesRead(ctx, wtID, relPath)
	if err != nil {
		return &editorpane.DocState{WorktreeID: wtID, FilePath: relPath, LoadError: err.Error()}
	}
	doc := editorpane.NewDocState(wtID, relPath, res.Content, res.BaselineSignature(), 0, res.IsBinary || res.Truncated, res.EffectiveSize())
	if editorpane.IsMarkdownPath(relPath) && a.isLocalWorktree(cl, wtID) {
		if root := a.Store.Snapshot().WorktreeByID[wtID].Path; root != "" {
			doc.MD.LoadImage = markdown.FileImages(filepath.Join(root, filepath.FromSlash(path.Dir(relPath))))
		}
	}
	return doc
}

// loadOutsideDoc reads a file outside every workspace through its read-only
// grant. viewable is false for binaries the in-app viewer cannot show.
func (a *App) loadOutsideDoc(cl *orcarpc.Client, wtID, absPath, grantID string) (doc *editorpane.DocState, viewable bool) {
	res, err := cl.FilesReadTerminalArtifactPreview(context.Background(), wtID, grantID, absPath)
	if err != nil {
		return &editorpane.DocState{WorktreeID: wtID, FilePath: absPath, LoadError: err.Error(), ReadOnly: true}, true
	}
	if res.IsImage {
		data, dErr := res.Bytes()
		if dErr != nil {
			return &editorpane.DocState{WorktreeID: wtID, FilePath: absPath, LoadError: dErr.Error(), ReadOnly: true}, true
		}
		doc = editorpane.NewImageDocState(wtID, absPath, data)
		doc.ReadOnly = true
		return doc, true
	}
	if res.IsBinary {
		return nil, false
	}
	doc = editorpane.NewDocState(wtID, absPath, res.Content, "", 0, false, int64(len(res.Content)))
	doc.SetReadOnly()
	if editorpane.IsMarkdownPath(absPath) && a.isLocalWorktree(cl, wtID) {
		doc.MD.LoadImage = markdown.FileImages(filepath.Dir(absPath))
	}
	return doc, true
}

// openOutsideFile shows a file outside every workspace in a read-only tab, as
// Orca does for an agent's screenshot under $TMPDIR. The tab stays on this
// desktop: the host's session tabs hold workspace-relative paths only.
func (a *App) openOutsideFile(f linkedFile, line, col int) {
	wtID, absPath := f.WorktreeID, f.AbsolutePath
	doc, viewable := a.loadOutsideDoc(f.cl, wtID, absPath, f.GrantID)
	if !viewable || unviewable(doc) {
		a.openWithSystem(f)
		return
	}
	if line > 0 || col > 0 {
		doc.GoTo(line, col)
	}
	a.mu.Lock()
	a.Docs[wtID+":"+absPath] = doc
	a.mu.Unlock()
	a.Layout.OpenOrFocusTab(splittree.Tab{
		Kind:       splittree.TabEditor,
		Title:      filepath.Base(absPath),
		WorktreeID: wtID,
		FilePath:   absPath,
	}, func(t splittree.Tab) bool {
		return t.Kind == splittree.TabEditor && t.WorktreeID == wtID && t.FilePath == absPath
	})
	a.InvalidateViews()
}

// Restores need a fresh grant but must not reopen or refocus a tab.
func (a *App) loadRestoredOutsideDoc(cl *orcarpc.Client, wtID, absPath string) *editorpane.DocState {
	res, err := cl.FilesResolveTerminalPath(context.Background(), wtID, "", absPath)
	if err == nil && res != nil && res.Exists && !res.IsDirectory && res.RelativePath != "" {
		return a.loadWorkspaceDoc(cl, wtID, res.RelativePath) // it is in this workspace after all
	}
	if err != nil || res == nil || !res.Exists || res.IsDirectory || res.OpenTarget == nil || res.OpenTarget.GrantID == "" {
		msg := "File is no longer available"
		if err != nil {
			msg = err.Error()
		}
		return &editorpane.DocState{WorktreeID: wtID, FilePath: absPath, LoadError: msg, ReadOnly: true}
	}
	doc, viewable := a.loadOutsideDoc(cl, wtID, res.OpenTarget.AbsolutePath, res.OpenTarget.GrantID)
	if !viewable {
		return &editorpane.DocState{WorktreeID: wtID, FilePath: absPath, LoadError: "Cannot preview this file.", IsBinary: true, ReadOnly: true}
	}
	return doc
}
