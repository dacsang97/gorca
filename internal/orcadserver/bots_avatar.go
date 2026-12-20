package orcadserver

// Bot pictures: an uploaded image kept as 512×512 avatar.png inside the bot's home (Orca's
// BOT_AVATAR_FILE). Uploads accept PNG, JPEG or WebP up to 2 MB, are center-cropped square and
// re-encoded as PNG; read returns that PNG as base64, or null when the bot has no upload.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // register the WebP decoder with image.Decode
)

const (
	botAvatarFile         = "avatar.png"
	botAvatarSize         = 512
	botAvatarMaxBytes     = 2 * 1024 * 1024
	botAvatarMaxSourceDim = 4096
)

// botAvatarFormat recognises the upload's magic bytes. SVG and anything else are refused.
func botAvatarFormat(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "png"
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "jpeg"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "webp"
	}
	return ""
}

// decodeBotAvatar validates an uploaded image and returns 512×512 PNG bytes.
func decodeBotAvatar(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, botErr("invalid_argument", "Missing picture")
	}
	if len(raw) > botAvatarMaxBytes {
		return nil, botErr("invalid_argument", "Pictures are at most 2 MB")
	}
	if botAvatarFormat(raw) == "" {
		return nil, botErr("invalid_argument", "Pictures must be PNG, JPEG or WebP images")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, botErr("invalid_argument", "The picture could not be read")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > botAvatarMaxSourceDim || cfg.Height > botAvatarMaxSourceDim {
		return nil, botErr("invalid_argument", "The picture must be at most 4096 pixels on each side")
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, botErr("invalid_argument", "The picture could not be read")
	}
	b := img.Bounds()
	side := b.Dx()
	if b.Dy() < side {
		side = b.Dy()
	}
	if side <= 0 {
		return nil, botErr("invalid_argument", "The picture is empty")
	}
	// Center-crop square, then scale to the 512 px PNG bots.avatar.upload stores.
	crop := image.Rect(
		b.Min.X+(b.Dx()-side)/2,
		b.Min.Y+(b.Dy()-side)/2,
		b.Min.X+(b.Dx()-side)/2+side,
		b.Min.Y+(b.Dy()-side)/2+side,
	)
	dst := image.NewNRGBA(image.Rect(0, 0, botAvatarSize, botAvatarSize))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, crop, xdraw.Src, nil)
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, botErr("runtime_error", "The picture could not be saved")
	}
	if out.Len() > botAvatarMaxBytes {
		return nil, botErr("invalid_argument", "Pictures are at most 2 MB")
	}
	return out.Bytes(), nil
}

// botAvatarVersion labels an upload ("upload:<hash>") so a new picture is never served from an
// old cache.
func botAvatarVersion(pngBytes []byte) string {
	sum := sha256.Sum256(pngBytes)
	return "upload:" + hex.EncodeToString(sum[:8])
}

// botAvatarRevision reads a bot record's avatarRevision (absent is 0).
func botAvatarRevision(b botRecord) int {
	switch v := b["avatarRevision"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func (s *runtimeServer) botsAvatarUpload(raw json.RawMessage) (any, error) {
	var p struct {
		BotID                  string `json:"botId"`
		ID                     string `json:"id"`
		PNG                    string `json:"png"`
		ExpectedAvatarRevision *int   `json:"expectedAvatarRevision"`
		ExpectedAvatarEpoch    string `json:"expectedAvatarEpoch"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "The picture upload is {botId, png}")
	}
	id := firstNonempty(p.BotID, p.ID)
	if id == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	if strings.TrimSpace(p.PNG) == "" {
		return nil, botErr("invalid_argument", "Missing picture")
	}
	encoded := strings.TrimSpace(p.PNG)
	// Refuse wildly oversized payloads before decoding.
	if len(encoded) > base64.StdEncoding.EncodedLen(botAvatarMaxBytes)+4 {
		return nil, botErr("invalid_argument", "Pictures are at most 2 MB")
	}
	rawBytes, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		rawBytes, err = base64.RawStdEncoding.DecodeString(encoded)
	}
	if err != nil {
		return nil, botErr("invalid_argument", "The picture is not valid base64")
	}
	if len(rawBytes) > botAvatarMaxBytes {
		return nil, botErr("invalid_argument", "Pictures are at most 2 MB")
	}
	// Validate and transcode before taking the bots lock.
	decoded, decErr := decodeBotAvatar(rawBytes)
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	bots, err := s.normalizedBotsLocked(context.Background())
	if err != nil {
		return nil, err
	}
	_, cur := findBot(bots, id)
	if cur == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	if decErr != nil {
		return nil, decErr
	}
	rev := botAvatarRevision(cur)
	if p.ExpectedAvatarRevision != nil && *p.ExpectedAvatarRevision != rev {
		return nil, botErr("bot_avatar_changed", "The bot's picture changed on this computer; reload and try again")
	}
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	home, ok := botHomeFromWorkspace(s.catalog.currentStore().Workspace(), cur, root)
	if !ok {
		return nil, botErr("not_found", "This bot's home folder is missing")
	}
	if err := assertBotOwnsHome(root, home, id); err != nil {
		return nil, err
	}
	if _, err := os.Stat(home); err != nil {
		return nil, botErr("not_found", "This bot's home folder is missing")
	}
	if err := writeHomeFile(root, home, botAvatarFile, decoded, false); err != nil {
		return nil, err
	}
	next := cloneBot(cur)
	next["avatar"] = botAvatarVersion(decoded)
	next["avatarRevision"] = rev + 1
	next["updatedAt"] = nowMillis()
	if err := s.mutateBotDomains(context.Background(), func(d *botDomains) error {
		i, _ := findBot(d.Bots, id)
		if i < 0 {
			return botErr("not_found", "Bot not found")
		}
		d.Bots[i] = next
		return nil
	}); err != nil {
		return nil, err
	}
	// Keep bot.json in step with the record's avatar label.
	if err := writeBotHome(root, home, next, nil); err != nil {
		return nil, err
	}
	return map[string]any{"bot": redactSensitiveRPCValue(next)}, nil
}

func (s *runtimeServer) botsAvatarRead(raw json.RawMessage) (any, error) {
	var p struct {
		BotID           string `json:"botId"`
		ID              string `json:"id"`
		CatalogRevision *int   `json:"catalogRevision"`
		CatalogEpoch    string `json:"catalogEpoch"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "The picture read is {botId}")
	}
	id := firstNonempty(p.BotID, p.ID)
	if id == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	bots, err := s.normalizedBotsLocked(context.Background())
	if err != nil {
		return nil, err
	}
	_, cur := findBot(bots, id)
	if cur == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	rev := botAvatarRevision(cur)
	if p.CatalogRevision != nil {
		return map[string]any{"revision": rev}, nil
	}
	var avatar any
	if v, ok := cur["avatar"].(string); ok && v != "" {
		avatar = v
	}
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	home, ok := botHomeFromWorkspace(s.catalog.currentStore().Workspace(), cur, root)
	if !ok {
		return map[string]any{"png": nil, "avatar": avatar}, nil
	}
	pngBytes, err := readHomeFile(root, home, botAvatarFile, botAvatarMaxBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{"png": nil, "avatar": avatar}, nil
		}
		return nil, err
	}
	if botAvatarFormat(pngBytes) != "png" || len(pngBytes) > botAvatarMaxBytes {
		return map[string]any{"png": nil, "avatar": avatar}, nil
	}
	return map[string]any{
		"png":    base64.StdEncoding.EncodeToString(pngBytes),
		"avatar": avatar,
	}, nil
}
