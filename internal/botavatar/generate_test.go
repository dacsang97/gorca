package botavatar

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestImageEventOwnership(t *testing.T) {
	for _, tc := range []struct {
		agent, stream string
		want          []string
	}{
		{"codex", `{"type":"thread.started","thread_id":"abc-123"}`, []string{"abc-123"}},
		{"codex", `{"type":"thread.started","thread_id":"../other"}`, nil},
		{"antigravity", `{"event":"step_update","conversation_id":"first","step_update":{"subagent_info":{"subagents":[{"conversation_id":"second"}]}},"tool_info":{"conversation_id":"wrong"}}`, []string{"first", "second"}},
	} {
		if got := runIDs(tc.agent, []byte(tc.stream)); !slices.Equal(got, tc.want) {
			t.Fatalf("got %v want %v", got, tc.want)
		}
	}
}

func TestReadOnlyNewRunImage(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "thread-1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 30, 20))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "avatar.png"), b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	data := readImage(root, "thread-1", time.Time{})
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 512 || cfg.Height != 512 {
		t.Fatalf("avatar size %v %v", cfg, err)
	}
	if readImage(root, "thread-1", time.Now().Add(time.Minute)) != nil {
		t.Fatal("accepted stale image")
	}
	if err := os.Symlink(dir, filepath.Join(root, "other")); err == nil && readImage(root, "other", time.Time{}) != nil {
		t.Fatal("followed linked run")
	}
}
