package agenthooks

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf16"
)

var (
	// ErrRefusedAmbiguousOwnership indicates an existing file is user-owned or was hand-edited
	// after GOrca wrote it, so GOrca refuses to overwrite or delete it.
	ErrRefusedAmbiguousOwnership = errors.New("agenthooks: refused to modify user-owned or customized file")

	// ErrConcurrentModification indicates a shared config file changed on disk during an edit pass.
	ErrConcurrentModification = errors.New("agenthooks: concurrent file modification detected")
)

const (
	managedScriptMarker    = "@gorca-managed-agent-hook v1"
	managedExtensionMarker = "@gorca-managed-extension v1"
	digestTagPrefix        = "@gorca-sha256:"
)

// StampManagedArtifact appends a deterministic content SHA-256 comment trailer so
// future repair/remove passes can distinguish unmodified GOrca artifacts from files
// customized by the user.
func StampManagedArtifact(body string, commentPrefix string) string {
	normalized := body
	if !strings.HasSuffix(normalized, "\n") {
		normalized += "\n"
	}
	sum := sha256.Sum256([]byte(normalized))
	return normalized + commentPrefix + " " + digestTagPrefix + hex.EncodeToString(sum[:]) + "\n"
}

// VerifyManagedArtifact inspects existing bytes on disk:
// - returns (owned=true, unmodified=true) when stamped by GOrca and checksum matches;
// - returns (owned=true, unmodified=false) when stamped by GOrca but modified by the user;
// - returns (owned=false, unmodified=false) when the file lacks GOrca's marker.
func VerifyManagedArtifact(raw []byte, marker string) (owned bool, unmodified bool) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.Contains(text, marker) {
		return false, false
	}
	trimmed := strings.TrimSuffix(text, "\n")
	lastNL := strings.LastIndexByte(trimmed, '\n')
	if lastNL < 0 {
		return true, false
	}
	bodyWithNL := trimmed[:lastNL+1]
	trailer := trimmed[lastNL+1:]
	idx := strings.Index(trailer, digestTagPrefix)
	if idx < 0 {
		return true, false
	}
	wantHex := strings.TrimSpace(trailer[idx+len(digestTagPrefix):])
	gotSum := sha256.Sum256([]byte(bodyWithNL))
	return true, strings.EqualFold(wantHex, hex.EncodeToString(gotSum[:]))
}

// WriteOwnedArtifact safely creates or updates a GOrca-owned standalone file (script or extension).
// Refuses symlinks, user-owned files with the same path, and user-customized GOrca files.
func WriteOwnedArtifact(path string, stampedContent []byte, marker string, perm os.FileMode) error {
	parent := filepath.Dir(path)
	if parentInfo, err := os.Lstat(parent); err == nil {
		if parentInfo.Mode()&os.ModeSymlink != 0 || !parentInfo.IsDir() {
			return fmt.Errorf("%w: parent %s is not a regular directory", ErrRefusedAmbiguousOwnership, parent)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.MkdirAll(parent, 0o700); mkErr != nil {
			return mkErr
		}
	} else {
		return err
	}

	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return fmt.Errorf("%w: %s is not a regular file", ErrRefusedAmbiguousOwnership, path)
		}
		existing, rErr := os.ReadFile(path)
		if rErr != nil {
			return rErr
		}
		if bytes.Equal(existing, stampedContent) {
			return nil
		}
		owned, unmodified := VerifyManagedArtifact(existing, marker)
		if !owned || !unmodified {
			return fmt.Errorf("%w: %s has custom content", ErrRefusedAmbiguousOwnership, path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return writeFileAtomicWithPerm(path, stampedContent, perm)
}

// RemoveOwnedArtifact removes path ONLY if it is a regular non-symlink file carrying an
// unmodified GOrca marker + digest. Missing files return nil; customized files return ErrRefusedAmbiguousOwnership.
func RemoveOwnedArtifact(path, marker string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrRefusedAmbiguousOwnership, path)
	}
	existing, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	owned, unmodified := VerifyManagedArtifact(existing, marker)
	if !owned || !unmodified {
		return fmt.Errorf("%w: %s has custom content", ErrRefusedAmbiguousOwnership, path)
	}
	return os.Remove(path)
}

// ResolveSharedConfigTarget resolves symlinks on an existing shared config file (e.g.
// `~/.claude/settings.json` -> dotfiles repo) so atomic writes replace the target file
// without breaking the user's symlink, while refusing non-regular targets.
func ResolveSharedConfigTarget(configPath string) (writePath string, perm os.FileMode, exists bool, err error) {
	fi, lErr := os.Lstat(configPath)
	if errors.Is(lErr, os.ErrNotExist) {
		return configPath, 0o600, false, nil
	}
	if lErr != nil {
		return "", 0, false, lErr
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, rErr := filepath.EvalSymlinks(configPath)
		if rErr != nil {
			return "", 0, false, fmt.Errorf("resolve symlinked config %s: %w", configPath, rErr)
		}
		tInfo, sErr := os.Stat(target)
		if errors.Is(sErr, os.ErrNotExist) {
			return target, 0o600, false, nil
		}
		if sErr != nil {
			return "", 0, false, sErr
		}
		if !tInfo.Mode().IsRegular() {
			return "", 0, false, fmt.Errorf("config target %s is not a regular file", target)
		}
		return target, tInfo.Mode().Perm(), true, nil
	}
	if !fi.Mode().IsRegular() {
		return "", 0, false, fmt.Errorf("config %s is not a regular file", configPath)
	}
	return configPath, fi.Mode().Perm(), true, nil
}

// MutateSharedConfigAtomically reads configPath, runs transform(existingBytes, exists),
// verifies the file did not change concurrently during the pass (retrying up to 3 times),
// and writes the updated content atomically while preserving file permissions and symlinks.
func MutateSharedConfigAtomically(
	configPath string,
	createIfMissing bool,
	transform func(previous []byte, existed bool) (next []byte, changed bool, err error),
) error {
	for attempt := 0; attempt < 3; attempt++ {
		writePath, perm, exists, err := ResolveSharedConfigTarget(configPath)
		if err != nil {
			return err
		}
		if !exists && !createIfMissing {
			return nil
		}
		var prevBytes []byte
		var prevHash [32]byte
		if exists {
			prevBytes, err = os.ReadFile(writePath)
			if err != nil {
				return err
			}
			prevHash = sha256.Sum256(prevBytes)
		}

		nextBytes, changed, err := transform(prevBytes, exists)
		if err != nil {
			return err
		}
		if !changed || (exists && bytes.Equal(prevBytes, nextBytes)) {
			return nil
		}

		if err := os.MkdirAll(filepath.Dir(writePath), 0o700); err != nil {
			return err
		}

		// Re-check precondition right before atomic rename so concurrent saves are never lost.
		if exists {
			curBytes, rErr := os.ReadFile(writePath)
			if rErr != nil || sha256.Sum256(curBytes) != prevHash {
				continue
			}
		} else if _, sErr := os.Lstat(writePath); sErr == nil {
			continue
		}

		if perm == 0 {
			perm = 0o600
		}
		return writeFileAtomicWithPerm(writePath, nextBytes, perm)
	}
	return fmt.Errorf("%w: %s", ErrConcurrentModification, configPath)
}

func writeFileAtomicWithPerm(path string, content []byte, perm os.FileMode) error {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmp := fmt.Sprintf("%s.gorca-tmp-%s", path, hex.EncodeToString(rnd[:]))
	if err := os.WriteFile(tmp, content, perm); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmp, perm)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

var windowsSafeRootRe = regexp.MustCompile(`^[A-Za-z]:/[A-Za-z0-9_.-]+$`)

func resolveWindowsPowerShellExe() string {
	root := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(os.Getenv("SystemRoot")), `\`, `/`), `/`)
	if !windowsSafeRootRe.MatchString(root) {
		root = "C:/Windows"
	}
	return root + "/System32/WindowsPowerShell/v1.0/powershell.exe"
}

func encodeUTF16LEBase64(script string) string {
	u16 := utf16.Encode([]rune(script))
	raw := make([]byte, len(u16)*2)
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(raw[i*2:], v)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func decodeUTF16LEBase64(b64 string) (string, bool) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(raw) == 0 || len(raw)%2 != 0 {
		return "", false
	}
	u16 := make([]uint16, len(raw)/2)
	for i := range u16 {
		u16[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	return string(utf16.Decode(u16)), true
}

func managedScriptPath(homeDir, goos, provider string) string {
	ext := ".sh"
	if goos == "windows" {
		ext = ".cmd"
	}
	return filepath.Join(homeDir, ".gorca", "agent-hooks", provider+"-hook"+ext)
}

func buildManagedHookCommand(goos, provider string, emitEmptyJSON bool) string {
	if goos == "windows" {
		fallback := "[Console]::In.ReadToEnd() | Out-Null; exit 0"
		if emitEmptyJSON {
			fallback = "[Console]::In.ReadToEnd() | Out-Null; Write-Output '{}'; exit 0"
		}
		psScript := fmt.Sprintf(
			"# gorca-agent-hook:%s\n$s = Join-Path $env:USERPROFILE '.gorca\\agent-hooks\\%s-hook.cmd'; if (Test-Path -LiteralPath $s -PathType Leaf) { & $s; exit $LASTEXITCODE }; %s",
			provider, provider, fallback,
		)
		return resolveWindowsPowerShellExe() + " -NoProfile -NonInteractive -EncodedCommand " + encodeUTF16LEBase64(psScript)
	}
	scriptRef := `"$HOME/.gorca/agent-hooks/` + provider + `-hook.sh"`
	fallback := "cat >/dev/null 2>&1 || true"
	if emitEmptyJSON {
		fallback = "cat >/dev/null 2>&1 || true; printf '{}\\n'"
	}
	return `if [ -f ` + scriptRef + ` ] && [ -r ` + scriptRef + ` ]; then GORCA_HOOK_PPID="${PPID:-}" /bin/sh ` + scriptRef + `; else ` + fallback + `; fi`
}

func buildManagedScriptContent(goos, provider string, emitEmptyJSON bool) string {
	if goos == "windows" {
		earlyExit := func(cond string) []string {
			if !emitEmptyJSON {
				return []string{`if ` + cond + ` exit /b 0`}
			}
			return []string{
				`if ` + cond + ` (`,
				`  echo {}`,
				`  exit /b 0`,
				`)`,
			}
		}
		var lines []string
		lines = append(lines, "@echo off", "setlocal", "REM "+managedScriptMarker)
		lines = append(lines, earlyExit(`"%GORCA_AGENT_HOOK_AUTH%"==""`)...)
		lines = append(lines, earlyExit(`"%GORCA_AGENT_HOOK_DISCOVERY%"==""`)...)
		lines = append(lines, earlyExit(`not "%CLAUDE_JOB_DIR%"==""`)...)
		lines = append(lines, earlyExit(`not "%DEVIN_PROJECT_DIR%"==""`)...)
		lines = append(lines,
			`if not "%GORCA_AGENT_HOOK_HELPER%"=="" if exist "%GORCA_AGENT_HOOK_HELPER%" (`,
			`  "%GORCA_AGENT_HOOK_HELPER%" --gorca-agent-hook `+provider,
			`  exit /b 0`,
			`)`,
			`if not "%GORCA_CLI_COMMAND%"=="" set "ORCA_CLI_COMMAND=%GORCA_CLI_COMMAND%"`,
			`if not "%ORCA_CLI_COMMAND%"=="" if exist "%ORCA_CLI_COMMAND%" (`,
			`  "%ORCA_CLI_COMMAND%" --gorca-agent-hook `+provider,
			`  exit /b 0`,
			`)`,
		)
		if emitEmptyJSON {
			lines = append(lines, "echo {}")
		}
		lines = append(lines, "exit /b 0")
		return StampManagedArtifact(strings.Join(lines, "\n"), "REM")
	}

	var lines []string
	lines = append(lines,
		"#!/bin/sh",
		"# "+managedScriptMarker,
		`GORCA_HOOK_PPID="${GORCA_HOOK_PPID:-${PPID:-}}"`,
		`export GORCA_HOOK_PPID`,
		`if [ -z "${GORCA_AGENT_HOOK_AUTH:-}" ] || [ -z "${GORCA_AGENT_HOOK_DISCOVERY:-}" ] || [ -n "${CLAUDE_JOB_DIR:-}" ] || [ -n "${DEVIN_PROJECT_DIR:-}" ]; then`,
		`  cat >/dev/null 2>&1 || true`,
	)
	if emitEmptyJSON {
		lines = append(lines, `  printf '{}\n'`)
	}
	lines = append(lines,
		`  exit 0`,
		`fi`,
		`if [ -n "${GORCA_AGENT_HOOK_HELPER:-}" ] && [ -x "${GORCA_AGENT_HOOK_HELPER}" ]; then`,
		`  exec "${GORCA_AGENT_HOOK_HELPER}" --gorca-agent-hook `+provider,
		`fi`,
		`ORCA_CLI_COMMAND="${GORCA_CLI_COMMAND:-${ORCA_CLI_COMMAND:-}}"`,
		`if [ -n "${ORCA_CLI_COMMAND:-}" ] && [ -x "${ORCA_CLI_COMMAND}" ]; then`,
		`  exec "${ORCA_CLI_COMMAND}" --gorca-agent-hook `+provider,
		`fi`,
		`cat >/dev/null 2>&1 || true`,
	)
	if emitEmptyJSON {
		lines = append(lines, `printf '{}\n'`)
	}
	lines = append(lines, `exit 0`)
	return StampManagedArtifact(strings.Join(lines, "\n"), "#")
}

func isManagedHookCommand(cmd, provider string) bool {
	if strings.Contains(cmd, ".gorca/agent-hooks/"+provider+"-hook.sh") ||
		strings.Contains(strings.ToLower(cmd), `.gorca\agent-hooks\`+provider+`-hook.cmd`) {
		return true
	}
	const encFlag = "-EncodedCommand "
	if idx := strings.Index(cmd, encFlag); idx >= 0 {
		b64 := strings.Fields(cmd[idx+len(encFlag):])
		if len(b64) > 0 {
			if decoded, ok := decodeUTF16LEBase64(b64[0]); ok {
				return strings.Contains(decoded, "# gorca-agent-hook:"+provider)
			}
		}
	}
	return false
}

func sameJSONValue(a, b []byte) bool {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	ca, err1 := marshalJSONNoEscapeCompact(va)
	cb, err2 := marshalJSONNoEscapeCompact(vb)
	return err1 == nil && err2 == nil && bytes.Equal(ca, cb)
}

func marshalJSONNoEscapeIndent(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func marshalJSONNoEscapeCompact(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}

func containsManagedHook(groupsByEvent map[string][]json.RawMessage, matchCmd func(string) bool) bool {
	for _, groups := range groupsByEvent {
		for _, group := range groups {
			if groupContainsManagedCommand(group, matchCmd) {
				return true
			}
		}
	}
	return false
}

func marshalHookBundle(top map[string]json.RawMessage, key string, bundle map[string][]json.RawMessage) ([]byte, error) {
	if len(bundle) == 0 {
		delete(top, key)
	} else {
		raw, err := marshalJSONNoEscapeCompact(bundle)
		if err != nil {
			return nil, err
		}
		top[key] = raw
	}
	return marshalJSONNoEscapeIndent(top)
}

func finishHookRemoval(path string, backupStore *pristineBackupStore, top map[string]json.RawMessage, key string, bundle map[string][]json.RawMessage) ([]byte, bool, error) {
	next, err := marshalHookBundle(top, key, bundle)
	if err != nil {
		return nil, false, err
	}
	if backupStore != nil {
		if orig, ok := backupStore.restoreIfEquivalent(path, next); ok {
			return orig, true, nil
		}
	}
	return next, true, nil
}

func groupContainsManagedCommand(rawGroup json.RawMessage, matchCmd func(string) bool) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(rawGroup, &obj) != nil {
		return false
	}
	var handlers []map[string]any
	if json.Unmarshal(obj["hooks"], &handlers) != nil {
		return false
	}
	for _, h := range handlers {
		if cmd, _ := h["command"].(string); matchCmd(cmd) {
			return true
		}
	}
	return false
}

func stripManagedCommandFromGroup(rawGroup json.RawMessage, matchCmd func(string) bool) (kept json.RawMessage, hadOther bool, removed []map[string]any) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(rawGroup, &obj) != nil {
		return rawGroup, true, nil
	}
	var handlers []json.RawMessage
	if json.Unmarshal(obj["hooks"], &handlers) != nil {
		return rawGroup, true, nil
	}
	var keptHandlers []json.RawMessage
	for idx, hRaw := range handlers {
		var h map[string]any
		if json.Unmarshal(hRaw, &h) == nil {
			if cmd, _ := h["command"].(string); matchCmd(cmd) {
				h["_handlerIndex"] = idx
				removed = append(removed, h)
				continue
			}
		}
		keptHandlers = append(keptHandlers, hRaw)
	}
	if len(removed) == 0 {
		return rawGroup, len(keptHandlers) > 0, nil
	}
	if len(keptHandlers) == 0 {
		return nil, false, removed
	}
	rebuilt, err := marshalJSONNoEscapeCompact(keptHandlers)
	if err != nil {
		return rawGroup, true, nil
	}
	obj["hooks"] = rebuilt
	outGroup, err := marshalJSONNoEscapeCompact(obj)
	if err != nil {
		return rawGroup, true, nil
	}
	return outGroup, true, removed
}
