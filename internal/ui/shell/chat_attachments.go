package shell

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/dacsang97/gorca/internal/ui/chatpane"
)

// maxAttachmentBytes is the most one upload may carry: the host's own limit for a chat
// attachment (agentSession.uploadAttachment).
const maxAttachmentBytes = 50 << 20

var (
	errAttachmentTooLarge = errors.New("larger than 50 MB")
	errAttachmentChanged  = errors.New("changed since you chose it; choose it again")
	errAttachmentFolder   = errors.New("is a folder")
)

// pickChatFiles opens the system's file picker for a chat's next message. What is chosen joins
// that chat's draft, on the UI thread, while the chat is still open on the same host; a
// cancelled picker leaves the draft as it was.
func (a *App) pickChatFiles(chat func() *chatpane.SessionState) {
	if a.BrowseFiles == nil {
		return
	}
	cl := a.Client()
	go func() {
		paths, err := a.BrowseFiles()
		if err != nil {
			a.PostToast("Could not open the file picker: " + err.Error())
			return
		}
		if len(paths) == 0 {
			return
		}
		files := make([]chatpane.PendingAttachment, 0, len(paths))
		for _, p := range paths {
			att := chatpane.PendingAttachment{Name: filepath.Base(p), Path: p}
			if st, err := os.Stat(p); err == nil {
				att.Size, att.ModTime, att.Info = st.Size(), st.ModTime(), st
			}
			files = append(files, att)
		}
		a.postUI(func() {
			sess := chat()
			if sess == nil || a.Client() != cl {
				return
			}
			sess.AttachPicked(files)
			a.InvalidateViews()
		})
	}()
}

// readChatPicture reads a picture a message carries from the machine its chat is on.
func (a *App) readChatPicture(machineID, path string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), chatRequestTimeout)
	defer cancel()
	cl, err := a.botClientFor(ctx, machineID)
	if err != nil {
		return nil, err
	}
	return cl.AgentSessionReadAttachment(ctx, path)
}

// readChatAttachment is the content of one attachment, at most maxAttachmentBytes. A file chosen
// in the picker must still be the file chosen: the same file, size and modification time.
func readChatAttachment(att chatpane.PendingAttachment) ([]byte, error) {
	if att.Path == "" {
		if len(att.Data) > maxAttachmentBytes {
			return nil, errAttachmentTooLarge
		}
		return att.Data, nil
	}
	f, err := os.Open(att.Path)
	if err != nil {
		if att.Picked {
			return nil, errAttachmentChanged
		}
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, errAttachmentFolder
	}
	if att.Picked && att.Info != nil &&
		(!os.SameFile(att.Info, st) || st.Size() != att.Size || !st.ModTime().Equal(att.ModTime)) {
		return nil, errAttachmentChanged
	}
	if st.Size() > maxAttachmentBytes {
		return nil, errAttachmentTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAttachmentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxAttachmentBytes {
		return nil, errAttachmentTooLarge
	}
	// A file that grew or shrank while read is not the one checked.
	if int64(len(data)) != st.Size() && st.Mode().IsRegular() {
		return nil, errAttachmentChanged
	}
	return data, nil
}

// uploadChatAttachments uploads a message's files in order and returns their host paths. A file
// whose content this chat on this host already took reuses that upload, so a retry after a
// failure further on sends only what did not go. A failure marks its chip and stops.
func uploadChatAttachments(host, sessionID string, attachments []chatpane.PendingAttachment, upload func(att chatpane.PendingAttachment, data []byte) (string, error)) ([]string, error) {
	paths := make([]string, 0, len(attachments))
	for _, att := range attachments {
		data, err := readChatAttachment(att)
		if err != nil {
			att.State.SetError(err.Error())
			return nil, fmt.Errorf("%s: %w", att.Name, err)
		}
		sum := sha256.Sum256(data)
		key := hex.EncodeToString(sum[:])
		if path, ok := att.State.Uploaded(host, sessionID, key); ok {
			paths = append(paths, path)
			continue
		}
		path, err := upload(att, data)
		if err != nil {
			att.State.SetError("upload failed")
			return nil, fmt.Errorf("%s: %w", att.Name, err)
		}
		att.State.SetUploaded(host, sessionID, key, path)
		paths = append(paths, path)
	}
	return paths, nil
}

// chatHostKey names the machine the open chats are on, for upload reuse.
func (a *App) chatHostKey() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return "machine:" + a.activeMachineID
}

// localMachineName is this computer's name, as its runtime reports it (else as the sidebar
// names it); never a paired machine's name.
func (a *App) localMachineName() string {
	if name := a.botsMeta.machineName.Load(); name != nil {
		return *name
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if m, ok := a.machineCatalogs[""]; ok && m.Name != "" {
		return m.Name
	}
	return "This computer"
}
