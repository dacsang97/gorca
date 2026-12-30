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

// Local bots are enabled unless the profile explicitly opts out.
const botsEnabledSettingKey = "gorcaBotsEnabled"

const (
	botNameMaxLength  = 64
	unnamedBotName    = "New bot"
	botsGroupName     = "Bots"
	botStatusImported = "imported"
)

// botAgents are the agents a GOrca bot can run on: the ones GOrca's structured sessions support.
var botAgents = []string{"claude", "codex", "antigravity", "pi", "omp"}

type botRecord = map[string]any

type botDomains struct {
	Bots              []botRecord
	FolderWorkspaces  []map[string]any
	ProjectGroups     []map[string]any
	OfferDestinations botOfferDestinationRows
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

func (s *runtimeServer) botsEnabled(ctx context.Context) bool {
	on, _ := s.readBotsEnabled(ctx)
	return on
}

// readBotsEnabled is botsEnabled for a caller that must not take an unreadable setting for "off".
func (s *runtimeServer) readBotsEnabled(ctx context.Context) (bool, error) {
	store := s.catalog.currentStore()
	if store == nil {
		return false, nil
	}
	raw, err := store.ReadRawDomain(ctx, "settings")
	if err != nil {
		return false, err
	}
	if len(raw) == 0 {
		return true, nil
	}
	var settings map[string]json.RawMessage
	if json.Unmarshal(raw, &settings) != nil {
		return false, nil
	}
	value, ok := settings[botsEnabledSettingKey]
	if !ok {
		return true, nil
	}
	var on bool
	_ = json.Unmarshal(value, &on)
	return on, nil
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
	store := s.catalog.currentStore()
	if store == nil {
		return errBotsStoreUnavailable
	}
	_, err := store.MutateDomains(ctx, []string{"bots", "folderWorkspaces", "projectGroups"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		d := &botDomains{
			Bots:             decodeBotList(cur["bots"]),
			FolderWorkspaces: decodeRecordList(cur["folderWorkspaces"]),
			ProjectGroups:    decodeRecordList(cur["projectGroups"]),
		}
		if err := fn(d); err != nil {
			return nil, err
		}
		out := map[string]json.RawMessage{}
		if d.OfferDestinations != nil {
			rows, err := json.Marshal(d.OfferDestinations)
			if err != nil {
				return nil, err
			}
			out[botOfferDestinationDomain] = rows
		}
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

func (d *botDomains) replaceBot(id string, next botRecord) error {
	i, _ := findBot(d.Bots, id)
	if i < 0 {
		return botErr("not_found", "Bot not found")
	}
	d.Bots[i] = next
	return nil
}

func newBotID() string {
	u, _ := orcad.NewUUIDv4()
	return u
}

func nowMillis() int64 { return time.Now().UnixMilli() }

// ---------- the Bots project group and folder workspaces ----------

func (d *botDomains) addBotWorkspace(root, home, fwID string, b botRecord) {
	groupID := ensureBotsProjectGroup(d, root)
	d.FolderWorkspaces = append(d.FolderWorkspaces, map[string]any{
		"id": fwID, "name": b["name"], "folderPath": home, "projectGroupId": groupID,
		"addedAt": nowMillis(), "isArchived": false, "isPinned": false, "sortOrder": 0,
		"executionHostId": "local", "createdBy": "bot",
	})
}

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
