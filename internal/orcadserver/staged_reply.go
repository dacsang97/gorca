package orcadserver

import (
	"encoding/json"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	MaxOutboundJSONBytes = 4 * 1024 * 1024  // 4 MiB (`REMOTE_RUNTIME_MAX_OUTBOUND_JSON_BYTES`)
	maxSingleStagedBytes = 64 * 1024 * 1024 // 64 MiB (`RUNTIME_RPC_MAX_STAGED_REPLY_BYTES`)
	maxTotalStagedBytes  = 128 * 1024 * 1024
	stagedChunkUTF16Len  = 1048576 // 1M UTF-16 code units (`RUNTIME_RPC_STAGED_REPLY_PART_CHARS`)
	stagedReplyTTL       = 60 * time.Second
)

type stagedReplyEntry struct {
	replyID   string
	deviceID  string
	units     []uint16
	byteSize  int
	expiresAt time.Time
}

type stagedReplyStore struct {
	mu         sync.Mutex
	entries    map[string]*stagedReplyEntry
	totalBytes int
}

func newStagedReplyStore() *stagedReplyStore {
	return &stagedReplyStore{
		entries: make(map[string]*stagedReplyEntry),
	}
}

func (s *stagedReplyStore) sweepExpiredLocked(now time.Time) {
	for id, e := range s.entries {
		if !now.Before(e.expiresAt) {
			s.totalBytes -= e.byteSize
			delete(s.entries, id)
		}
	}
	if s.totalBytes < 0 {
		s.totalBytes = 0
	}
}

func computeStagedPartOffsets(units []uint16) []int {
	var offsets []int
	offset := 0
	for offset < len(units) {
		offsets = append(offsets, offset)
		end := min(offset+stagedChunkUTF16Len, len(units))
		if end < len(units) && end > offset && units[end-1] >= 0xD800 && units[end-1] <= 0xDBFF {
			end--
		}
		if end <= offset {
			break
		}
		offset = end
	}
	return offsets
}

// maybeStageOversizeResponse stages the entire serialized `orcarpc.Response` JSON envelope (`fullSerialized`)
// when it exceeds `MaxOutboundJSONBytes`, matching upstream `RuntimeRpcStagedReplies` (`runtime-rpc-staged-replies.ts`).
func (s *stagedReplyStore) maybeStageOversizeResponse(
	reqID string,
	runtimeID string,
	principal paired.Principal,
	fullSerialized []byte,
	_ json.RawMessage,
) ([]byte, bool) {
	if len(fullSerialized) <= MaxOutboundJSONBytes {
		return nil, false
	}
	meta := &orcarpc.EnvelopeMeta{RuntimeID: runtimeID}
	if !principal.HasCapability("rpc.staged-reply.v1") || principal.Delegated || len(fullSerialized) > maxSingleStagedBytes || principal.DeviceID == "" {
		tooLarge, _ := json.Marshal(orcarpc.Response{
			ID:    reqID,
			OK:    false,
			Error: rpcError("reply_too_large", "RPC reply exceeds maximum outbound WebSocket frame size"),
			Meta:  meta,
		})
		return tooLarge, true
	}

	units := utf16.Encode([]rune(string(fullSerialized)))
	now := time.Now()
	s.mu.Lock()
	s.sweepExpiredLocked(now)
	if s.totalBytes+len(fullSerialized) > maxTotalStagedBytes {
		s.mu.Unlock()
		tooLarge, _ := json.Marshal(orcarpc.Response{
			ID:    reqID,
			OK:    false,
			Error: rpcError("reply_too_large", "Staged reply pool is full"),
			Meta:  meta,
		})
		return tooLarge, true
	}
	replyID, err := orcad.NewUUIDv4()
	if err != nil {
		s.mu.Unlock()
		return nil, false
	}
	s.entries[replyID] = &stagedReplyEntry{
		replyID:   replyID,
		deviceID:  principal.DeviceID,
		units:     units,
		byteSize:  len(fullSerialized),
		expiresAt: now.Add(stagedReplyTTL),
	}
	s.totalBytes += len(fullSerialized)
	s.mu.Unlock()

	partOffsets := computeStagedPartOffsets(units)
	handle := map[string]any{
		"replyId": replyID,
		"length":  len(units),
	}
	if len(partOffsets) > 1 {
		handle["partOffsets"] = partOffsets
	}
	errData, _ := json.Marshal(handle)
	stagedResp, _ := json.Marshal(orcarpc.Response{
		ID: reqID,
		OK: false,
		Error: &orcarpc.RPCError{
			Code:    "reply_staged",
			Message: "The result is too large for one reply; read it with rpc.readStagedReply.",
			Data:    errData,
		},
		Meta: meta,
	})
	return stagedResp, true
}

// readChunk serves `rpc.readStagedReply` (`{ text: part }`), strictly bound to `callerDeviceID`!
func (s *stagedReplyStore) readChunk(callerDeviceID string, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		ReplyID string `json:"replyId"`
		Offset  *int   `json:"offset"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.ReplyID == "" || p.Offset == nil || *p.Offset < 0 {
		return nil, rpcError("not_found", "That staged reply is gone. Run the command again.")
	}
	offset := *p.Offset
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepExpiredLocked(now)

	entry := s.entries[p.ReplyID]
	if entry == nil || callerDeviceID == "" || entry.deviceID != callerDeviceID || offset >= len(entry.units) {
		return nil, rpcError("not_found", "That staged reply is gone. Run the command again.")
	}
	end := min(offset+stagedChunkUTF16Len, len(entry.units))
	// Keep UTF-16 surrogate pairs together (`0xD800..0xDBFF` high surrogate at `end-1`).
	if end < len(entry.units) && end > offset && entry.units[end-1] >= 0xD800 && entry.units[end-1] <= 0xDBFF {
		end--
	}
	chunkStr := string(utf16.Decode(entry.units[offset:end]))
	if end == len(entry.units) {
		s.totalBytes -= entry.byteSize
		delete(s.entries, p.ReplyID)
	} else {
		entry.expiresAt = now.Add(stagedReplyTTL)
	}
	return map[string]any{
		"text": chunkStr,
	}, nil
}
