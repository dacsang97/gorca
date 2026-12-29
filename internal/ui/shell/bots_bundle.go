package shell

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/botbundle"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// showNewBot opens a bot just made.
func (a *App) showNewBot(id string) {
	s := a.Bots
	s.Page, s.GroupID, s.Editing, s.ChatID, s.Search = "", "", "", "", ""
	s.SelectedID, s.Tab = id, bots.TabChat
	a.botsMeta.focusNewBot = id
	s.Folded = false
	a.SetActiveSection(apprail.SectionBots)
}

// exportBot shows what a bot's export holds, once its computer has gathered it.
func (a *App) exportBot(b bots.Bot) {
	d := &bots.BundleDraft{Bot: b}
	a.Bots.Bundle = d
	go func() {
		var opened *bots.OpenBundle
		zip, err := a.fetchBotExport(b, func() bool { return a.bundleShows(d) })
		if err == nil {
			opened, err = bots.ReadBundle(zip)
		}
		a.changeBots(func() {
			if err != nil {
				d.Problem = bundleReason(err)
			} else {
				d.Opened(opened)
			}
		})
	}()
}

var errExportClosed = errors.New("the export dialog was closed")

// fetchBotExport reads a bot's zip from its computer in pieces, for as long as wanted holds.
func (a *App) fetchBotExport(b bots.Bot, wanted func() bool) ([]byte, error) {
	var start struct {
		ExportID string `json:"exportId"`
		Size     int    `json:"size"`
	}
	if err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.export.start", map[string]any{"botId": b.ID}, &start); err != nil {
		return nil, err
	}
	if start.Size <= 0 || start.Size > botbundle.MaxZipBytes {
		return nil, botbundle.ErrTooLarge
	}
	zip := make([]byte, 0, start.Size)
	for len(zip) < start.Size {
		if !wanted() {
			return nil, errExportClosed
		}
		var piece struct {
			Data []byte `json:"data"`
		}
		if err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.export.read", map[string]any{"exportId": start.ExportID, "offset": len(zip)}, &piece); err != nil {
			return nil, err
		}
		if len(piece.Data) == 0 || len(zip)+len(piece.Data) > start.Size {
			return nil, errors.New("The export did not arrive whole. Try again.")
		}
		zip = append(zip, piece.Data...)
	}
	return zip, nil
}

// bundleShows reports from another goroutine whether d is still the dialog that shows.
func (a *App) bundleShows(d *bots.BundleDraft) bool {
	return askUI(a, func() bool { return a.Bots.Bundle == d })
}

// askUI reads the model from another goroutine.
func askUI[T any](a *App, get func() T) T {
	got := make(chan T, 1)
	a.postUI(func() { got <- get() })
	return <-got
}

// changeBots edits the Bots area's model from another goroutine.
func (a *App) changeBots(change func()) {
	a.postUI(func() {
		change()
		a.touchBots()
		a.InvalidateViews()
	})
}

func (a *App) saveBotExport(d *bots.BundleDraft) {
	// The dialog stays open behind the picker, but what is saved is what it showed when asked.
	bundle := askUI(a, d.Chosen)
	saved, err := a.saveBotZip(botbundle.FileName(bundle.Bot.Name), "Exported "+bundle.Bot.Name, func() ([]byte, error) { return botbundle.Write(bundle) })
	a.changeBots(func() {
		d.Working, d.Problem = false, bundleReason(err)
		if saved && a.Bots.Bundle == d {
			a.Bots.Bundle = nil
		}
	})
}

// saveBotZip asks where a zip goes and saves it there; false without an error when the owner cancels.
func (a *App) saveBotZip(name, done string, pack func() ([]byte, error)) (bool, error) {
	if a.PickSavePath == nil {
		return false, errors.New("This computer has no file picker.")
	}
	to, err := a.PickSavePath(name)
	if err != nil || to == "" {
		return false, err
	}
	zip, err := pack()
	if err != nil {
		return false, err
	}
	if err := saveFile(to, func(w io.Writer) error { _, wErr := w.Write(zip); return wErr }); err != nil {
		return false, err
	}
	a.notify(ui.Toast{
		Type: uikit.ToastSuccess, Title: done, Description: filepath.Base(to), Timeout: 10 * time.Second,
		Action: "Show in Folder", OnAction: func() { mygo.Shell.ShowItemInFolder(to) },
	})
	return true, nil
}

// openBotBundle asks for exported bots and shows them before anything is made of them: one in its
// own dialog, several in a list.
func (a *App) openBotBundle(machineID string) {
	if a.PickBotFiles == nil {
		return
	}
	from, err := a.PickBotFiles()
	if err != nil {
		a.notify(ui.Toast{Type: uikit.ToastError, Title: "Couldn't open the file", Description: bundleReason(err)})
		return
	}
	if len(from) == 0 {
		return
	}
	batch := bots.ReadImport(from, readBotFile)
	a.changeBots(func() {
		where := "This computer"
		if machineID != "" {
			where = a.botMachineName(machineID)
		}
		if a.Bots.Bundle != nil || a.Bots.Batch != nil {
			return // another dialog opened meanwhile
		}
		batch.To(machineID, where)
		switch one, problem := batch.Only(); {
		case one != nil:
			a.Bots.Bundle = one
		case problem != "":
			a.notify(ui.Toast{Type: uikit.ToastError, Title: "Couldn't open " + filepath.Base(from[0]), Description: problem})
		default:
			a.Bots.Batch = batch
		}
	})
}

func readBotFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, botbundle.ErrNotBundle
	}
	return botbundle.ReadAll(f)
}

func (a *App) importBot(d *bots.BundleDraft) {
	made, notes, err := a.sendBotBundle(d.Machine, askUI(a, d.Chosen))
	if err != nil {
		a.changeBots(func() { d.Working, d.Problem = false, importReason(err) })
		return
	}
	a.changeBots(func() {
		d.Working = false
		if a.Bots.Bundle == d {
			a.Bots.Bundle = nil
		}
		a.showNewBot(made.ID)
	})
	a.notify(ui.Toast{Type: uikit.ToastSuccess, Title: "Imported " + made.Name, Description: strings.Join(notes, "\n"), Timeout: 15 * time.Second})
	a.refreshBots(false, made.ID)
}

// sendBotBundle has a computer make a bot, sending its zip in pieces.
func (a *App) sendBotBundle(machineID string, b botbundle.Bundle) (made bots.Bot, notes []string, err error) {
	zip, err := botbundle.Write(b)
	if err != nil {
		return made, nil, err
	}
	params := map[string]any{"size": len(zip)}
	for at := 0; at < len(zip); {
		end := min(at+botbundle.ChunkBytes, len(zip))
		params["offset"], params["data"] = at, base64.StdEncoding.EncodeToString(zip[at:end])
		timeout := botsCallTimeout
		if end == len(zip) {
			timeout = botsConfirmTimeout // the last piece makes the bot
		}
		var out map[string]any
		if err := a.botsCallFor(machineID, timeout, "bots.import.bundle", params, &out); err != nil {
			return made, nil, err
		}
		params["uploadId"], at = out["uploadId"], end
		if out["bot"] != nil {
			bots.DecodeInto(out["bot"], &made)
			bots.DecodeInto(out["notes"], &notes)
		}
	}
	if made.ID == "" {
		return made, nil, errors.New("The computer did not answer with the new bot. Check your bots before trying again.")
	}
	return made, notes, nil
}

// importReason is why a bot was not made, as far as this computer knows.
func importReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "That computer took too long to answer. Check your bots before you try again."
	}
	return bundleReason(err)
}

// bundleReason is an error in the owner's words, "" for none.
func bundleReason(err error) string {
	var refused *orcarpc.RPCError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &refused) && refused.Code == "method_not_found":
		return "Update GOrca on that computer, then try again."
	case errors.As(err, &refused):
		return refused.Message
	case errors.Is(err, context.DeadlineExceeded):
		return "That computer took too long to answer. Try again."
	}
	return err.Error()
}
