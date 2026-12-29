package orcadserver

// Exporting a bot: its settings, soul, memory, skills, tools and scheduled automations as one zip
// (package botbundle). What signs it in anywhere, its chats, its members and how much it may do
// without asking stay here. A client reads the zip in pieces, as one local message holds 1 MiB.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/botbundle"
)

const (
	botTransferTTL = 5 * time.Minute
	botTransferMax = 4
)

// botTransfer is a zip on its way: one being read by a client, or one coming in.
type botTransfer struct {
	data  []byte
	size  int
	touch time.Time
}

type botTransfers struct {
	mu   sync.Mutex
	byID map[string]*botTransfer
}

// add keeps a transfer; the least recently used goes when there are too many.
func (t *botTransfers) add(x *botTransfer) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.expireLocked()
	for len(t.byID) >= botTransferMax {
		oldest := ""
		for id, other := range t.byID {
			if oldest == "" || other.touch.Before(t.byID[oldest].touch) {
				oldest = id
			}
		}
		delete(t.byID, oldest)
	}
	if t.byID == nil {
		t.byID = map[string]*botTransfer{}
	}
	id := hexHexRandom(16)
	x.touch = time.Now()
	t.byID[id] = x
	return id
}

func (t *botTransfers) expireLocked() {
	for id, x := range t.byID {
		if time.Since(x.touch) > botTransferTTL {
			delete(t.byID, id)
		}
	}
}

// with runs fn on a transfer under the lock; keep false forgets it.
func (t *botTransfers) with(id string, fn func(*botTransfer) (keep bool, err error)) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.expireLocked()
	x := t.byID[id]
	if x == nil {
		return botErr("not_found", "This took too long and was dropped. Try again.")
	}
	x.touch = time.Now()
	keep, err := fn(x)
	if !keep {
		delete(t.byID, id)
	}
	return err
}

func (s *runtimeServer) botsExportStart(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID string `json:"botId"`
	}
	if json.Unmarshal(raw, &p) != nil || p.BotID == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	bundle, err := s.botBundle(ctx, p.BotID)
	if err != nil {
		return nil, err
	}
	data, err := botbundle.Write(bundle)
	if err != nil {
		return nil, bundleErr(err)
	}
	id := s.botTransfers.add(&botTransfer{data: data, size: len(data)})
	return map[string]any{"exportId": id, "size": len(data)}, nil
}

func (s *runtimeServer) botsExportRead(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		ExportID string `json:"exportId"`
		Offset   int    `json:"offset"`
	}
	if json.Unmarshal(raw, &p) != nil || p.ExportID == "" {
		return nil, botErr("invalid_argument", "Missing export id")
	}
	var piece []byte
	err := s.botTransfers.with(p.ExportID, func(x *botTransfer) (bool, error) {
		if p.Offset < 0 || p.Offset >= x.size {
			return true, botErr("invalid_argument", "The export has nothing there")
		}
		end := min(p.Offset+botbundle.ChunkBytes, x.size)
		piece = x.data[p.Offset:end]
		return end < x.size, nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"data": base64.StdEncoding.EncodeToString(piece)}, nil
}

// bundleErr is a bundle's refusal as an answer: its words are for the owner.
func bundleErr(err error) error {
	for _, known := range []error{botbundle.ErrNotBundle, botbundle.ErrNewer, botbundle.ErrTooLarge, botbundle.ErrUnsafe} {
		if errors.Is(err, known) {
			return botErr("invalid_argument", known.Error())
		}
	}
	return err
}

// botBundle gathers what a bot takes with it.
func (s *runtimeServer) botBundle(ctx context.Context, botID string) (botbundle.Bundle, error) {
	var out botbundle.Bundle
	root, home, b, err := s.botHomeOf(ctx, botID)
	if err != nil {
		return out, err
	}
	if botString(b, "status") == botStatusImported {
		return out, botErr("bot_imported_needs_home", "Import this bot's files from Orca before exporting it")
	}
	if err := assertBotOwnsHome(root, home, botID); err != nil {
		return out, err
	}
	out.ExportedAt = time.Now().UTC().Format(time.RFC3339)
	out.Bot = bundleSettings(b)

	names := map[string]bool{} // one name in two cases is one file on some systems
	files, err := readBotHomeParts(home, func(dir string) bool {
		return dir == "memory" || dir == "skills" || strings.HasPrefix(dir, "memory/") || strings.HasPrefix(dir, "skills/")
	}, func(f skippedHomeFile) {
		inParts := strings.HasPrefix(f.Path, "memory/") || strings.HasPrefix(f.Path, "skills/")
		switch {
		case f.SecretLine != 0:
			out.AddLeftOut(f.Path, botbundle.SecretWhy(f.SecretLine))
		case f.Why != "" && (inParts || f.Path == botbundle.SoulName || f.Path == botbundle.MemoryName || f.Path == "memory" || f.Path == "skills"):
			out.AddLeftOut(f.Path, strings.ToUpper(f.Why[:1])+f.Why[1:])
		case inParts:
			out.AddLeftOut(f.Path, "May hold a sign-in")
		}
	})
	if err != nil {
		return out, err
	}
	for name := range files {
		if key := strings.ToLower(name); !botbundle.SafePath(name) || names[key] {
			delete(files, name)
			out.AddLeftOut(name, "Its name does not work on every system")
		} else {
			names[key] = true
		}
	}
	out.Files = files
	if strings.HasPrefix(out.Bot.Avatar, "upload:") {
		if pic, pErr := readHomeFile(root, home, botAvatarFile, botAvatarMaxBytes); pErr == nil && botAvatarFormat(pic) == "png" {
			files[botbundle.AvatarName] = pic
		} else {
			out.AddLeftOut("Picture", "Could not be read")
		}
		out.Bot.Avatar = ""
	}

	tools, err := s.botTools(ctx, botID)
	if err != nil {
		return out, err
	}
	secrets := s.botToolSecrets(botID)
	for _, t := range tools {
		tool := botbundle.Tool{Name: t.Name, URL: t.URL, Command: t.Command}
		if botbundle.ToolSecret(tool) {
			out.AddLeftOut("Tool "+t.Name, "Its address or command may hold a secret")
			continue
		}
		tool.EnvNames = slices.Sorted(maps.Keys(secrets[t.Name].Env))
		out.Tools = append(out.Tools, tool)
	}

	autos, _, err := loadAutomationSnapshotFromStore(ctx, s.catalog.currentStore())
	if err != nil {
		return out, err
	}
	for _, a := range autos {
		t := a.botTarget()
		if t == nil || t.BotID != botID {
			continue
		}
		what := "Automation " + a.Name
		line := botImportSecretLine([]byte(a.Prompt))
		switch {
		case a.onceWait() != nil:
			out.AddLeftOut(what, "Runs once")
			continue
		case rawJSONEventsSet(a.On):
			out.AddLeftOut(what, "Starts on an event of a connected app")
			continue
		case line != 0:
			out.AddLeftOut(what, botbundle.SecretWhy(line))
			continue
		}
		if a.Precheck != nil {
			out.AddLeftOut(what, "Its precheck command; the rest is included")
		}
		auto := botbundle.Automation{
			Name: a.Name, Prompt: a.Prompt, RRule: a.RRule, DTStart: a.DTStart, ResultsTo: t.ResultsTo,
			RunsIn: "new", MissedRunGraceMinutes: a.MissedRunGraceMinutes, RunTimeoutMinutes: a.RunTimeoutMinutes,
		}
		if t.RunsIn == "chat" && t.Chat == nil {
			auto.RunsIn = "chat"
		}
		if a.TimezoneExplicit != nil && *a.TimezoneExplicit {
			auto.Timezone = a.Timezone // else it follows the computer it runs on
		}
		out.Automations = append(out.Automations, auto)
	}
	return out, nil
}

// bundleSettings are the settings of b an export carries.
func bundleSettings(b botRecord) botbundle.Bot {
	out := botbundle.Bot{
		Name: botString(b, "name"), Agent: botString(b, "agent"), Avatar: botString(b, "avatar"), AvatarColor: botString(b, "avatarColor"),
		AvatarOutfit: botString(b, "avatarOutfit"), TemplateID: botString(b, "templateId"),
	}
	if l := readBotLaunch(b); l != nil {
		out.Launch = &botbundle.Launch{Model: l.Model, Options: l.Options}
	}
	if n, ok := b["notifications"].(map[string]any); ok {
		out.Notifications = map[string]bool{}
		for _, k := range botNotificationKeys {
			if on, ok := n[k].(bool); ok {
				out.Notifications[k] = on
			}
		}
	}
	out.ItemsStale = b["itemsStale"]
	if _, ok := b["tidyUp"]; ok {
		t := tidyUpSettingOf(b)
		out.TidyUp = &botbundle.TidyUp{On: t.On, Every: t.Every, At: t.At}
	}
	if _, ok := b["lookAround"]; ok {
		l := lookAroundSettingOf(b)
		out.LookAround = &botbundle.LookAround{Every: l.Every, WeekdaysOnly: l.WeekdaysOnly, Focus: l.Focus}
	}
	return out
}

var botNotificationKeys = []string{"needsPermission", "taskComplete", "couldNotFinish"}
