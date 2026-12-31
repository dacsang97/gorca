package orcadserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	MaxOrcaYAMLBytes            = 256 * 1024
	DefaultOrcaSetupTimeoutSecs = 300
	EmptyOrcaHookContentHash    = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

var automationSlugUnsafeRe = regexp.MustCompile(`[^a-z0-9]+`)

type OrcaDefaultTabTemplate struct {
	Title   string `json:"title,omitempty"`
	Color   string `json:"color,omitempty"`
	Command string `json:"command,omitempty"`
}

type OrcaYAMLScripts struct {
	Setup   string `json:"setup,omitempty"`
	Archive string `json:"archive,omitempty"`
}

type OrcaYAMLHooks struct {
	Scripts                 OrcaYAMLScripts          `json:"scripts"`
	SetupAgentStartupPolicy string                   `json:"setupAgentStartupPolicy,omitempty"`
	IssueCommand            string                   `json:"issueCommand,omitempty"`
	DefaultTabs             []OrcaDefaultTabTemplate `json:"defaultTabs,omitempty"`
}

// HashOrcaHookTrustContent returns `sha256(strings.TrimSpace(content))` hex digest,
// matching Orca's `hashOrcaHookContent` (`sha256(content.trim())`).
func HashOrcaHookTrustContent(content string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(content)))
	return hex.EncodeToString(sum[:])
}

// GetOrcaSetupTrustContent builds the exact string covered by Orca's `setupTrustHash`:
// `scripts.setup.trim()` joined with `\n\n` and `# defaultTabs[i] <title>\n<command>` entries (`orca-hook-setup-config.ts:10-33`).
func GetOrcaSetupTrustContent(hooks *OrcaYAMLHooks) string {
	if hooks == nil {
		return ""
	}
	var parts []string
	if setup := strings.TrimSpace(hooks.Scripts.Setup); setup != "" {
		parts = append(parts, setup)
	}
	for idx, tab := range hooks.DefaultTabs {
		cmd := strings.TrimSpace(tab.Command)
		if cmd == "" {
			continue
		}
		label := ""
		if strings.TrimSpace(tab.Title) != "" {
			label = " " + strings.TrimSpace(tab.Title)
		}
		parts = append(parts, fmt.Sprintf("# defaultTabs[%d]%s\n%s", idx+1, label, cmd))
	}
	return strings.Join(parts, "\n\n")
}

func (h *OrcaYAMLHooks) empty() bool {
	return h.Scripts.Setup == "" && h.Scripts.Archive == "" && h.IssueCommand == "" &&
		len(h.DefaultTabs) == 0 && h.SetupAgentStartupPolicy == ""
}

// ParseOrcaYAML parses `orca.yaml` (supporting both JSON-subset YAML and standard indented YAML scalars,
// block scalars `|` / `>`, and `defaultTabs` sequence items) in pure Go with zero external YAML packages.
func ParseOrcaYAML(content string) *OrcaYAMLHooks {
	if len(content) == 0 || len(content) > MaxOrcaYAMLBytes {
		return nil
	}
	// Fast path: JSON-formatted YAML
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "{") {
		var parsed OrcaYAMLHooks
		if json.Unmarshal([]byte(trimmed), &parsed) == nil {
			parsed.Scripts.Setup = strings.TrimSpace(parsed.Scripts.Setup)
			parsed.Scripts.Archive = strings.TrimSpace(parsed.Scripts.Archive)
			parsed.IssueCommand = strings.TrimSpace(parsed.IssueCommand)
			if parsed.empty() {
				return nil
			}
			return &parsed
		}
	}

	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var hooks OrcaYAMLHooks
	section := ""
	var curTab *OrcaDefaultTabTemplate
	flushTab := func() {
		if curTab != nil {
			curTab.Title = strings.TrimSpace(curTab.Title)
			curTab.Command = strings.TrimSpace(curTab.Command)
			curTab.Color = strings.TrimSpace(curTab.Color)
			if curTab.Title != "" || curTab.Command != "" || curTab.Color != "" {
				hooks.DefaultTabs = append(hooks.DefaultTabs, *curTab)
			}
			curTab = nil
		}
	}

	readScalarOrBlock := func(startIdx, parentIndent int, rawVal string) (string, int) {
		val := stripYAMLInlineComment(rawVal)
		if val == "|" || val == "|-" || val == "|+" || val == ">" || val == ">-" || val == ">+" {
			fold := strings.HasPrefix(val, ">")
			var blockLines []string
			blockIndent := -1
			idx := startIdx + 1
			for idx < len(lines) {
				ln := lines[idx]
				if strings.TrimSpace(ln) == "" {
					blockLines = append(blockLines, "")
					idx++
					continue
				}
				ind := countLeadingSpaces(ln)
				if ind <= parentIndent {
					break
				}
				if blockIndent < 0 {
					blockIndent = ind
				}
				cut := min(blockIndent, len(ln))
				blockLines = append(blockLines, ln[cut:])
				idx++
			}
			sep := "\n"
			if fold {
				sep = " "
			}
			return strings.TrimSpace(strings.Join(blockLines, sep)), idx - 1
		}
		return strings.TrimSpace(unquoteYAMLScalar(val)), startIdx
	}

	for i := 0; i < len(lines); i++ {
		ln := lines[i]
		trimmedLn := strings.TrimSpace(ln)
		if trimmedLn == "" || strings.HasPrefix(trimmedLn, "#") || trimmedLn == "---" || trimmedLn == "..." {
			continue
		}
		indent := countLeadingSpaces(ln)
		if indent == 0 {
			flushTab()
			key, rest, ok := cutYAMLKeyValue(trimmedLn)
			if !ok {
				section = ""
				continue
			}
			switch key {
			case "scripts", "defaultTabs":
				section = key
			case "setupAgentStartupPolicy":
				section = ""
				v, nextIdx := readScalarOrBlock(i, 0, rest)
				i = nextIdx
				if v == "start-immediately" || v == "wait-for-setup" {
					hooks.SetupAgentStartupPolicy = v
				}
			case "issueCommand":
				section = ""
				hooks.IssueCommand, i = readScalarOrBlock(i, 0, rest)
			default:
				section = ""
			}
			continue
		}

		switch section {
		case "scripts":
			key, rest, ok := cutYAMLKeyValue(trimmedLn)
			if !ok {
				continue
			}
			switch key {
			case "setup":
				hooks.Scripts.Setup, i = readScalarOrBlock(i, indent, rest)
			case "archive":
				hooks.Scripts.Archive, i = readScalarOrBlock(i, indent, rest)
			}
		case "defaultTabs":
			itemText := trimmedLn
			itemIndent := indent
			if strings.HasPrefix(itemText, "-") {
				flushTab()
				curTab = &OrcaDefaultTabTemplate{}
				itemText = strings.TrimSpace(strings.TrimPrefix(itemText, "-"))
				itemIndent = indent + 2
				if itemText == "" {
					continue
				}
			}
			if curTab == nil {
				continue
			}
			key, rest, ok := cutYAMLKeyValue(itemText)
			if !ok {
				continue
			}
			switch key {
			case "title":
				curTab.Title, i = readScalarOrBlock(i, itemIndent, rest)
			case "command":
				curTab.Command, i = readScalarOrBlock(i, itemIndent, rest)
			case "color":
				curTab.Color, i = readScalarOrBlock(i, itemIndent, rest)
			}
		}
	}
	flushTab()

	if hooks.empty() {
		return nil
	}
	return &hooks
}

func countLeadingSpaces(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			n++
		} else if s[i] == '\t' {
			n += 2
		} else {
			break
		}
	}
	return n
}

func cutYAMLKeyValue(s string) (string, string, bool) {
	colon := strings.IndexByte(s, ':')
	if colon <= 0 {
		return "", "", false
	}
	key := strings.TrimSpace(s[:colon])
	rest := strings.TrimSpace(s[colon+1:])
	return key, rest, key != ""
}

func stripYAMLInlineComment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if s[0] == '"' || s[0] == '\'' {
		return s
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimSpace(s[:i])
		}
	}
	return s
}

func unquoteYAMLScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
		return s[1 : len(s)-1]
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

// ReadOrcaHooksForRepoOrRef reports an inspection failure separately from an
// absent configuration. A selected Git ref must never fall back to the checkout.
func ReadOrcaHooksForRepoOrRef(ctx context.Context, repo orcarpc.RepoInfo, baseBranch string) (*OrcaYAMLHooks, bool, string, string, error) {
	if !isLocalRepo(repo) || repo.Path == "" {
		return nil, false, "", "", nil
	}
	var raw []byte
	if ref := strings.TrimSpace(baseBranch); ref != "" && repo.Kind != "folder" {
		if !isSafeGitRefOrArg(ref) {
			return nil, false, "", "", errors.New("Invalid base branch for setup inspection.")
		}
		inspect := func(base string) ([]byte, error) {
			entry, _, err := runGitCommand(ctx, repo.Path, 5*time.Second, "ls-tree", "-l", "--full-tree", base, "--", "orca.yaml")
			return entry, err
		}
		entry, err := inspect(ref)
		if err != nil && isValidGitBranchName(ref) && !strings.HasPrefix(ref, "refs/") {
			// Provisioning also accepts a short branch that exists only on a remote.
			if base, resolveErr := resolveWorktreeStartPoint(ctx, repo.Path, ref); resolveErr == nil && base != ref && isSafeGitRefOrArg(base) {
				entry, err = inspect(base)
			}
		}
		if err != nil {
			return nil, false, "", "", errors.New("Could not inspect orca.yaml at the selected base branch.")
		}
		fields := strings.Fields(string(entry))
		if len(fields) == 0 {
			return nil, false, "", EmptyOrcaHookContentHash, nil
		}
		if len(fields) != 5 || (fields[0] != "100644" && fields[0] != "100755") {
			return nil, false, "", "", errors.New("orca.yaml at the selected base branch is not a regular file.")
		}
		if size, sizeErr := strconv.Atoi(fields[3]); sizeErr != nil || size > MaxOrcaYAMLBytes {
			return nil, false, "", "", errors.New("orca.yaml exceeds the maximum setup configuration size.")
		}
		raw, _, err = runGitCommand(ctx, repo.Path, 5*time.Second, "cat-file", "blob", fields[2])
		if err != nil {
			return nil, false, "", "", errors.New("Could not read orca.yaml at the selected base branch.")
		}
	} else {
		yamlPath := filepath.Join(repo.Path, "orca.yaml")
		st, statErr := os.Stat(yamlPath)
		switch {
		case errors.Is(statErr, os.ErrNotExist):
			return nil, false, "", EmptyOrcaHookContentHash, nil
		case statErr != nil || !st.Mode().IsRegular():
			return nil, false, "", "", errors.New("Could not inspect orca.yaml.")
		case st.Size() > MaxOrcaYAMLBytes:
			return nil, false, "", "", errors.New("orca.yaml exceeds the maximum setup configuration size.")
		default:
			var err error
			raw, err = os.ReadFile(yamlPath)
			if err != nil {
				return nil, false, "", "", errors.New("Could not read orca.yaml.")
			}
		}
	}
	hooks := ParseOrcaYAML(string(raw))
	trustContent := GetOrcaSetupTrustContent(hooks)
	return hooks, true, trustContent, HashOrcaHookTrustContent(trustContent), nil
}

func buildRepoHooksPayload(ctx context.Context, repo orcarpc.RepoInfo, baseBranch string) map[string]any {
	hooks, hasFile, trustContent, trustHash, err := ReadOrcaHooksForRepoOrRef(ctx, repo, baseBranch)
	var parseError string
	if err != nil {
		parseError = err.Error()
	}
	var source any
	if hasFile {
		source = "orca.yaml"
	}
	var setupConfig any
	var setupTrust any
	if trustContent != "" {
		kind := "setup"
		hasSetup := hooks != nil && hooks.Scripts.Setup != ""
		hasTabs := false
		if hooks != nil {
			for _, t := range hooks.DefaultTabs {
				if strings.TrimSpace(t.Command) != "" {
					hasTabs = true
					break
				}
			}
		}
		if hasSetup && hasTabs {
			kind = "setup-and-default-tabs"
		} else if hasTabs {
			kind = "default-tabs"
		}
		setupConfig = map[string]any{
			"source":  "yaml",
			"command": trustContent,
			"kind":    kind,
		}
		setupTrust = map[string]any{
			"contentHash":   trustHash,
			"scriptContent": trustContent,
		}
	}
	var archiveTrust any
	if hooks != nil && hooks.Scripts.Archive != "" {
		at := map[string]any{
			"contentHash":   HashOrcaHookTrustContent(hooks.Scripts.Archive),
			"scriptContent": hooks.Scripts.Archive,
		}
		if repo.Kind == "folder" {
			at["sharedFolder"] = repo.Path
		}
		archiveTrust = at
	}
	var hooksVal any
	if hooks != nil {
		hooksVal = hooks
	}
	return map[string]any{
		"hasHooksFile":   hasFile,
		"hooks":          hooksVal,
		"setupRunPolicy": "ask",
		"source":         source,
		"setupConfig":    setupConfig,
		"setupTrust":     setupTrust,
		"archiveTrust":   archiveTrust,
		"trusted":        false,
		"parseError":     parseError,
	}
}

type provisionedAutomationWorkspace struct {
	Worktree            orcarpc.WorktreeInfo
	CreatedBaseOID      string
	SetupSkippedReason  string
	SetupSkippedContent *SetupTrustMismatch
	SetupError          string
}

func automationBranchSlug(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	slug := strings.Trim(automationSlugUnsafeRe.ReplaceAllString(lower, "-"), "-")
	if slug == "" {
		slug = "task"
	}
	if len(slug) > 28 {
		slug = strings.TrimRight(slug[:28], "-")
	}
	if slug == "" {
		slug = "task"
	}
	return slug
}

// ProvisionAutomationWorkspace resolves an `existing` workspace (waking sleeping terminals if needed)
// or creates a collision-free `new_per_run` git worktree (`auto-<slug>-<YYYYMMDDTHHMMSS>-r<runNumber>`)
// strictly from `baseBranch` (never hijacking a pre-existing local branch), records `createdBaseOid` + `automationProvenance`,
// and enforces fail-closed `orca.yaml` `setupTrustHash` verification before running `scripts.setup`.
func (svc *AutomationService) ProvisionAutomationWorkspace(
	ctx context.Context,
	profileID string,
	auto Automation,
	run AutomationRun,
) (provisionedAutomationWorkspace, string, error) {
	var out provisionedAutomationWorkspace

	if auto.WorkspaceMode == "existing" {
		wsSel := ""
		if auto.WorkspaceID != nil {
			wsSel = *auto.WorkspaceID
		}
		if wsSel == "" {
			repoID := auto.RunRepoID()
			for _, r := range svc.s.catalog.currentRepos() {
				if r.ID == repoID && isLocalRepo(r) {
					wsSel = r.ID + "::" + r.Path
					break
				}
			}
		}
		if wsSel == "" {
			return out, "skipped_unavailable", errors.New("Automation target workspace is missing.")
		}
		wt, rpcErr := svc.s.catalog.resolveWorktree(ctx, wsSel)
		if rpcErr != nil {
			return out, "skipped_unavailable", errors.New(rpcErr.Message)
		}
		if st, statErr := os.Stat(wt.Path); statErr != nil || !st.IsDir() {
			return out, "skipped_unavailable", fmt.Errorf("Target workspace directory %q is unavailable.", wt.Path)
		}
		if svc.s.terminal != nil {
			if sleeping, sErr := svc.s.terminal.hasSleepingWorkspace(wt.ID); sErr == nil && sleeping {
				if wErr := svc.s.wakeWorkspaceTerminals(ctx, wt.ID); wErr != nil {
					return out, "dispatch_failed", errors.New(wErr.Message)
				}
			}
		}
		out.Worktree = wt
		return out, "", nil
	}

	// `new_per_run` mode
	repoID := auto.RunRepoID()
	repo, found := svc.s.catalog.findLocalRepo("id:" + repoID)
	if !found || !isLocalRepo(repo) {
		return out, "skipped_unavailable", errors.New("Target repository is unavailable on this host.")
	}
	if repo.Kind == "folder" {
		return out, "dispatch_failed", errors.New("Folder projects do not support new_per_run worktrees.")
	}
	if st, statErr := os.Stat(repo.Path); statErr != nil || !st.IsDir() {
		return out, "skipped_unavailable", fmt.Errorf("Target repository directory %q is unavailable.", repo.Path)
	}

	ts := time.UnixMilli(max(run.CreatedAt, time.Now().UnixMilli())).UTC().Format("20060102T150405")
	runNum := max(run.RunNumber, 1)
	slug := automationBranchSlug(auto.Name)
	baseBranchName := fmt.Sprintf("auto-%s-%s-r%d", slug, ts, runNum)

	var branch, wtPath string
	for attempt := 0; attempt < 16; attempt++ {
		candBranch := baseBranchName
		if attempt > 0 {
			candBranch = fmt.Sprintf("%s-%d", baseBranchName, attempt+1)
		}
		candPath := filepath.Join(filepath.Dir(repo.Path), filepath.Base(repo.Path)+"-"+strings.ReplaceAll(candBranch, "/", "-"))
		if _, statErr := os.Stat(candPath); statErr == nil {
			continue
		}
		// Ensure we NEVER reuse/hijack a pre-existing local branch of the same name!
		if _, _, refErr := runGitCommand(ctx, repo.Path, 5*time.Second, "show-ref", "--verify", "--quiet", "refs/heads/"+candBranch); refErr == nil {
			continue
		}
		branch = candBranch
		wtPath = candPath
		break
	}
	if branch == "" || wtPath == "" {
		return out, "dispatch_failed", errors.New("Could not allocate a collision-free automation worktree name.")
	}

	gitArgs := []string{"worktree", "add", "-b", branch, wtPath, "--end-of-options"}
	if auto.BaseBranch != nil && strings.TrimSpace(*auto.BaseBranch) != "" {
		vb, bErr := ValidateAutomationBaseBranch(ctx, *auto.BaseBranch)
		if bErr != nil {
			return out, "dispatch_failed", bErr
		}
		base, err := resolveWorktreeStartPoint(ctx, repo.Path, vb)
		if err != nil {
			return out, "dispatch_failed", err
		}
		gitArgs = append(gitArgs, base)
	}
	if _, stderr, err := runGitCommand(ctx, repo.Path, 45*time.Second, gitArgs...); err != nil {
		return out, "dispatch_failed", fmt.Errorf("Failed to create automation worktree: %s", firstNonempty(strings.TrimSpace(string(stderr)), err.Error()))
	}

	normPath := wtPath
	if resolved, rErr := filepath.EvalSymlinks(wtPath); rErr == nil {
		normPath = resolved
	}
	invalidateWorktreeCache(repo.Path)

	headOut, _, hErr := runGitCommand(ctx, normPath, 5*time.Second, "rev-parse", "HEAD")
	createdBaseOID := strings.TrimSpace(string(headOut))
	if hErr != nil || !isHexGitOID(createdBaseOID) {
		createdBaseOID = ""
	}
	out.CreatedBaseOID = createdBaseOID

	wtInfo := orcarpc.WorktreeInfo{
		ID:                  repo.ID + "::" + normPath,
		RepoID:              repo.ID,
		RepoName:            repo.Label(),
		Name:                branch,
		DisplayName:         branch,
		Branch:              branch,
		Path:                normPath,
		HostID:              "local",
		CreatedByAutomation: true,
		AutomationID:        auto.ID,
	}
	if listed, lErr := svc.s.catalog.worktreeList(ctx, mustJSON(map[string]string{"repo": "id:" + repo.ID})); lErr == nil {
		for _, row := range listed.(worktreeList).Worktrees {
			if workspace.PathsEqual(row.Path, normPath) || workspace.PathsEqual(row.Path, wtPath) {
				wtInfo = row
				wtInfo.CreatedByAutomation = true
				wtInfo.AutomationID = auto.ID
				break
			}
		}
	}

	// Keep letters omitted by the branch slug visible in the workspace card.
	useRunTitle := strings.ContainsFunc(auto.Name, func(r rune) bool {
		return r > unicode.MaxASCII && unicode.IsLetter(r)
	})
	if useRunTitle {
		wtInfo.DisplayName = firstNonempty(run.Title, fmt.Sprintf("%s #%d", auto.Name, runNum))
	}

	// Persist Orca-compatible `automationProvenance` (including `createdBaseOid` for Phase 4's 6-gate pruner!) in `worktreeMeta`.
	store := svc.s.catalog.currentStore()
	if store != nil {
		nowMS := time.Now().UnixMilli()
		prov := profile.AutomationProvenance{
			Kind:                       "created-by-automation",
			AutomationID:               auto.ID,
			AutomationNameSnapshot:     truncateRunes(auto.Name, 1024),
			AutomationRunID:            run.ID,
			AutomationRunTitleSnapshot: truncateRunes(run.Title, 1024),
			CreatedAt:                  nowMS,
			CreatedBaseOID:             createdBaseOID,
			ExecutionTargetType:        firstNonempty(auto.ExecutionTargetType, "local"),
			ExecutionTargetID:          firstNonempty(auto.ExecutionTargetID, "local"),
			ProjectID:                  firstNonempty(auto.ProjectID, repo.ID),
			RepoID:                     repo.ID,
			HostID:                     "local",
		}
		_, _ = store.MutateDomainsForProfile(ctx, profileID, []string{"worktreeMeta"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
			metaMap := make(map[string]map[string]json.RawMessage)
			if len(cur["worktreeMeta"]) > 0 {
				_ = json.Unmarshal(cur["worktreeMeta"], &metaMap)
			}
			entry := metaMap[wtInfo.ID]
			if entry == nil {
				entry = map[string]json.RawMessage{
					"displayName": mustJSON(wtInfo.DisplayName),
					"comment":     json.RawMessage(`""`),
					"isArchived":  json.RawMessage(`false`),
					"isUnread":    json.RawMessage(`false`),
					"isPinned":    json.RawMessage(`false`),
					"sortOrder":   json.RawMessage(`0`),
				}
			}
			if useRunTitle {
				entry["displayName"] = mustJSON(wtInfo.DisplayName)
			}
			entry["createdAt"] = mustJSON(nowMS)
			entry["orcaCreatedAt"] = mustJSON(nowMS)
			entry["orcaCreationSource"] = mustJSON("automation")
			entry["automationProvenance"] = mustJSON(prov)
			metaMap[wtInfo.ID] = entry
			enc, mErr := json.Marshal(metaMap)
			return map[string]json.RawMessage{"worktreeMeta": enc}, mErr
		})
	}
	svc.s.emitWorktreesChanged(repo.ID)
	out.Worktree = wtInfo

	// Fail-closed `orca.yaml` `setupTrustHash` check on the checked-out worktree!
	out.SetupSkippedReason, out.SetupSkippedContent, out.SetupError = svc.evaluateAndRunWorktreeSetup(ctx, auto, normPath)
	return out, "", nil
}

func (svc *AutomationService) evaluateAndRunWorktreeSetup(
	ctx context.Context,
	auto Automation,
	wtPath string,
) (skippedReason string, skippedContent *SetupTrustMismatch, setupErr string) {
	if auto.SetupDecision != "run" {
		return "", nil, ""
	}
	yamlPath := filepath.Join(wtPath, "orca.yaml")
	st, err := os.Stat(yamlPath)
	if err != nil || !st.Mode().IsRegular() {
		return "", nil, ""
	}
	if st.Size() > MaxOrcaYAMLBytes {
		return "setup-changed", &SetupTrustMismatch{
			Content:   "(orca.yaml exceeds maximum size limit)",
			TrustHash: "",
		}, ""
	}
	rawBytes, err := os.ReadFile(yamlPath)
	if err != nil {
		return "", nil, ""
	}
	hooks := ParseOrcaYAML(string(rawBytes))
	trustContent := GetOrcaSetupTrustContent(hooks)
	if strings.TrimSpace(trustContent) == "" {
		return "", nil, ""
	}
	computedHash := HashOrcaHookTrustContent(trustContent)
	approvedHash := strings.TrimSpace(auto.SetupTrustHash)

	// FAIL CLOSED when `setupTrustHash` is empty or does not match the checked-out branch's `orca.yaml` digest!
	if approvedHash == "" || !strings.EqualFold(approvedHash, computedHash) {
		return "setup-changed", &SetupTrustMismatch{
			SetupScript: strings.TrimSpace(hooks.Scripts.Setup),
			Content:     trustContent,
			TrustHash:   computedHash,
		}, ""
	}

	setupScript := strings.TrimSpace(hooks.Scripts.Setup)
	if setupScript == "" {
		return "", nil, ""
	}
	res := RunAutomationPrecheck(ctx, svc.s, AutomationPrecheck{
		Command:        setupScript,
		TimeoutSeconds: DefaultOrcaSetupTimeoutSecs,
	}, wtPath)
	if res.TimedOut {
		return "", nil, fmt.Sprintf("orca.yaml setup script timed out after %ds.", DefaultOrcaSetupTimeoutSecs)
	}
	if res.Error != nil {
		return "", nil, fmt.Sprintf("orca.yaml setup script failed: %s", *res.Error)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		code := -1
		if res.ExitCode != nil {
			code = *res.ExitCode
		}
		detail := strings.TrimSpace(firstNonempty(res.Stderr, res.Stdout))
		if detail != "" {
			detail, _ = SliceUTF16CodeUnits(detail, 500)
			return "", nil, fmt.Sprintf("orca.yaml setup script exited with code %d: %s", code, detail)
		}
		return "", nil, fmt.Sprintf("orca.yaml setup script exited with code %d.", code)
	}
	return "", nil, ""
}

func isHexGitOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}
