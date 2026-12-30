package orcadserver

import (
	"context"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

// A receipt, not the bytes: committed attachments stay in the chat store. A
// path seen in another conversation isn't authority to attach it to an item.
type itemUpload struct {
	session, owner string
	size           int64
	expires        time.Time
}

func attachmentOwner(p *paired.Principal) string {
	if p == nil {
		return "local"
	}
	return p.Scope + ":" + p.DeviceID
}

func (m *agentSessionManager) rememberItemUpload(path string, u *attachmentUploadState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if m.itemUploads == nil {
		m.itemUploads = make(map[string]itemUpload)
	}
	for k, r := range m.itemUploads {
		if !now.Before(r.expires) {
			delete(m.itemUploads, k)
		}
	}
	m.itemUploads[path] = itemUpload{u.sessionID, u.owner, int64(u.byteLength), now.Add(10 * time.Minute)}
}

// Reserve the whole batch before writing the event. Restore it only on rollback.
func (s *runtimeServer) claimItemUploads(ctx context.Context, botID string, paths []string) (func(), error) {
	if botID == "" || len(paths) > groupImagesMax {
		return nil, botErr("invalid_argument", "A bot id and at most 20 attachments are required")
	}
	s.botsMu.Lock()
	b, err := s.botForChatLocked(ctx, botID)
	home := botString(b, "chatSessionId")
	s.botsMu.Unlock()
	if err != nil {
		return nil, err
	}
	m := s.agentSessions
	if m == nil || home == "" {
		return nil, botErr("invalid_argument", "Open the bot's home chat before attaching files")
	}
	owner := attachmentOwner(rpcPrincipalOf(ctx))
	claimed := make(map[string]itemUpload, len(paths))
	m.mu.Lock()
	now := time.Now()
	for _, path := range paths {
		r, ok := m.itemUploads[path]
		_, duplicate := claimed[path]
		if !ok || duplicate || r.session != home || r.owner != owner || !now.Before(r.expires) {
			m.mu.Unlock()
			return nil, botErr("invalid_argument", "Upload each attachment to this bot's home chat before replying")
		}
		claimed[path] = r
	}
	for path := range claimed {
		delete(m.itemUploads, path)
	}
	m.mu.Unlock()
	restore := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		for path, r := range claimed {
			m.itemUploads[path] = r
		}
	}
	files, err := s.admitBotAttachments(paths, false)
	if err != nil {
		restore()
		return nil, err
	}
	for i, f := range files {
		if f.Path != paths[i] || f.Bytes != claimed[f.Path].size {
			restore()
			return nil, botErr("invalid_argument", "The uploaded attachment changed")
		}
	}
	return restore, nil
}
