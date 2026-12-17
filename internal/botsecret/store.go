package botsecret

// On-disk secret store for connector credentials and MCP headers. Secrets are never written in
// plain text: each profile's secret directory holds one random 32-byte key (0600) and every
// entry is AES-256-GCM sealed with it (0600, atomic write). The key is separate from bots.db and
// outside every bot home, so a bot's agent cannot reach either the ciphertext or the key through
// its workspace. Callers never log the values they pass in.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const keyFileName = ".secret.key"

var storeMu sync.Mutex

func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// loadKey reads the directory's key, creating it on first use.
func loadKey(dir string) ([]byte, error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, keyFileName)
	if b, err := os.ReadFile(p); err == nil {
		if len(b) != 32 {
			return nil, errors.New("secret store key has the wrong length")
		}
		return b, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	if err := writeAtomic(p, key); err != nil {
		return nil, err
	}
	return key, nil
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func safeName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "invalid"
	}
	return name
}

func entryPath(dir, name string) string { return filepath.Join(dir, safeName(name)+".sealed") }

// SaveSecret seals value under name (for example a bot id) inside dir.
func SaveSecret(dir, name string, value []byte) error {
	if dir == "" || strings.TrimSpace(name) == "" {
		return errors.New("secret store needs a directory and a name")
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	key, err := loadKey(dir)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	sealed := gcm.Seal(nonce, nonce, value, []byte(safeName(name)))
	return writeAtomic(entryPath(dir, name), sealed)
}

// LoadSecret opens the value saved under name; errors.Is(err, os.ErrNotExist) when none is saved.
func LoadSecret(dir, name string) ([]byte, error) {
	if dir == "" || strings.TrimSpace(name) == "" {
		return nil, os.ErrNotExist
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	key, err := loadKey(dir)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(entryPath(dir, name))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(data) < gcm.NonceSize() {
		return nil, fmt.Errorf("secret %q is corrupt", name)
	}
	nonce, body := data[:gcm.NonceSize()], data[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, body, []byte(safeName(name)))
	if err != nil {
		return nil, fmt.Errorf("secret %q could not be opened", name)
	}
	return plain, nil
}

// DeleteSecret removes one sealed secret; a missing one is not an error.
func DeleteSecret(dir, name string) error {
	if dir == "" || strings.TrimSpace(name) == "" {
		return nil
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	err := os.Remove(entryPath(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// SaveSecretJSON marshals v and seals it.
func SaveSecretJSON(dir, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return SaveSecret(dir, name, b)
}

// LoadSecretJSON opens the sealed entry and unmarshals it into v; false when none exists.
func LoadSecretJSON(dir, name string, v any) (bool, error) {
	b, err := LoadSecret(dir, name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, fmt.Errorf("secret %q is not valid JSON", name)
	}
	return true, nil
}

// SealHeaders encodes a map of HTTP headers as sealed secret JSON (for web MCP tools).
func SealHeaders(dir, name string, headers map[string]string) error {
	return SaveSecretJSON(dir, name, headers)
}

// OpenHeaders reads sealed HTTP headers.
func OpenHeaders(dir, name string) (map[string]string, bool, error) {
	out := map[string]string{}
	ok, err := LoadSecretJSON(dir, name, &out)
	return out, ok, err
}

// SealFile seals plaintext into the existing file path (0600, atomic), using the directory's key.
// An existing plaintext file at path is accepted and replaced with ciphertext.
func SealFile(path string, plaintext []byte) error {
	dir := filepath.Dir(path)
	if err := privateDir(dir); err != nil {
		return err
	}
	loadPath := filepath.Join(dir, keyFileName)
	key, err := loadKey(dir)
	if err != nil {
		return err
	}
	_ = loadPath
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	sealed := gcm.Seal(nonce, nonce, plaintext, nil)
	return writeAtomic(path, sealed)
}

// OpenFile opens a file sealed with SealFile. Plain-text JSON written by an older build is returned
// unchanged so existing bots keep their credentials.
func OpenFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	keyPath := filepath.Join(dir, keyFileName)
	if _, kerr := os.Stat(keyPath); kerr != nil {
		return data, nil // legacy plaintext file
	}
	key, err := os.ReadFile(keyPath)
	if err != nil {
		return data, nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(data) < gcm.NonceSize() {
		return data, nil // legacy plaintext
	}
	plain, oerr := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
	if oerr != nil {
		return data, nil
	}
	return plain, nil
}
