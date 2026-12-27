package shell

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// linkedFile is a file a link named, on the machine that has it.
type linkedFile struct {
	orcarpc.HostFile
	cl *orcarpc.Client
	// here says that machine is this computer, whose files the system can open.
	here bool
}

// OpenTerminalFileLink opens a file or folder a terminal of the active machine printed.
func (a *App) OpenTerminalFileLink(wtID, terminalHandle, rawLink string) {
	if wtID == "" {
		wtID = a.Store.Snapshot().ActiveWorktreeID
	}
	a.openFileLink(a.currentActiveMachineID(), wtID, terminalHandle, rawLink)
}

// chatWorkspace is where a chat runs, which its relative links start from. A chat a bot started for
// a task runs in the task's workspace, which the host may tell only after the chat was opened.
func (a *App) chatWorkspace(machineID, sessionID, opened string) string {
	for _, b := range a.Bots.Bots {
		d := a.Bots.Details[b.ID]
		if b.MachineID != machineID || d == nil {
			continue
		}
		for _, w := range d.Work {
			if w.SessionID == sessionID && w.WorktreeID != "" {
				return w.WorktreeID
			}
		}
	}
	return opened
}

// chatLinkPath is the path a link in Markdown names: there, a space is %20.
func chatLinkPath(link, path string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(link)), "file:") {
		return path // already decoded
	}
	if decoded, err := url.PathUnescape(path); err == nil {
		return decoded
	}
	return path
}

// openFileLink opens a path as the machine it was written on resolves it: never this computer's
// file of the same name.
func (a *App) openFileLink(machineID, wtID, terminalHandle, rawLink string) {
	active := a.Client()
	if wtID == "" || rawLink == "" || (active == nil && a.ConnectMachine == nil) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
		defer cancel()
		pathPart, line, col := orcarpc.SplitTerminalFileLocation(rawLink)
		var res *orcarpc.ResolvedTerminalPath
		cl, err := a.botClientFor(ctx, machineID)
		if err == nil {
			res, err = cl.FilesResolveTerminalPath(ctx, wtID, terminalHandle, pathPart)
			if err != nil && !isRPCError(err) && ctx.Err() == nil && !a.isActiveMachine(machineID) {
				a.dropBotClient(machineID, cl)
			}
		}
		// The active machine's files show in its workspaces, which are gone once it changes.
		left := func() bool { return cl != nil && cl == active && a.Client() != cl }
		switch {
		case left():
			return
		case err != nil:
			a.notify(ui.Toast{Type: uikit.ToastError, Title: "Couldn't check " + pathPart, Description: chatReason(err)})
			return
		case !res.Exists:
			a.notify(ui.Toast{Type: uikit.ToastError, Title: "File not found", Description: cmp.Or(res.AbsolutePath, pathPart)})
			return
		}
		f := linkedFile{cl: cl, here: a.isLocalWorktree(cl, wtID), HostFile: orcarpc.HostFile{
			WorktreeID: wtID, RelativePath: res.RelativePath, AbsolutePath: res.AbsolutePath,
		}}
		if res.Worktree != "" {
			f.WorktreeID = strings.TrimPrefix(res.Worktree, "id:")
		}
		if res.IsDirectory {
			a.postUI(func() {
				if !left() {
					a.openLinkedFolder(f)
				}
			})
			return
		}
		if t := res.OpenTarget; f.RelativePath == "" && t != nil && t.Kind == "absolute-file" && t.GrantID != "" {
			// Files outside every workspace come back with a read-only grant.
			f.WorktreeID, f.AbsolutePath, f.GrantID = wtID, t.AbsolutePath, t.GrantID
		} else if f.RelativePath == "" {
			f.RelativePath = pathPart
		}
		a.postUI(func() {
			if !left() {
				a.openLinkedFile(machineID, f, line-1, max(col-1, 0))
			}
		})
	}()
}

func (a *App) openLinkedFolder(f linkedFile) {
	wt := a.Store.Snapshot().WorktreeByID[f.WorktreeID]
	switch {
	case a.Client() == f.cl && a.currentSection() == apprail.SectionWorkspaces &&
		(f.RelativePath != "" || (wt.Path != "" && wt.Path == f.AbsolutePath)) && a.Explorer.RevealDirectory(f.WorktreeID, f.RelativePath):
		a.selectRightPanel(RightTabFiles, f.WorktreeID)
		a.InvalidateViews()
	case f.here && filepath.IsAbs(f.AbsolutePath):
		// Reveal rather than launch: a directory may be an app bundle.
		mygo.Shell.ShowItemInFolder(f.AbsolutePath)
	default:
		a.notify(ui.Toast{Type: uikit.ToastError, Title: "This computer can't open the folder", Description: f.AbsolutePath})
	}
}

// openLinkedFile shows a file beside the bot's chat its link was in, else in the workspace of the
// active machine. What neither can show is opened by the system, or downloaded first.
func (a *App) openLinkedFile(machineID string, f linkedFile, line, col int) {
	if b := a.shownBot(machineID); b != nil {
		file := f.AbsolutePath
		if file == "" || (f.GrantID == "" && f.WorktreeID == b.WorkspaceID) {
			file = f.RelativePath
		}
		a.openBotFileOr(*b, file, line, col, func() { a.openWithSystem(f) })
		return
	}
	go func() {
		switch {
		case a.Client() != f.cl:
			a.openWithSystem(f)
		case f.GrantID != "":
			a.openOutsideFile(f, max(line, 0), col)
		case f.here:
			a.openFileAsyncOn(f.cl, f.WorktreeID, f.RelativePath, max(line, 0), col)
		default:
			if doc := a.loadWorkspaceDoc(f.cl, f.WorktreeID, f.RelativePath); unviewable(doc) {
				a.openWithSystem(f)
			} else {
				a.showFileTab(f.cl, doc, max(line, 0), col)
			}
		}
	}()
}

// shownBot is the bot of a machine whose own page is open, nil when another page is.
func (a *App) shownBot(machineID string) *bots.Bot {
	s := a.Bots
	if a.currentSection() != apprail.SectionBots || s.GroupID != "" || s.Page != "" {
		return nil
	}
	if b := a.botByID(s.SelectedID); b != nil && b.MachineID == machineID && b.WorkspaceID != "" {
		return b
	}
	return nil
}

// unviewable reports whether the editor has nothing to show of a file but that it is binary or large.
func unviewable(doc *editorpane.DocState) bool {
	return doc.Image == nil && (doc.IsBinary || strings.Contains(doc.LoadError, "binary_file") || strings.Contains(doc.LoadError, "file_too_large"))
}

// openWithSystem opens a file the app does not show. The system opens only this computer's files,
// so that of another machine is downloaded.
func (a *App) openWithSystem(f linkedFile) {
	if !f.here {
		go a.downloadLinkedFile(f)
		return
	}
	if err := openLocalFileOutsideWorkspace(f.AbsolutePath, mygo.Shell.OpenPath, mygo.Shell.ShowItemInFolder); err != nil {
		a.notify(ui.Toast{Type: uikit.ToastError, Title: "Couldn't open " + filepath.Base(f.AbsolutePath), Description: err.Error()})
	}
}

// downloadLinkedFile saves a copy of a file where the owner picks. It never opens the copy by itself.
func (a *App) downloadLinkedFile(f linkedFile) {
	if a.PickSavePath == nil {
		return
	}
	name := downloadName(cmp.Or(f.AbsolutePath, f.RelativePath))
	to, err := a.PickSavePath(name)
	if err == nil && to == "" {
		return
	}
	id := "download " + to
	if err == nil {
		name = filepath.Base(to)
		a.notify(ui.Toast{ID: id, Type: uikit.ToastLoading, Title: "Downloading " + name + "…", Timeout: -1})
		err = saveFile(to, func(w io.Writer) error { return f.cl.FilesDownload(context.Background(), f.HostFile, w) })
	}
	if err != nil {
		reason := chatReason(err)
		var refused *orcarpc.RPCError
		if errors.As(err, &refused) && refused.Code == "method_not_found" {
			reason = "Update GOrca or Orca on that computer, then try again."
		}
		a.notify(ui.Toast{ID: id, Type: uikit.ToastError, Title: "Failed to download " + name, Description: reason})
		return
	}
	done := ui.Toast{ID: id, Type: uikit.ToastSuccess, Title: "Downloaded " + name, Timeout: 10 * time.Second}
	// As for a link to a local file: only what a viewer opens is opened, never what could run.
	if isViewOnlyFile(to) {
		done.Action, done.OnAction = "Open", func() {
			if err := mygo.Shell.OpenPath(to); err != nil {
				a.notify(ui.Toast{Type: uikit.ToastError, Title: "Couldn't open " + name, Description: err.Error()})
			}
		}
	} else {
		done.Action, done.OnAction = "Show in Folder", func() { mygo.Shell.ShowItemInFolder(to) }
	}
	a.notify(done)
}

// downloadName is the name to save a file of another machine under, which may allow characters
// this one does not.
func downloadName(hostPath string) string {
	name := hostPath[strings.LastIndexAny(hostPath, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		return r
	}, name)
	if name = strings.TrimRight(name, ". "); name == "" {
		return "download"
	}
	return name
}

// saveFile has write fill the file at path, which is replaced only once all of it is there.
func saveFile(path string, write func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".gorca-download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = write(tmp)
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
