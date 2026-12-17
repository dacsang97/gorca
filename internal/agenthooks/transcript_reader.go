package agenthooks

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// Agent transcripts are JSONL files that can grow to many megabytes, so the latest matching
// record is found by scanning backward from EOF in bounded chunks, as Orca does.
const (
	transcriptChunkBytes   = 64 * 1024
	transcriptMaxScanBytes = 4 * 1024 * 1024
)

// ReadLastUserPromptFromTranscript returns the latest user request recorded in an agy
// transcript, or "" when none is found within the scan budget.
func ReadLastUserPromptFromTranscript(transcriptPath string) string {
	return readLastTranscriptText(transcriptPath, extractUserPromptTextFromLine)
}

// ReadLastAssistantFromTranscript returns the latest assistant text in a transcript.
func ReadLastAssistantFromTranscript(transcriptPath string) string {
	return readLastTranscriptText(transcriptPath, extractAssistantTextFromLine)
}

func readLastTranscriptText(transcriptPath string, extract func(line string) string) string {
	if transcriptPath == "" {
		return ""
	}
	return scanFileLinesBackward(transcriptPath, transcriptChunkBytes, transcriptMaxScanBytes, extract)
}

// scanFileLinesBackward visits complete lines from the end of a file, newest first, and stops
// at the first line extract accepts. Errors, a shrinking file, and an exhausted budget all
// count as "not found".
func scanFileLinesBackward(path string, chunkBytes, maxScanBytes int64, extract func(line string) string) string {
	f, err := openTranscript(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 {
		return ""
	}
	// carry holds the bytes after the earliest newline seen so far: a line whose start has not
	// been read yet.
	var carry []byte
	var bytesRead int64
	scanEnd := fi.Size()
	for scanEnd > 0 && bytesRead < maxScanBytes {
		size := min(scanEnd, chunkBytes, maxScanBytes-bytesRead)
		pos := scanEnd - size
		buf := make([]byte, size)
		// A short read means the file shrank and earlier offsets no longer line up.
		if n, _ := f.ReadAt(buf, pos); int64(n) < size {
			return ""
		}
		bytesRead += size
		scanEnd = pos
		region := append(buf, carry...)
		first := bytes.IndexByte(buf, '\n')
		if first < 0 && scanEnd > 0 {
			carry = region
			continue
		}
		start := 0
		if scanEnd > 0 {
			// Bytes before the first newline belong to a line that continues in earlier chunks.
			start = first + 1
		}
		if text := lastExtractedLine(string(region[start:]), extract); text != "" {
			return text
		}
		carry = region[:start]
	}
	return ""
}

func lastExtractedLine(text string, extract func(line string) string) string {
	end := len(text)
	for end > 0 {
		idx := strings.LastIndexByte(text[:end], '\n')
		if line := strings.TrimSpace(text[idx+1 : end]); line != "" {
			if out := extract(line); out != "" {
				return out
			}
		}
		end = idx
		if idx < 0 {
			break
		}
	}
	return ""
}

func parseTranscriptRecord(line string) map[string]any {
	var rec map[string]any
	if json.Unmarshal([]byte(strings.TrimPrefix(line, "\ufeff")), &rec) != nil {
		return nil
	}
	return rec
}

// extractAntigravityUserRequest unwraps the `<USER_REQUEST>` envelope agy stores around the
// user's text; content without the envelope is used as-is.
func extractAntigravityUserRequest(content string) string {
	const opener = "<USER_REQUEST>"
	text := content
	if start := strings.Index(content, opener); start >= 0 {
		body := content[start+len(opener):]
		if end := strings.Index(body, "</USER_REQUEST>"); end >= 0 {
			text = body[:end]
		}
	}
	return strings.TrimSpace(text)
}

func extractUserPromptTextFromLine(line string) string {
	rec := parseTranscriptRecord(line)
	if rec == nil {
		return ""
	}
	source, _ := rec["source"].(string)
	typ, _ := rec["type"].(string)
	content, ok := rec["content"].(string)
	if ok && (source == "USER_EXPLICIT" || source == "USER") && (typ == "USER_INPUT" || typ == "REQUEST") {
		return extractAntigravityUserRequest(content)
	}
	return ""
}

func extractAssistantTextFromLine(line string) string {
	rec := parseTranscriptRecord(line)
	if rec == nil {
		return ""
	}
	typ, _ := rec["type"].(string)
	if typ == "assistant.message" {
		if data, ok := rec["data"].(map[string]any); ok {
			if text := assistantContentText(data["content"]); text != "" {
				return text
			}
		}
	}
	if source, _ := rec["source"].(string); source == "MODEL" && typ == "PLANNER_RESPONSE" {
		if content, ok := rec["content"].(string); ok && strings.TrimSpace(content) != "" {
			return content
		}
	}
	nested, _ := rec["message"].(map[string]any)
	var role string
	switch {
	case rec["role"] != nil:
		role, _ = rec["role"].(string)
	case nested != nil && nested["role"] != nil:
		role, _ = nested["role"].(string)
	case typ == "assistant":
		role = "assistant"
	}
	if role != "assistant" {
		return ""
	}
	if nested != nil {
		return assistantContentText(nested["content"])
	}
	return assistantContentText(rec["content"])
}

func assistantContentText(content any) string {
	switch v := content.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			return v
		}
	case []any:
		for _, part := range v {
			if m, ok := part.(map[string]any); ok {
				if text, ok := m["text"].(string); ok && strings.TrimSpace(text) != "" {
					return text
				}
			}
		}
	}
	return ""
}

// NormalizeAssistantMessage prepares an agent's final reply for status, as Orca's
// normalizeMultilineField does: trim, fold CRLF, CR and Unicode line/paragraph separators to
// "\n", keep at most two consecutive line breaks, and cap the length.
func NormalizeAssistantMessage(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	runes, newlineRun := 0, 0
	for i := 0; i < len(s) && runes < MaxAssistantMessageRunes; {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == '\r' || r == '\n' || r == ' ' || r == ' ' {
			if r == '\r' && i < len(s) && s[i] == '\n' {
				i++
			}
			if newlineRun < 2 {
				b.WriteByte('\n')
				runes++
			}
			newlineRun++
			continue
		}
		b.WriteRune(r)
		runes++
		newlineRun = 0
	}
	return b.String()
}
