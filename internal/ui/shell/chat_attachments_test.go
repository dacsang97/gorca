package shell

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/chatpane"
)

func pickedFile(t *testing.T, path string) chatpane.PendingAttachment {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return chatpane.PendingAttachment{Name: filepath.Base(path), Path: path, Picked: true, Size: st.Size(), ModTime: st.ModTime(), Info: st, State: &chatpane.AttachmentState{}}
}

// A file of exactly 50 MiB goes, one byte more does not; a picked file replaced, changed or
// removed since it was chosen must be chosen again; a folder is refused.
func TestReadChatAttachmentBoundsAndIdentity(t *testing.T) {
	dir := t.TempDir()
	exact := filepath.Join(dir, "exact.bin")
	if err := os.WriteFile(exact, make([]byte, maxAttachmentBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := readChatAttachment(pickedFile(t, exact)); err != nil || len(data) != maxAttachmentBytes {
		t.Fatalf("50 MiB: %d %v", len(data), err)
	}
	over := filepath.Join(dir, "over.bin")
	if err := os.WriteFile(over, make([]byte, maxAttachmentBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readChatAttachment(pickedFile(t, over)); !errors.Is(err, errAttachmentTooLarge) {
		t.Fatalf("50 MiB + 1: %v", err)
	}
	if _, err := readChatAttachment(chatpane.PendingAttachment{Name: "p.png", Data: make([]byte, maxAttachmentBytes+1)}); !errors.Is(err, errAttachmentTooLarge) {
		t.Fatalf("pasted over the limit: %v", err)
	}

	note := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(note, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	att := pickedFile(t, note)
	if err := os.WriteFile(note, []byte("one two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readChatAttachment(att); !errors.Is(err, errAttachmentChanged) {
		t.Fatalf("grown file: %v", err)
	}

	if runtime.GOOS != "windows" {
		a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
		link := filepath.Join(dir, "link.txt")
		_ = os.WriteFile(a, []byte("same"), 0o600)
		_ = os.WriteFile(b, []byte("same"), 0o600)
		mod := time.Now().Add(-time.Hour)
		_ = os.Chtimes(a, mod, mod)
		_ = os.Chtimes(b, mod, mod)
		if err := os.Symlink(a, link); err != nil {
			t.Fatal(err)
		}
		att := pickedFile(t, link)
		_ = os.Remove(link)
		if err := os.Symlink(b, link); err != nil {
			t.Fatal(err)
		}
		if _, err := readChatAttachment(att); !errors.Is(err, errAttachmentChanged) {
			t.Fatalf("link pointed at another file: %v", err)
		}
	}

	gone := pickedFile(t, note)
	_ = os.Remove(note)
	if _, err := readChatAttachment(gone); !errors.Is(err, errAttachmentChanged) {
		t.Fatalf("removed file: %v", err)
	}
	if _, err := readChatAttachment(chatpane.PendingAttachment{Name: "d", Path: dir}); !errors.Is(err, errAttachmentFolder) {
		t.Fatalf("folder: %v", err)
	}
}

// When the second file fails after the first uploaded, the retry uploads only the second; a
// first file whose content changed uploads again, and another chat never reuses an upload.
func TestUploadChatAttachmentsReusesFinishedUploads(t *testing.T) {
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one.txt"), filepath.Join(dir, "two.txt")
	_ = os.WriteFile(one, []byte("first"), 0o600)
	_ = os.WriteFile(two, []byte("second"), 0o600)
	atts := []chatpane.PendingAttachment{
		{Name: "one.txt", Path: one, State: &chatpane.AttachmentState{}},
		{Name: "two.txt", Path: two, State: &chatpane.AttachmentState{}},
	}
	var sent []string
	fail := "two.txt"
	upload := func(att chatpane.PendingAttachment, _ []byte) (string, error) {
		if att.Name == fail {
			return "", errors.New("connection reset")
		}
		sent = append(sent, att.Name)
		return "/host/" + att.Name + "-" + string(rune('0'+len(sent))), nil
	}
	if _, err := uploadChatAttachments("machine:", "s1", atts, upload); err == nil {
		t.Fatal("the failed upload was not reported")
	}
	if atts[1].State.Error() != "upload failed" || atts[0].State.Error() != "" {
		t.Fatalf("chip errors: %q %q", atts[0].State.Error(), atts[1].State.Error())
	}
	fail = ""
	paths, err := uploadChatAttachments("machine:", "s1", atts, upload)
	if err != nil || len(paths) != 2 || len(sent) != 2 || sent[1] != "two.txt" || atts[1].State.Error() != "" {
		t.Fatalf("retry: %v %v sent=%v", paths, err, sent)
	}
	_ = os.WriteFile(one, []byte("first, edited"), 0o600)
	if _, err := uploadChatAttachments("machine:", "s1", atts, upload); err != nil || len(sent) != 3 || sent[2] != "one.txt" {
		t.Fatalf("changed content was not uploaded again: %v %v", sent, err)
	}
	if _, err := uploadChatAttachments("machine:", "s2", atts, upload); err != nil || len(sent) != 5 {
		t.Fatalf("another chat reused uploads: %v %v", sent, err)
	}
}
