package orcadserver

import (
	"encoding/json"
	"sync"
	"time"
	"unicode/utf8"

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

type stagedReplyPart struct {
	utf16Offset int
	byteStart   int
	byteEnd     int
}

type stagedReplyEntry struct {
	replyID   string
	deviceID  string
	raw       string
	utf16Len  int
	parts     []stagedReplyPart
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

// indexStagedUTF16Parts scans a UTF-8 string in a single zero-allocation pass, recording
// UTF-16 code-unit offsets and byte boundaries without allocating []rune or []uint16.
// Astral runes (r > 0xFFFF, 2 UTF-16 units) are never split across chunk boundaries.
func indexStagedUTF16Parts(raw string) (utf16Len int, parts []stagedReplyPart) {
	if len(raw) == 0 {
		return 0, nil
	}
	partStartByte := 0
	partStartUTF16 := 0
	partUnits := 0
	totalUnits := 0

	for i := 0; i < len(raw); {
		var r rune
		var sz int
		if raw[i] < utf8.RuneSelf {
			r = rune(raw[i])
			sz = 1
		} else {
			r, sz = utf8.DecodeRuneInString(raw[i:])
		}
		u := 1
		if r > 0xFFFF {
			u = 2
		}
		if partUnits+u > stagedChunkUTF16Len && partUnits > 0 {
			parts = append(parts, stagedReplyPart{
				utf16Offset: partStartUTF16,
				byteStart:   partStartByte,
				byteEnd:     i,
			})
			partStartByte = i
			partStartUTF16 = totalUnits
			partUnits = 0
		}
		partUnits += u
		totalUnits += u
		i += sz
	}
	if partStartByte < len(raw) {
		parts = append(parts, stagedReplyPart{
			utf16Offset: partStartUTF16,
			byteStart:   partStartByte,
			byteEnd:     len(raw),
		})
	}
	return totalUnits, parts
}

func sliceUTF16Chunk(raw string, utf16Offset, maxUnits int) (chunk string, nextUTF16 int, ok bool) {
	curUnits := 0
	startByte := -1
	endByte := len(raw)
	for i := 0; i < len(raw); {
		if startByte < 0 && curUnits == utf16Offset {
			startByte = i
		}
		var r rune
		var sz int
		if raw[i] < utf8.RuneSelf {
			r = rune(raw[i])
			sz = 1
		} else {
			r, sz = utf8.DecodeRuneInString(raw[i:])
		}
		u := 1
		if r > 0xFFFF {
			u = 2
		}
		if startByte >= 0 {
			if (curUnits-utf16Offset)+u > maxUnits && i > startByte {
				endByte = i
				break
			}
		}
		curUnits += u
		i += sz
	}
	if startByte < 0 {
		return "", 0, false
	}
	return raw[startByte:endByte], curUnits, true
}

// maybeStageOversizeResponse stages the entire serialized `orcarpc.Response` JSON envelope (`fullSerialized`)
// when it exceeds `MaxOutboundJSONBytes`.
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

	rawStr := string(fullSerialized)
	utf16Len, parts := indexStagedUTF16Parts(rawStr)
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
		raw:       rawStr,
		utf16Len:  utf16Len,
		parts:     parts,
		byteSize:  len(fullSerialized),
		expiresAt: now.Add(stagedReplyTTL),
	}
	s.totalBytes += len(fullSerialized)
	s.mu.Unlock()

	handle := map[string]any{
		"replyId": replyID,
		"length":  utf16Len,
	}
	if len(parts) > 1 {
		partOffsets := make([]int, len(parts))
		for i, pt := range parts {
			partOffsets[i] = pt.utf16Offset
		}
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
	if entry == nil || callerDeviceID == "" || entry.deviceID != callerDeviceID || offset >= entry.utf16Len {
		return nil, rpcError("not_found", "That staged reply is gone. Run the command again.")
	}

	var chunkStr string
	var endUTF16 int
	matchedPart := false
	for i, pt := range entry.parts {
		if pt.utf16Offset == offset {
			chunkStr = entry.raw[pt.byteStart:pt.byteEnd]
			if i+1 < len(entry.parts) {
				endUTF16 = entry.parts[i+1].utf16Offset
			} else {
				endUTF16 = entry.utf16Len
			}
			matchedPart = true
			break
		}
	}
	if !matchedPart {
		var ok bool
		chunkStr, endUTF16, ok = sliceUTF16Chunk(entry.raw, offset, stagedChunkUTF16Len)
		if !ok {
			return nil, rpcError("not_found", "That staged reply is gone. Run the command again.")
		}
	}

	if endUTF16 >= entry.utf16Len {
		s.totalBytes -= entry.byteSize
		delete(s.entries, p.ReplyID)
	} else {
		entry.expiresAt = now.Add(stagedReplyTTL)
	}
	return map[string]any{
		"text": chunkStr,
	}, nil
}
