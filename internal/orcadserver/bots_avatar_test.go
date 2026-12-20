package orcadserver

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 7), G: uint8(y * 5), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBotsMascotLookPersistsAndRequiresOwner(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	bot := e.mustCall(t, "bots.create", map[string]any{
		"name": "Pico", "avatar": "mascot:A1", "avatarColor": "#b5e3d8", "avatarOutfit": "detective",
	})["bot"].(map[string]any)
	id := bot["id"].(string)
	if bot["avatar"] != "mascot:A1" || bot["avatarColor"] != "#b5e3d8" || bot["avatarOutfit"] != "detective" {
		t.Fatalf("created mascot look not persisted: %v", bot)
	}
	e.wantErr(t, "bots.update", map[string]any{
		"botId": id, "callerInAgentSession": true, "updates": map[string]any{"avatarOutfit": "party"},
	}, "forbidden")
	e.wantErr(t, "bots.avatar.upload", map[string]any{"botId": id, "callerInAgentSession": true}, "forbidden")
	bot = e.mustCall(t, "bots.update", map[string]any{
		"botId": id, "updates": map[string]any{"avatar": "mascot:B1", "avatarColor": nil, "avatarOutfit": "reviewer"},
	})["bot"].(map[string]any)
	if bot["avatar"] != "mascot:B1" || bot["avatarColor"] != nil || bot["avatarOutfit"] != "reviewer" || bot["avatarRevision"] != float64(1) {
		t.Fatalf("updated mascot look not persisted: %v", bot)
	}
}

func TestBotsAvatarUploadAndRead(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Pico"})["bot"].(map[string]any)
	id := bot["id"].(string)
	root, _ := e.srv.botsRoot()
	home := filepath.Join(root, bot["folder"].(string))

	// Nothing uploaded yet.
	got := e.mustCall(t, "bots.avatar.read", map[string]any{"botId": id})
	if got["png"] != nil {
		t.Fatalf("fresh bot avatar = %v", got["png"])
	}

	// Refusals: missing picture, bad magic, oversize, wrong bot.
	e.wantErr(t, "bots.avatar.upload", map[string]any{"botId": id}, "invalid_argument")
	e.wantErr(t, "bots.avatar.upload", map[string]any{"botId": id, "png": base64.StdEncoding.EncodeToString([]byte("not an image"))}, "invalid_argument")
	big := make([]byte, botAvatarMaxBytes+16)
	copy(big, testPNG(t, 4, 4))
	e.wantErr(t, "bots.avatar.upload", map[string]any{"botId": id, "png": base64.StdEncoding.EncodeToString(big)}, "invalid_argument")
	e.wantErr(t, "bots.avatar.upload", map[string]any{"botId": "nope", "png": base64.StdEncoding.EncodeToString(testPNG(t, 16, 16))}, "not_found")
	e.wantErr(t, "bots.avatar.upload", map[string]any{"botId": id, "png": "%%%"}, "invalid_argument")

	// A non-square upload is cropped and scaled to the 512 px PNG Orca expects.
	res := e.mustCall(t, "bots.avatar.upload", map[string]any{"botId": id, "png": base64.StdEncoding.EncodeToString(testPNG(t, 100, 60))})
	updated := res["bot"].(map[string]any)
	av, _ := updated["avatar"].(string)
	if !strings.HasPrefix(av, "upload:") {
		t.Fatalf("avatar label = %q", av)
	}
	if updated["avatarRevision"] != float64(1) {
		t.Fatalf("avatarRevision = %v", updated["avatarRevision"])
	}
	file, err := os.ReadFile(filepath.Join(home, "avatar.png"))
	if err != nil {
		t.Fatal(err)
	}
	if len(file) > botAvatarMaxBytes {
		t.Fatalf("stored avatar %d bytes > 2 MB", len(file))
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(file))
	if err != nil || cfg.Width != botAvatarSize || cfg.Height != botAvatarSize {
		t.Fatalf("stored avatar is %dx%d (%v), want %d square", cfg.Width, cfg.Height, err, botAvatarSize)
	}
	read := e.mustCall(t, "bots.avatar.read", map[string]any{"botId": id})
	if read["png"] != base64.StdEncoding.EncodeToString(file) {
		t.Fatal("read did not return the stored PNG")
	}
	if read["avatar"] != av {
		t.Fatalf("read avatar label = %v, want %v", read["avatar"], av)
	}

	// Revision guard: stale expected revision refuses, current one passes.
	e.wantErr(t, "bots.avatar.upload", map[string]any{
		"botId": id, "png": base64.StdEncoding.EncodeToString(testPNG(t, 32, 32)), "expectedAvatarRevision": 0,
	}, "bot_avatar_changed")

	// JPEG upload is accepted and re-encoded as PNG.
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 40, 40)), &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	res = e.mustCall(t, "bots.avatar.upload", map[string]any{
		"botId": id, "png": base64.StdEncoding.EncodeToString(jpg.Bytes()), "expectedAvatarRevision": 1,
	})
	if res["bot"].(map[string]any)["avatarRevision"] != float64(2) {
		t.Fatalf("revision after JPEG = %v", res["bot"].(map[string]any)["avatarRevision"])
	}
	if file, _ := os.ReadFile(filepath.Join(home, "avatar.png")); botAvatarFormat(file) != "png" {
		t.Fatal("JPEG upload was not stored as PNG")
	}
	rev := e.mustCall(t, "bots.avatar.read", map[string]any{"botId": id, "catalogRevision": 2})
	if rev["revision"] != float64(2) {
		t.Fatalf("catalogRevision read = %v", rev)
	}
	// The record and bot.json both carry the upload label.
	list := e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any)
	if list["avatar"] != res["bot"].(map[string]any)["avatar"] {
		t.Fatalf("list avatar = %v", list["avatar"])
	}
	meta, _ := os.ReadFile(filepath.Join(home, "bot.json"))
	if !strings.Contains(string(meta), res["bot"].(map[string]any)["avatar"].(string)) {
		t.Fatalf("bot.json missing avatar label: %s", meta)
	}
	// Traversal-shaped bot ids are just unknown bots.
	e.wantErr(t, "bots.avatar.read", map[string]any{"botId": "../other"}, "not_found")
}

func TestBotsAvatarWritesNeedBotsOn(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOff}, nil)
	e.wantErr(t, "bots.avatar.upload", map[string]any{"botId": "b", "png": base64.StdEncoding.EncodeToString(testPNG(t, 8, 8))}, "bots_disabled")
}
