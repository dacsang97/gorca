package orcadserver

// Bots: the record list in the profile `bots` domain (Orca's format: an array of bot records),
// each bot homed in <profile>/bots/<folder>, a folder workspace in a "Bots" project group.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
)

// botsEnabledSettingKey is GOrca's own switch, off until bots can run end to end. Orca's
// `botsEnabled` (on by default there) is not reused, so an imported Orca profile does not turn
// half-built bots on.
const botsEnabledSettingKey = "gorcaBotsEnabled"

const (
	botNameMaxLength  = 64
	unnamedBotName    = "New bot"
	botsGroupName     = "Bots"
	botStatusImported = "imported"
)

// botAgents are the agents a GOrca bot can run on: the ones GOrca's structured sessions support.
var botAgents = []string{"claude", "codex", "omp"}

// botPermissionModesByAgent is the one table of permission modes each bot agent offers.
// The first entry is the default (Ask for approval). fullAccess stays off omp: an omp bot always
// asks for every tool call (agent_sessions_omp.go), and codex bot chats keep their workspace
// sandbox until that launch path grows a full-access mode.
var botPermissionModesByAgent = map[string][]string{
	"claude": {"default", "acceptEdits", "plan", "fullAccess"},
	"codex":  {"default", "acceptEdits", "plan"},
	"omp":    {"default", "acceptEdits", "plan"},
}

// botPermissionModesFor returns a copy of the modes agent offers, or nil for an unknown agent.
func botPermissionModesFor(agent string) []string {
	modes, ok := botPermissionModesByAgent[agent]
	if !ok {
		return nil
	}
	return append([]string(nil), modes...)
}

// validBotPermissionModeFor reports whether agent offers mode for a bot.
func validBotPermissionModeFor(agent, mode string) bool {
	for _, m := range botPermissionModesByAgent[agent] {
		if m == mode {
			return true
		}
	}
	return false
}

// botPermissionModesText is "default, acceptEdits, plan" for error messages, listing every mode
// any bot agent may use.
func botPermissionModesText() string {
	seen := map[string]bool{}
	var all []string
	for _, agent := range botAgents {
		for _, m := range botPermissionModesByAgent[agent] {
			if !seen[m] {
				seen[m] = true
				all = append(all, m)
			}
		}
	}
	return strings.Join(all[:len(all)-1], ", ") + " or " + all[len(all)-1]
}

type botRecord = map[string]any

type botDomains struct {
	Bots             []botRecord
	FolderWorkspaces []map[string]any
	ProjectGroups    []map[string]any
}

var errBotsStoreUnavailable = errors.New("profile store is not ready")

func botString(b botRecord, key string) string {
	if s, ok := b[key].(string); ok {
		return s
	}
	return ""
}

func decodeBotList(raw json.RawMessage) []botRecord {
	if len(raw) == 0 {
		return nil
	}
	var list []botRecord
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	// Earlier GOrca builds saved {"bots":[...]}.
	var wrapped struct {
		Bots []botRecord `json:"bots"`
	}
	if json.Unmarshal(raw, &wrapped) == nil {
		return wrapped.Bots
	}
	return nil
}

func decodeRecordList(raw json.RawMessage) []map[string]any {
	var list []map[string]any
	_ = json.Unmarshal(raw, &list)
	return list
}

// botsRoot is <profileRoot>/bots for the active profile. Never Orca's ~/.orca/bots.
func (s *runtimeServer) botsRoot() (string, error) {
	if s != nil {
		registerBotAccessServer(s)
	}
	store := s.catalog.currentStore()
	if store == nil {
		return "", errBotsStoreUnavailable
	}
	id := store.ActiveProfileID()
	if id == "" || !isValidSafeIdentifier(id) {
		return "", errBotsStoreUnavailable
	}
	return filepath.Join(store.Root(), "profiles", id, "bots"), nil
}

// botFollowUpsSettingKey is Orca's global bot follow-up preference in the profile settings domain:
// "steer" (the default, absent) joins a busy bot's running turn; "queue" waits for it to end.
const botFollowUpsSettingKey = "botFollowUps"

// botQueueFollowUps reports whether the "Queue follow-ups while a bot works" setting is on.
func (s *runtimeServer) botQueueFollowUps(ctx context.Context) bool {
	store := s.catalog.currentStore()
	if store == nil {
		return false
	}
	raw, err := store.ReadRawDomain(ctx, "settings")
	if err != nil || len(raw) == 0 {
		return false
	}
	var settings map[string]json.RawMessage
	if json.Unmarshal(raw, &settings) != nil {
		return false
	}
	var mode string
	_ = json.Unmarshal(settings[botFollowUpsSettingKey], &mode)
	return mode == "queue"
}

func (s *runtimeServer) botsEnabled(ctx context.Context) bool {
	store := s.catalog.currentStore()
	if store == nil {
		return false
	}
	raw, err := store.ReadRawDomain(ctx, "settings")
	if err != nil || len(raw) == 0 {
		return false
	}
	var settings map[string]json.RawMessage
	if json.Unmarshal(raw, &settings) != nil {
		return false
	}
	var on bool
	_ = json.Unmarshal(settings[botsEnabledSettingKey], &on)
	return on
}

func (s *runtimeServer) readBots(ctx context.Context) ([]botRecord, error) {
	store := s.catalog.currentStore()
	if store == nil {
		return nil, errBotsStoreUnavailable
	}
	raw, err := store.ReadRawDomain(ctx, "bots")
	if err != nil {
		return nil, err
	}
	return decodeBotList(raw), nil
}

// mutateBotDomains reads the bots, folder workspaces and project groups, lets fn change them and
// writes the three back in one store transaction. Callers hold s.botsMu.
func (s *runtimeServer) mutateBotDomains(ctx context.Context, fn func(d *botDomains) error) error {
	return s.mutateBotDomainsWithSchedules(ctx, nil, fn)
}

// mutateBotDomainsWithSchedules adds a new bot's disabled schedules in the same transaction.
func (s *runtimeServer) mutateBotDomainsWithSchedules(ctx context.Context, schedules []Automation, fn func(d *botDomains) error) error {
	store := s.catalog.currentStore()
	if store == nil {
		return errBotsStoreUnavailable
	}
	domains := []string{"bots", "folderWorkspaces", "projectGroups"}
	if len(schedules) > 0 {
		domains = append(domains, "automations", "automationRuns")
	}
	_, err := store.MutateDomains(ctx, domains, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		d := &botDomains{
			Bots:             decodeBotList(cur["bots"]),
			FolderWorkspaces: decodeRecordList(cur["folderWorkspaces"]),
			ProjectGroups:    decodeRecordList(cur["projectGroups"]),
		}
		if err := fn(d); err != nil {
			return nil, err
		}
		out := map[string]json.RawMessage{}
		for k, v := range map[string]any{"bots": d.Bots, "folderWorkspaces": d.FolderWorkspaces, "projectGroups": d.ProjectGroups} {
			if rv, ok := v.([]botRecord); ok && rv == nil {
				v = []botRecord{}
			}
			if rv, ok := v.([]map[string]any); ok && rv == nil {
				v = []map[string]any{}
			}
			b, mErr := json.Marshal(v)
			if mErr != nil {
				return nil, mErr
			}
			out[k] = b
		}
		if len(schedules) > 0 {
			updates, err := automationDomainMutation(true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
				return append(autos, schedules...), runs, true, false, nil
			})(cur)
			if err != nil {
				return nil, err
			}
			for domain, value := range updates {
				out[domain] = value
			}
		}
		return out, nil
	})
	return err
}

// ---------- names and folders ----------

var (
	botFolderUnsafe = regexp.MustCompile(`[^a-z0-9]+`)
	// Word boundaries inside a run of letters: "overLord", "v2Bot" and "HTTPServer".
	botFolderLowerUpper = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	botFolderAcronym    = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
)

// botFolderSlug is Orca's folder shape: words (split at camelCase boundaries) lowercased and
// joined by single dashes, so "OverLord" is "over-lord".
func botFolderSlug(name string) string {
	name = botFolderAcronym.ReplaceAllString(botFolderLowerUpper.ReplaceAllString(name, "$1-$2"), "$1-$2")
	slug := strings.Trim(botFolderUnsafe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(slug) > 48 {
		slug = strings.Trim(slug[:48], "-")
	}
	if slug == "" {
		slug = "bot"
	}
	return slug
}

func validateBotName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if len([]rune(name)) > botNameMaxLength {
		return "", fmt.Errorf("Bot names are at most %d characters", botNameMaxLength)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", errors.New("Bot names cannot contain control characters")
		}
	}
	return name, nil
}

// freeBotName is the requested name, or "New bot", "New bot 2"… when none was given.
func freeBotName(requested string, bots []botRecord) string {
	if strings.TrimSpace(requested) != "" {
		return strings.TrimSpace(requested)
	}
	used := map[string]bool{}
	for _, b := range bots {
		used[strings.ToLower(botString(b, "name"))] = true
	}
	name := unnamedBotName
	for n := 2; used[strings.ToLower(name)]; n++ {
		name = fmt.Sprintf("%s %d", unnamedBotName, n)
	}
	return name
}

func botNameTaken(bots []botRecord, name, exceptID string) bool {
	for _, b := range bots {
		if botString(b, "id") != exceptID && strings.EqualFold(botString(b, "name"), name) {
			return true
		}
	}
	return false
}

// botAgentsText is "claude, codex or omp".
func botAgentsText() string {
	return strings.Join(botAgents[:len(botAgents)-1], ", ") + " or " + botAgents[len(botAgents)-1]
}

func isBotAgent(agent string) bool {
	for _, a := range botAgents {
		if a == agent {
			return true
		}
	}
	return false
}

func findBot(bots []botRecord, id string) (int, botRecord) {
	for i, b := range bots {
		if botString(b, "id") == id {
			return i, b
		}
	}
	return -1, nil
}

func newBotID() string {
	u, _ := orcad.NewUUIDv4()
	return u
}

func nowMillis() int64 { return time.Now().UnixMilli() }

// ---------- the Bots project group and folder workspaces ----------

func ensureBotsProjectGroup(d *botDomains, botsRoot string) string {
	for _, g := range d.ProjectGroups {
		if p, ok := g["parentPath"].(string); ok && samePath(p, botsRoot) {
			return fmt.Sprint(g["id"])
		}
	}
	u, _ := orcad.NewUUIDv4()
	id := "pg_" + strings.ReplaceAll(u, "-", "")[:12]
	now := nowMillis()
	d.ProjectGroups = append(d.ProjectGroups, map[string]any{
		"id":          id,
		"name":        botsGroupName,
		"parentPath":  botsRoot,
		"createdFrom": "bots",
		"isCollapsed": true,
		"tabOrder":    0,
		"createdAt":   now,
		"updatedAt":   now,
	})
	return id
}

func folderWorkspaceByID(d *botDomains, id string) map[string]any {
	if id == "" {
		return nil
	}
	for _, fw := range d.FolderWorkspaces {
		if fmt.Sprint(fw["id"]) == id {
			return fw
		}
	}
	return nil
}

func removeFolderWorkspace(d *botDomains, id string) {
	kept := d.FolderWorkspaces[:0]
	for _, fw := range d.FolderWorkspaces {
		if fmt.Sprint(fw["id"]) != id {
			kept = append(kept, fw)
		}
	}
	d.FolderWorkspaces = kept
}

// botFolder is one folder workspace: its id and path.
type botFolder struct{ ID, Path string }

func foldersOfWorkspace(ws profile.Workspace) []botFolder {
	out := make([]botFolder, 0, len(ws.FolderWorkspaces))
	for _, fw := range ws.FolderWorkspaces {
		out = append(out, botFolder{ID: fw.ID, Path: fw.FolderPath})
	}
	return out
}

func foldersOfDomains(d *botDomains) []botFolder {
	out := make([]botFolder, 0, len(d.FolderWorkspaces))
	for _, fw := range d.FolderWorkspaces {
		p, _ := fw["folderPath"].(string)
		out = append(out, botFolder{ID: fmt.Sprint(fw["id"]), Path: p})
	}
	return out
}

// botHomeIn is the bot's home folder, when its folder workspace sits directly in botsRoot.
func botHomeIn(folders []botFolder, b botRecord, botsRoot string) (string, bool) {
	fwID := botString(b, "folderWorkspaceId")
	if fwID == "" {
		return "", false
	}
	for _, fw := range folders {
		if fw.ID == fwID {
			if pathWithinRoot(botsRoot, fw.Path) && filepath.Clean(filepath.Dir(fw.Path)) == filepath.Clean(botsRoot) {
				return fw.Path, true
			}
			return "", false
		}
	}
	return "", false
}

func botHomeFromWorkspace(ws profile.Workspace, b botRecord, botsRoot string) (string, bool) {
	return botHomeIn(foldersOfWorkspace(ws), b, botsRoot)
}

// botMadeByGOrca: GOrca stamps homeOrigin on every bot it creates or imports. Only records
// without it (Orca's, or an older GOrca stub's) are ever normalized to imported.
const botHomeOriginKey = "homeOrigin"

func botMadeByGOrca(b botRecord) bool { return botString(b, botHomeOriginKey) == "gorca" }

// botMarkerTrusted: Orca never writes homeOrigin, so a marked record is GOrca's unless it points
// somewhere else: a folder workspace that is not directly in the bots root, or a folder name that
// is not a plain slug. A marked record that points nowhere (its workspace and folder both gone) is
// still GOrca's, and reports home_missing.
func botMarkerTrusted(folders []botFolder, b botRecord, botsRoot string) bool {
	if !botMadeByGOrca(b) {
		return false
	}
	if folder := botString(b, "folder"); folder != "" && folder != botFolderSlug(folder) {
		return false
	}
	if fwID := botString(b, "folderWorkspaceId"); fwID != "" {
		for _, fw := range folders {
			if fw.ID == fwID {
				_, inRoot := botHomeIn(folders, b, botsRoot)
				return inRoot
			}
		}
	}
	return true
}

// botNeedsImportNormalization: no trusted GOrca marker and no home under the bots root.
func botNeedsImportNormalization(folders []botFolder, b botRecord, botsRoot string) bool {
	if botMarkerTrusted(folders, b, botsRoot) {
		return false
	}
	_, ok := botHomeIn(folders, b, botsRoot)
	return !ok
}

// botGlobalSettings reads Settings -> Bots choices from the profile's settings domain. All keys
// are GOrca's own (gorca prefix or botFollowUps) and absent keys keep the defaults.
func (s *runtimeServer) botGlobalSettings(ctx context.Context) map[string]any {
	out := map[string]any{
		"followUps":         false,
		"defaultPermission": "default",
		"defaultLookAround": false,
		"defaultTidyUp":     true,
		"hostMcp":           false,
	}
	store := s.catalog.currentStore()
	if store == nil {
		return out
	}
	raw, err := store.ReadRawDomain(ctx, "settings")
	if err != nil || len(raw) == 0 {
		return out
	}
	var settings map[string]any
	if json.Unmarshal(raw, &settings) != nil {
		return out
	}
	if v, _ := settings["botFollowUps"].(string); v == "queue" {
		out["followUps"] = true
	}
	if v, _ := settings["gorcaBotsDefaultPermission"].(string); v != "" {
		out["defaultPermission"] = v
	}
	if v, ok := settings["gorcaBotsDefaultLookAround"].(bool); ok {
		out["defaultLookAround"] = v
	}
	if v, ok := settings["gorcaBotsDefaultTidyUp"].(bool); ok {
		out["defaultTidyUp"] = v
	}
	if v, ok := settings["gorcaBotsHostMcp"].(bool); ok {
		out["hostMcp"] = v
	}
	return out
}
