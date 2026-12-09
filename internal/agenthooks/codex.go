package agenthooks

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const codexStatusMessage = "Reporting status to GOrca"

type codexEventSpec struct {
	Name    string
	Label   string
	Timeout int
}

var codexManagedEvents = []codexEventSpec{
	{Name: "SessionStart", Label: "session_start", Timeout: 5},
	{Name: "UserPromptSubmit", Label: "user_prompt_submit", Timeout: 5},
	{Name: "PreToolUse", Label: "pre_tool_use", Timeout: 5},
	{Name: "PermissionRequest", Label: "permission_request", Timeout: 5},
	{Name: "PostToolUse", Label: "post_tool_use", Timeout: 5},
	{Name: "SubagentStart", Label: "subagent_start", Timeout: 5},
	{Name: "SubagentStop", Label: "subagent_stop", Timeout: 5},
	{Name: "Stop", Label: "stop", Timeout: 5},
	{Name: "Interrupt", Label: "interrupt", Timeout: 3},
}

func codexHomeDir(homeDir string) string {
	if env := strings.TrimSpace(os.Getenv("CODEX_HOME")); env != "" && filepath.IsAbs(env) {
		return env
	}
	return filepath.Join(homeDir, ".codex")
}

func codexHooksJSONPath(homeDir string) string {
	return filepath.Join(codexHomeDir(homeDir), "hooks.json")
}

func codexConfigTomlPath(homeDir string) string {
	return filepath.Join(codexHomeDir(homeDir), "config.toml")
}

func codexManagedScriptPath(homeDir, goos string) string {
	return managedScriptPath(homeDir, goos, ProviderCodex)
}

// BuildCodexHookCommand returns the stable command string stored in `~/.codex/hooks.json`.
func BuildCodexHookCommand(goos string) string {
	return buildManagedHookCommand(goos, ProviderCodex, false)
}

func buildCodexScriptContent(goos string) string {
	return buildManagedScriptContent(goos, ProviderCodex, false)
}

func isGorcaCodexCommand(cmd string) bool {
	return isManagedHookCommand(cmd, ProviderCodex)
}

// NormalizeCodexTimeoutSec mirrors Codex's `normalize_command_hook` timeout clamping.
func NormalizeCodexTimeoutSec(eventLabel string, timeoutSec int) int {
	if eventLabel == "interrupt" || eventLabel == "session_end" {
		if timeoutSec <= 0 {
			return 1
		}
		if timeoutSec > 3 {
			return 3
		}
		return timeoutSec
	}
	if timeoutSec <= 0 {
		return 600
	}
	return timeoutSec
}

// ComputeCodexTrustedHash computes the `sha256:<hex>` identity Codex records in `config.toml`
// `[hooks.state."<sourcePath>:<eventLabel>:<groupIndex>:<handlerIndex>"]`.
func ComputeCodexTrustedHash(eventLabel, command, statusMessage string, timeoutSec int, isAsync bool, matcher string) string {
	handler := map[string]any{
		"async":   isAsync,
		"command": command,
		"timeout": NormalizeCodexTimeoutSec(eventLabel, timeoutSec),
		"type":    "command",
	}
	if statusMessage != "" {
		handler["statusMessage"] = statusMessage
	}
	identity := map[string]any{
		"event_name": eventLabel,
		"hooks":      []any{handler},
	}
	if matcher != "" && eventLabel != "user_prompt_submit" && eventLabel != "stop" && eventLabel != "interrupt" {
		identity["matcher"] = matcher
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(identity)
	serialized := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	sum := sha256.Sum256(serialized)
	return "sha256:" + hex.EncodeToString(sum[:])
}

type codexHookSlot struct {
	EventName    string
	EventLabel   string
	GroupIndex   int
	HandlerIndex int
	Command      string
	Timeout      int
	StatusMsg    string
}

type codexApprovalShift struct {
	EventLabel string
	OldGroup   int
	NewGroup   int
	Handlers   int
}

type codexRemovedApproval struct {
	EventLabel   string
	GroupIndex   int
	HandlerIndex int
	TrustedHash  string
}

func buildCodexWantedGroupRaw(goos string, spec codexEventSpec) (json.RawMessage, error) {
	cmd := BuildCodexHookCommand(goos)
	timeout := NormalizeCodexTimeoutSec(spec.Label, spec.Timeout)
	group := map[string]any{
		"hooks": []any{
			map[string]any{
				"command":       cmd,
				"statusMessage": codexStatusMessage,
				"timeout":       timeout,
				"type":          "command",
			},
		},
	}
	return marshalJSONNoEscapeCompact(group)
}

func isGorcaOnlyCodexGroup(rawGroup json.RawMessage) (isGorcaOnly bool, matchesWanted bool, wantedCmd string, wantedTimeout int) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(rawGroup, &obj) != nil {
		return false, false, "", 0
	}
	// Gorca's Codex group is matcher-free (`hooks` only).
	for k := range obj {
		if k != "hooks" {
			return false, false, "", 0
		}
	}
	var handlers []map[string]any
	if json.Unmarshal(obj["hooks"], &handlers) != nil || len(handlers) == 0 {
		return false, false, "", 0
	}
	for _, h := range handlers {
		cmd, _ := h["command"].(string)
		if !isGorcaCodexCommand(cmd) {
			return false, false, "", 0
		}
	}
	if len(handlers) == 1 {
		h := handlers[0]
		cmd, _ := h["command"].(string)
		typ, _ := h["type"].(string)
		sm, _ := h["statusMessage"].(string)
		toFloat, hasTo := h["timeout"].(float64)
		_, hasAsync := h["async"]
		if typ == "command" && sm == codexStatusMessage && hasTo && !hasAsync && len(h) == 4 {
			return true, true, cmd, int(toFloat)
		}
	}
	return true, false, "", 0
}

func groupContainsGorcaCodexHandler(rawGroup json.RawMessage) bool {
	return groupContainsManagedCommand(rawGroup, isGorcaCodexCommand)
}

func stripGorcaFromCodexGroup(rawGroup json.RawMessage) (kept json.RawMessage, hadUserHandlers bool, removed []map[string]any) {
	return stripManagedCommandFromGroup(rawGroup, isGorcaCodexCommand)
}

// InstallCodexHooks installs or repairs GOrca's script and `~/.codex/hooks.json` entries
// in-place without reordering any existing user or Orca hook slots and WITHOUT bypassing
// Codex's hook approval store (`config.toml`).
func InstallCodexHooks(homeDir, goos string, backupStore *pristineBackupStore) error {
	scriptPath := codexManagedScriptPath(homeDir, goos)
	scriptPerm := os.FileMode(0o700)
	if goos == "windows" {
		scriptPerm = 0o600
	}
	if err := WriteOwnedArtifact(scriptPath, []byte(buildCodexScriptContent(goos)), managedScriptMarker, scriptPerm); err != nil {
		return err
	}

	hooksPath := codexHooksJSONPath(homeDir)
	expectedCmd := BuildCodexHookCommand(goos)

	return MutateSharedConfigAtomically(hooksPath, true, func(previous []byte, existed bool) ([]byte, bool, error) {
		top := make(map[string]json.RawMessage)
		if existed && len(bytes.TrimSpace(previous)) > 0 {
			if err := json.Unmarshal(previous, &top); err != nil || top == nil {
				return nil, false, fmt.Errorf("could not parse Codex hooks.json: %w", err)
			}
		}
		hooksMap := make(map[string][]json.RawMessage)
		if rawHooks, ok := top["hooks"]; ok && len(bytes.TrimSpace(rawHooks)) > 0 && string(bytes.TrimSpace(rawHooks)) != "null" {
			if err := json.Unmarshal(rawHooks, &hooksMap); err != nil {
				return nil, false, fmt.Errorf("could not parse hooks table in Codex hooks.json: %w", err)
			}
		}

		hadAnyGorcaBefore := false
		for _, groups := range hooksMap {
			for _, g := range groups {
				if groupContainsGorcaCodexHandler(g) {
					hadAnyGorcaBefore = true
					break
				}
			}
		}

		changed := false
		for _, spec := range codexManagedEvents {
			wantedRaw, err := buildCodexWantedGroupRaw(goos, spec)
			if err != nil {
				return nil, false, err
			}
			wantTimeout := NormalizeCodexTimeoutSec(spec.Label, spec.Timeout)
			groups := hooksMap[spec.Name]

			// Find existing Gorca-only slot so repair stays in-place and preserves approval keys.
			keeperIdx := -1
			keeperExact := false
			for idx, g := range groups {
				gorcaOnly, exact, cmd, to := isGorcaOnlyCodexGroup(g)
				if gorcaOnly {
					keeperIdx = idx
					keeperExact = exact && cmd == expectedCmd && to == wantTimeout
					break
				}
			}

			if keeperIdx >= 0 {
				var nextGroups []json.RawMessage
				for idx, g := range groups {
					if idx == keeperIdx {
						if keeperExact {
							nextGroups = append(nextGroups, g)
						} else {
							nextGroups = append(nextGroups, wantedRaw)
							changed = true
						}
						continue
					}
					cleaned, keep, removed := stripGorcaFromCodexGroup(g)
					if len(removed) > 0 {
						changed = true
					}
					if keep {
						nextGroups = append(nextGroups, cleaned)
					}
				}
				hooksMap[spec.Name] = nextGroups
				continue
			}

			// Strip any stray Gorca handler embedded inside a mixed group, then append at the end
			// so existing user/Orca group indices 0..N-1 never shift.
			var nextGroups []json.RawMessage
			for _, g := range groups {
				cleaned, keep, _ := stripGorcaFromCodexGroup(g)
				if keep {
					nextGroups = append(nextGroups, cleaned)
				}
			}
			nextGroups = append(nextGroups, wantedRaw)
			hooksMap[spec.Name] = nextGroups
			changed = true
		}

		if !changed {
			return previous, false, nil
		}

		hooksRaw, err := marshalJSONNoEscapeCompact(hooksMap)
		if err != nil {
			return nil, false, err
		}
		top["hooks"] = hooksRaw
		nextBytes, err := marshalJSONNoEscapeIndent(top)
		if err != nil {
			return nil, false, err
		}
		if existed && !hadAnyGorcaBefore && backupStore != nil {
			backupStore.recordPreInstall(hooksPath, previous)
		}
		return nextBytes, true, nil
	})
}

// RemoveCodexHooks removes only GOrca-owned hooks and script, preserving unrelated hooks
// and shifting any subsequent user hook approval keys in `config.toml` if a user hook
// had been appended after GOrca's slot.
func RemoveCodexHooks(homeDir, goos string, backupStore *pristineBackupStore) error {
	hooksPath := codexHooksJSONPath(homeDir)
	tomlPath := codexConfigTomlPath(homeDir)
	var shifts []codexApprovalShift
	var removedApprovals []codexRemovedApproval

	cfgErr := MutateSharedConfigAtomically(hooksPath, false, func(previous []byte, existed bool) ([]byte, bool, error) {
		shifts = nil
		removedApprovals = nil
		if !existed || len(bytes.TrimSpace(previous)) == 0 {
			return previous, false, nil
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(previous, &top); err != nil || top == nil {
			return nil, false, fmt.Errorf("could not parse Codex hooks.json: %w", err)
		}
		rawHooks, hasHooks := top["hooks"]
		if !hasHooks || len(bytes.TrimSpace(rawHooks)) == 0 || string(bytes.TrimSpace(rawHooks)) == "null" {
			return previous, false, nil
		}
		var hooksMap map[string][]json.RawMessage
		if err := json.Unmarshal(rawHooks, &hooksMap); err != nil {
			return nil, false, fmt.Errorf("could not parse hooks table in Codex hooks.json: %w", err)
		}

		changed := false
		labelByName := make(map[string]string, len(codexManagedEvents))
		for _, spec := range codexManagedEvents {
			labelByName[spec.Name] = spec.Label
		}

		for eventName, groups := range hooksMap {
			var nextGroups []json.RawMessage
			evLabel := labelByName[eventName]
			for oldIdx, g := range groups {
				var rawMatcher struct {
					Matcher string `json:"matcher"`
				}
				_ = json.Unmarshal(g, &rawMatcher)
				cleaned, keep, removed := stripGorcaFromCodexGroup(g)
				if len(removed) > 0 {
					changed = true
					if evLabel != "" {
						for _, h := range removed {
							hIdx, _ := h["_handlerIndex"].(int)
							cmd, _ := h["command"].(string)
							sm, _ := h["statusMessage"].(string)
							toFloat, _ := h["timeout"].(float64)
							isAsync, _ := h["async"].(bool)
							removedApprovals = append(removedApprovals, codexRemovedApproval{
								EventLabel:   evLabel,
								GroupIndex:   oldIdx,
								HandlerIndex: hIdx,
								TrustedHash:  ComputeCodexTrustedHash(evLabel, cmd, sm, int(toFloat), isAsync, rawMatcher.Matcher),
							})
						}
					}
				}
				if keep {
					newIdx := len(nextGroups)
					if newIdx != oldIdx && evLabel != "" {
						var parsed struct {
							Hooks []json.RawMessage `json:"hooks"`
						}
						_ = json.Unmarshal(cleaned, &parsed)
						if len(parsed.Hooks) > 0 {
							shifts = append(shifts, codexApprovalShift{
								EventLabel: evLabel,
								OldGroup:   oldIdx,
								NewGroup:   newIdx,
								Handlers:   len(parsed.Hooks),
							})
						}
					}
					nextGroups = append(nextGroups, cleaned)
				}
			}
			if len(nextGroups) == 0 {
				delete(hooksMap, eventName)
			} else {
				hooksMap[eventName] = nextGroups
			}
		}

		if !changed {
			return previous, false, nil
		}
		if len(hooksMap) == 0 {
			delete(top, "hooks")
		} else {
			hooksRaw, err := marshalJSONNoEscapeCompact(hooksMap)
			if err != nil {
				return nil, false, err
			}
			top["hooks"] = hooksRaw
		}
		nextBytes, err := marshalJSONNoEscapeIndent(top)
		if err != nil {
			return nil, false, err
		}
		if backupStore != nil {
			if orig, ok := backupStore.restoreIfEquivalent(hooksPath, nextBytes); ok {
				return orig, true, nil
			}
		}
		return nextBytes, true, nil
	})

	if cfgErr == nil && (len(shifts) > 0 || len(removedApprovals) > 0) {
		_ = reconcileCodexTomlApprovalsOnRemove(tomlPath, codexCandidateSourcePaths(hooksPath), removedApprovals, shifts)
	}

	scriptErr := RemoveOwnedArtifact(codexManagedScriptPath(homeDir, goos), managedScriptMarker)
	return errors.Join(cfgErr, scriptErr)
}

func codexCandidateSourcePaths(hooksPath string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		clean := filepath.Clean(p)
		if clean != "" && !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	add(hooksPath)
	parent := filepath.Dir(hooksPath)
	if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
		add(filepath.Join(resolvedParent, filepath.Base(hooksPath)))
	}
	if resolvedFull, err := filepath.EvalSymlinks(hooksPath); err == nil {
		add(resolvedFull)
	}
	return out
}

var (
	tomlHooksStateHeaderRe = regexp.MustCompile(`^(\s*\[hooks\.state\.)(?:"((?:[^"\\]|\\.)*)"|'([^']*)')(\]\s*(?:#.*)?)$`)
	tomlTrustedHashLineRe  = regexp.MustCompile(`^\s*trusted_hash\s*=\s*(?:"([^"]*)"|'([^']*)')\s*(?:#.*)?$`)
	tomlEnabledLineRe      = regexp.MustCompile(`^\s*enabled\s*=\s*(true|false)\s*(?:#.*)?$`)
)

func unescapeTomlBasicKey(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case '\\':
				b.WriteByte('\\')
			case '"':
				b.WriteByte('"')
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func escapeTomlBasicKey(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

type codexTomlApproval struct {
	TrustedHash string
	Enabled     bool
}

// ReadCodexHookApprovals parses `[hooks.state."..."]` tables in `config.toml` read-only.
func ReadCodexHookApprovals(tomlPath string) map[string]codexTomlApproval {
	out := make(map[string]codexTomlApproval)
	raw, err := os.ReadFile(tomlPath)
	if err != nil {
		return out
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	curKey := ""
	curApproval := codexTomlApproval{Enabled: true}
	flush := func() {
		if curKey != "" {
			out[normalizeCodexTrustKey(curKey)] = curApproval
		}
		curKey = ""
		curApproval = codexTomlApproval{Enabled: true}
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			flush()
			if m := tomlHooksStateHeaderRe.FindStringSubmatch(line); len(m) == 5 {
				if m[2] != "" {
					curKey = unescapeTomlBasicKey(m[2])
				} else {
					curKey = m[3]
				}
			}
			continue
		}
		if curKey == "" {
			continue
		}
		if m := tomlTrustedHashLineRe.FindStringSubmatch(line); len(m) == 3 {
			if m[1] != "" {
				curApproval.TrustedHash = m[1]
			} else {
				curApproval.TrustedHash = m[2]
			}
		} else if m := tomlEnabledLineRe.FindStringSubmatch(line); len(m) == 2 {
			curApproval.Enabled = m[1] == "true"
		}
	}
	flush()
	return out
}

func splitCodexTrustKey(key string) (src, rest string, ok bool) {
	c3 := strings.LastIndexByte(key, ':')
	if c3 <= 0 {
		return "", "", false
	}
	c2 := strings.LastIndexByte(key[:c3], ':')
	if c2 <= 0 {
		return "", "", false
	}
	c1 := strings.LastIndexByte(key[:c2], ':')
	if c1 <= 0 {
		return "", "", false
	}
	return key[:c1], key[c1:], true
}

func normalizeCodexTrustKey(key string) string {
	src, rest, ok := splitCodexTrustKey(key)
	if !ok {
		return key
	}
	if runtime.GOOS == "windows" || (len(src) >= 3 && src[1] == ':') {
		src = strings.ToLower(strings.ReplaceAll(src, `\`, `/`))
	}
	return src + rest
}

func reconcileCodexTomlApprovalsOnRemove(
	tomlPath string,
	sourcePaths []string,
	removed []codexRemovedApproval,
	shifts []codexApprovalShift,
) error {
	return MutateSharedConfigAtomically(tomlPath, false, func(previous []byte, existed bool) ([]byte, bool, error) {
		if !existed || len(previous) == 0 {
			return previous, false, nil
		}
		type shiftTarget struct {
			label   string
			newGrp  int
			handler int
		}
		renameMap := make(map[string]shiftTarget)
		for _, sp := range sourcePaths {
			for _, sh := range shifts {
				for h := 0; h < sh.Handlers; h++ {
					oldNorm := normalizeCodexTrustKey(fmt.Sprintf("%s:%s:%d:%d", sp, sh.EventLabel, sh.OldGroup, h))
					renameMap[oldNorm] = shiftTarget{label: sh.EventLabel, newGrp: sh.NewGroup, handler: h}
				}
			}
		}
		removedHashByKey := make(map[string]string, len(removed)*len(sourcePaths))
		for _, sp := range sourcePaths {
			for _, rem := range removed {
				k := normalizeCodexTrustKey(fmt.Sprintf("%s:%s:%d:%d", sp, rem.EventLabel, rem.GroupIndex, rem.HandlerIndex))
				removedHashByKey[k] = rem.TrustedHash
			}
		}

		useCRLF := bytes.Contains(previous, []byte("\r\n"))
		lines := strings.Split(strings.ReplaceAll(string(previous), "\r\n", "\n"), "\n")

		type tomlSection struct {
			lines       []string
			isHookState bool
			wasBasic    bool
			prefix      string
			suffix      string
			rawKey      string
			normKey     string
			trustedHash string
		}
		var sections []tomlSection
		cur := tomlSection{}
		flushSec := func() {
			if len(cur.lines) > 0 {
				sections = append(sections, cur)
			}
		}
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "[") && len(cur.lines) > 0 {
				flushSec()
				cur = tomlSection{}
			}
			if len(cur.lines) == 0 {
				if m := tomlHooksStateHeaderRe.FindStringSubmatch(line); len(m) == 5 {
					cur.isHookState = true
					cur.prefix = m[1]
					cur.suffix = m[4]
					cur.wasBasic = m[2] != ""
					if cur.wasBasic {
						cur.rawKey = unescapeTomlBasicKey(m[2])
					} else {
						cur.rawKey = m[3]
					}
					cur.normKey = normalizeCodexTrustKey(cur.rawKey)
				}
			} else if cur.isHookState {
				if m := tomlTrustedHashLineRe.FindStringSubmatch(line); len(m) == 3 {
					if m[1] != "" {
						cur.trustedHash = m[1]
					} else {
						cur.trustedHash = m[2]
					}
				}
			}
			cur.lines = append(cur.lines, line)
		}
		flushSec()

		// Identify destination keys that will actually receive a shifted user approval block.
		overwrittenDestKeys := make(map[string]bool)
		for _, sec := range sections {
			if !sec.isHookState {
				continue
			}
			if target, ok := renameMap[sec.normKey]; ok {
				if origSrc, _, splitOK := splitCodexTrustKey(sec.rawKey); splitOK {
					destNorm := normalizeCodexTrustKey(fmt.Sprintf("%s:%s:%d:%d", origSrc, target.label, target.newGrp, target.handler))
					overwrittenDestKeys[destNorm] = true
				}
			}
		}

		changed := false
		var outLines []string
		for _, sec := range sections {
			if sec.isHookState {
				// Drop retired Gorca approval blocks and any destination slot overwritten by a shifted block.
				if wantHash, isRemoved := removedHashByKey[sec.normKey]; (isRemoved && sec.trustedHash == wantHash) || overwrittenDestKeys[sec.normKey] {
					changed = true
					continue
				}
				if target, ok := renameMap[sec.normKey]; ok {
					if origSrc, _, splitOK := splitCodexTrustKey(sec.rawKey); splitOK {
						newKey := fmt.Sprintf("%s:%s:%d:%d", origSrc, target.label, target.newGrp, target.handler)
						if sec.wasBasic {
							sec.lines[0] = sec.prefix + `"` + escapeTomlBasicKey(newKey) + `"` + sec.suffix
						} else {
							sec.lines[0] = sec.prefix + `'` + newKey + `'` + sec.suffix
						}
						changed = true
					}
				}
			}
			outLines = append(outLines, sec.lines...)
		}
		if !changed {
			return previous, false, nil
		}
		sep := "\n"
		if useCRLF {
			sep = "\r\n"
		}
		return []byte(strings.Join(outLines, sep)), true, nil
	})
}

// InspectCodexStatus reports `not_installed`, `unsupported`, `approval_required`, `ready`,
// `disabled`, or `error` for Codex without modifying any files on disk.
func InspectCodexStatus(homeDir, goos string, enabled bool) ProviderStatus {
	hooksPath := codexHooksJSONPath(homeDir)
	st, ok := inspectProviderPreflight(ProviderCodex, homeDir, hooksPath, enabled)
	if !ok {
		return st
	}
	if okArt, detail := inspectManagedRegularArtifact(
		codexManagedScriptPath(homeDir, goos),
		managedScriptMarker,
		"GOrca Codex hook script is not installed yet.",
		"Refused customized Codex hook script; revert or remove it manually.",
	); !okArt {
		st.State = "error"
		st.Detail = detail
		return st
	}

	rawHooks, err := os.ReadFile(hooksPath)
	if err != nil {
		st.State = "error"
		st.Detail = "Codex hooks.json has not been configured yet."
		return st
	}
	var parsed struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type          string `json:"type"`
				Command       string `json:"command"`
				Timeout       int    `json:"timeout"`
				StatusMessage string `json:"statusMessage"`
				Async         bool   `json:"async"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if json.Unmarshal(rawHooks, &parsed) != nil {
		st.State = "error"
		st.Detail = "Could not parse Codex hooks.json."
		return st
	}

	expectedCmd := BuildCodexHookCommand(goos)
	var slots []codexHookSlot
	var missing []string
	for _, spec := range codexManagedEvents {
		found := false
		for gIdx, grp := range parsed.Hooks[spec.Name] {
			for hIdx, h := range grp.Hooks {
				if h.Command == expectedCmd && grp.Matcher == "" {
					slots = append(slots, codexHookSlot{
						EventName:    spec.Name,
						EventLabel:   spec.Label,
						GroupIndex:   gIdx,
						HandlerIndex: hIdx,
						Command:      h.Command,
						Timeout:      h.Timeout,
						StatusMsg:    h.StatusMessage,
					})
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if !found {
			missing = append(missing, spec.Name)
		}
	}
	if len(missing) > 0 {
		st.State = "error"
		st.Detail = "Missing GOrca Codex hook entries: " + strings.Join(missing, ", ")
		return st
	}

	approvals := ReadCodexHookApprovals(codexConfigTomlPath(homeDir))
	srcPaths := codexCandidateSourcePaths(hooksPath)
	var unapproved []string
	for _, slot := range slots {
		wantHash := ComputeCodexTrustedHash(slot.EventLabel, slot.Command, slot.StatusMsg, slot.Timeout, false, "")
		approved := false
		for _, sp := range srcPaths {
			key := normalizeCodexTrustKey(fmt.Sprintf("%s:%s:%d:%d", sp, slot.EventLabel, slot.GroupIndex, slot.HandlerIndex))
			if app, ok := approvals[key]; ok && app.Enabled && app.TrustedHash == wantHash {
				approved = true
				break
			}
		}
		if !approved {
			unapproved = append(unapproved, slot.EventName)
		}
	}
	if len(unapproved) > 0 {
		st.State = "approval_required"
		st.Detail = "Launch Codex and approve GOrca's hook prompt to finish setup."
		return st
	}

	st.State = "ready"
	return st
}
