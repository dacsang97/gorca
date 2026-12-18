package orcadserver

// Terminal tokens: each terminal orcad starts gets ORCA_TERMINAL_TOKEN, an HMAC of its handle under
// a secret only orcad holds (kept in its data folder, so terminals that outlive an orcad restart
// still prove who they are). The CLI sends it with orchestration calls; a terminal handle counts
// as the caller only with its token. ORCA_TERMINAL_HANDLE alone is just a claim.

import (
	"context"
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

// verifiedTerminal is the caller's terminal handle when its token proves it and the terminal is
// running now, else "". (A handle is reused only by the same terminal waking up; the env, and so
// the token, is fixed before its process exists, so the incarnation id cannot be part of it.)
func (s *runtimeServer) verifiedTerminal(ctx context.Context, handle, token string) string {
	handle, token = strings.TrimSpace(handle), strings.TrimSpace(token)
	if handle == "" || token == "" {
		return ""
	}
	want := s.terminalToken(handle)
	if want == "" || !hmac.Equal([]byte(want), []byte(token)) {
		return ""
	}
	if !s.terminalIsLive(ctx, handle) {
		return ""
	}
	return handle
}

// terminalIsLive: the terminal is running in the PTY host now. Tests may stand in for it.
func (s *runtimeServer) terminalIsLive(ctx context.Context, handle string) bool {
	if s.terminalLiveForTest != nil {
		return s.terminalLiveForTest(handle)
	}
	if s.terminal == nil {
		return false
	}
	_, rpcErr := s.terminal.lookupLiveRecord(ctx, handle)
	return rpcErr == nil
}
