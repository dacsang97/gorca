package orcadserver

// Terminal tokens: each terminal orcad starts gets ORCA_TERMINAL_TOKEN, an HMAC of its handle under
// a secret only orcad holds (kept in its data folder, so terminals that outlive an orcad restart
// still prove who they are). The CLI sends it with orchestration calls; a terminal handle counts
// as the caller only with its token. ORCA_TERMINAL_HANDLE alone is just a claim.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
)

const terminalTokenEnv = "ORCA_TERMINAL_TOKEN"

func (s *runtimeServer) terminalTokenSecret() []byte {
	s.termTokenMu.Lock()
	defer s.termTokenMu.Unlock()
	if len(s.termTokenKey) > 0 {
		return s.termTokenKey
	}
	if s.root == "" {
		return nil
	}
	path := filepath.Join(s.root, "terminal-token.key")
	if raw, err := os.ReadFile(path); err == nil {
		if key, err := hex.DecodeString(strings.TrimSpace(string(raw))); err == nil && len(key) >= 32 {
			s.termTokenKey = key
			return key
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil
	}
	if err := orcad.WritePrivateFileAtomic(path, []byte(hex.EncodeToString(key))); err != nil {
		return nil
	}
	s.termTokenKey = key
	return key
}

// terminalToken is the token a terminal with this handle is started with ("" without a secret).
func (s *runtimeServer) terminalToken(handle string) string {
	key := s.terminalTokenSecret()
	if len(key) == 0 || handle == "" {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("terminal:" + handle))
	return "tm_" + hex.EncodeToString(mac.Sum(nil))
}

// verifiedTerminal is the caller's terminal handle when its token proves it, else "".
func (s *runtimeServer) verifiedTerminal(handle, token string) string {
	handle, token = strings.TrimSpace(handle), strings.TrimSpace(token)
	if handle == "" || token == "" {
		return ""
	}
	want := s.terminalToken(handle)
	if want == "" || !hmac.Equal([]byte(want), []byte(token)) {
		return ""
	}
	return handle
}
