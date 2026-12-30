package shell

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
)

func (a *App) pickItemFiles(b bots.Bot, finish func([]bots.ItemAttachment)) {
	if a.BrowseFiles == nil {
		a.PostToast("File picker unavailable")
		return
	}
	go func() {
		paths, err := a.BrowseFiles()
		if err != nil {
			a.PostToast("Could not open the file picker: " + err.Error())
			return
		}
		if len(paths) == 0 {
			return
		}
		files := make([]bots.ItemAttachment, 0, len(paths))
		for _, path := range paths {
			st, err := os.Stat(path)
			if err != nil {
				a.PostToast(err.Error())
				return
			}
			if !st.Mode().IsRegular() || st.Size() > maxAttachmentBytes {
				a.PostToast("Choose a regular file up to 50 MB: " + filepath.Base(path))
				return
			}
			files = append(files, bots.ItemAttachment{Path: path, Name: filepath.Base(path), Info: st, Size: st.Size(), ModTime: st.ModTime()})
		}
		a.postUI(func() {
			if current := a.botByID(b.ID); current != nil && current.MachineID == b.MachineID && current.ChatSessionID == b.ChatSessionID {
				finish(files)
				a.InvalidateViews()
			}
		})
	}()
}

func (a *App) sendItemFiles(b bots.Bot, it bots.Item, key, text string, files []bots.ItemAttachment) {
	s := a.Bots
	draft := s.Drafts[key]
	sent := slices.Clone(files)
	a.sendItemReply(b, it, key, bots.ItemReply{Text: text, Files: sent}, func() {
		if s.Drafts[key] == draft {
			delete(s.Drafts, key)
		}
		s.ClearItemFiles(key, sent)
	})
}

func (a *App) sendItemReply(b bots.Bot, it bots.Item, key string, reply bots.ItemReply, done func()) {
	s := a.Bots
	if s.Busy[key] {
		return
	}
	if it.BotID != "" && it.BotID != b.ID {
		owner := a.botByID(it.BotID)
		if owner == nil || owner.MachineID != b.MachineID {
			a.PostToast("Item owner unavailable")
			return
		}
		b = *owner
	}
	s.Busy[key] = true
	s.ActionError = ""
	go func() {
		out, err := a.postItemReply(b, it, reply)
		a.finishBotAction(b.MachineID, "Sending item reply", b.ID, key, out, err, func(out map[string]any) {
			a.itemChanged(out)
			done()
		}, nil)
	}()
}

// Bind uploads and the one non-idempotent comment to the same client, even if the active machine changes.
func (a *App) postItemReply(b bots.Bot, it bots.Item, reply bots.ItemReply) (map[string]any, error) {
	files := reply.Files
	ctx, cancel := context.WithTimeout(context.Background(), chatRequestTimeout)
	defer cancel()
	cl, err := a.botClientFor(ctx, b.MachineID)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(files))
	for _, file := range files {
		data, err := readChatAttachment(chatpane.PendingAttachment{Path: file.Path, Data: file.Data, Picked: file.Path != "", Size: file.Size, ModTime: file.ModTime, Info: file.Info})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file.Name, err)
		}
		path, err := cl.AgentSessionUploadAttachment(ctx, b.ChatSessionID, file.Name, file.MimeType, data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file.Name, err)
		}
		paths = append(paths, path)
	}
	method := "bots.items.owner.comment"
	params := map[string]any{"botId": b.ID, "item": it.Number, "text": reply.Text}
	if len(paths) > 0 {
		method = "bots.items.owner.commentWithAttachments"
		params["images"], params["requireImages"] = paths, true
	}
	if reply.Plain {
		params["plain"] = true
	}
	if len(reply.Answers) > 0 {
		params["answers"], params["questionEvent"] = reply.Answers, it.QuestionEvent
	}
	if it.Version > 0 {
		params["expectedVersion"] = it.Version
	}
	var out map[string]any
	err = a.callBotRPC(ctx, cl, method, params, &out)
	return out, err
}
