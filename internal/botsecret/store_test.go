package botsecret

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestEncryptedSecretStoreRoundTripAndTamper(t *testing.T) {
	dir := t.TempDir()
	if err := SaveSecretJSON(dir, "bot1", map[string]string{"token": "xoxe-secret-value"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "bot1.sealed"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("xoxe-secret-value")) {
		t.Fatal("secret stored in plaintext")
	}
	if info, _ := os.Stat(filepath.Join(dir, "bot1.sealed")); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
	var got map[string]string
	ok, err := LoadSecretJSON(dir, "bot1", &got)
	if !ok || err != nil || got["token"] != "xoxe-secret-value" {
		t.Fatalf("load: ok=%v err=%v got=%v", ok, err, got)
	}
	raw[len(raw)-1] ^= 0xff
	if err := os.WriteFile(filepath.Join(dir, "bot1.sealed"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSecretJSON(dir, "bot1", &got); err == nil {
		t.Fatal("tampered secret opened")
	}
	if err := DeleteSecret(dir, "bot1"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := LoadSecretJSON(dir, "bot1", &got); ok {
		t.Fatal("deleted secret still there")
	}
}

func TestSealFileHidesToolHeadersAndReadsLegacyPlaintext(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bot.json")
	if err := SealFile(p, []byte(`{"headers":{"Authorization":"Bearer hidden"}}`)); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if bytes.Contains(raw, []byte("hidden")) {
		t.Fatal("header stored in plaintext")
	}
	got, err := OpenFile(p)
	if err != nil || !bytes.Contains(got, []byte("hidden")) {
		t.Fatalf("open: %v %s", err, got)
	}
	// A plaintext file from an older build still opens.
	legacy := filepath.Join(t.TempDir(), "legacy.json")
	_ = os.WriteFile(legacy, []byte(`{"a":1}`), 0o600)
	if b, err := OpenFile(legacy); err != nil || string(b) != `{"a":1}` {
		t.Fatalf("legacy: %v %s", err, b)
	}
}
