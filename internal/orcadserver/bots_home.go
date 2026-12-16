package orcadserver

// A bot's home folder: who it is (SOUL.md), what it remembers (MEMORY.md, memory/) and the files
// that point its agent at both. Every write stays inside the profile's bots root and never follows
// a symlink, so nothing written here can land in Orca's ~/.orca or anywhere else.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
)

var (
	errBotHomeOutsideRoot = errors.New("bot_home_outside_root")
	errBotHomeSymlink     = errors.New("bot_home_symlink")
	errBotFolderNotOwned  = errors.New("bot_folder_not_owned")
)

const botMemorySeed = "# Memory\n\nOne line per fact, newest last. Details go in memory/<topic>.md.\n"

func starterSoul(name string) string {
	return fmt.Sprintf("# %s\n\nDescribe %s here: what it is for, how it talks, and what it must never do.\n", name, name)
}

func purposeSoul(name, purpose string) string {
	return fmt.Sprintf("# %s\n\n%s\n", name, strings.TrimSpace(purpose))
}

func samePath(a, b string) bool {
	return workspace.PathsEqual(resolvePathLoose(a), resolvePathLoose(b))
}

// resolvePathLoose resolves symlinks in the longest existing prefix of p.
func resolvePathLoose(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	parent, base := filepath.Split(abs)
	parent = filepath.Clean(parent)
	if parent == abs {
		return abs
	}
	return filepath.Join(resolvePathLoose(parent), base)
}

// pathWithinRoot reports whether p, symlinks resolved, sits strictly inside root.
func pathWithinRoot(root, p string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(p) == "" {
		return false
	}
	r := resolvePathLoose(root)
	q := resolvePathLoose(p)
	rel, err := filepath.Rel(r, q)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// assertBotOwnsHome refuses a home outside the bots root, a home that is (or passes through) a
// symlink, and a home whose bot.json names another bot.
func assertBotOwnsHome(botsRoot, home, botID string) error {
	if !pathWithinRoot(botsRoot, home) {
		return errBotHomeOutsideRoot
	}
	// Every component from the root down must be a real directory, not a link.
	rel, _ := filepath.Rel(resolvePathLoose(botsRoot), resolvePathLoose(filepath.Dir(home)))
	cur := botsRoot
	if rel != "." {
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			cur = filepath.Join(cur, part)
			if st, err := os.Lstat(cur); err == nil && st.Mode()&os.ModeSymlink != 0 {
				return errBotHomeSymlink
			}
		}
	}
	if st, err := os.Lstat(home); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return errBotHomeSymlink
		}
	}
	raw, err := readFileNoFollow(filepath.Join(home, "bot.json"), 1<<20)
	if err != nil {
		if errors.Is(err, errBotHomeSymlink) {
			return err
		}
		return nil // missing: a new or partly removed home is this bot's
	}
	var rec struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &rec) == nil && rec.ID != "" && rec.ID != botID {
		return errBotFolderNotOwned
	}
	return nil
}

// readFileNoFollow reads a regular file, refusing a symlink, up to max bytes.
func readFileNoFollow(path string, max int64) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, errBotHomeSymlink
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if st.Size() > max {
		return nil, fmt.Errorf("%s is too large", path)
	}
	f, err := openNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, st.Size())
	n, err := f.Read(buf)
	if err != nil && n != len(buf) && st.Size() > 0 {
		return nil, err
	}
	return buf[:n], nil
}

// writeHomeFile writes a file inside home (already checked by assertBotOwnsHome) through a temp
// file and rename, so a symlink planted at the target is replaced, never followed.
// exclusive leaves an existing file untouched.
func writeHomeFile(home, rel string, data []byte, exclusive bool) error {
	target := filepath.Join(home, rel)
	// Lexical check here; each level is then checked for links on the way down (mkdirAllNoFollow)
	// and the target itself below, so a link is refused rather than resolved.
	if r, err := filepath.Rel(home, target); err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return errBotHomeOutsideRoot
	}
	dir := filepath.Dir(target)
	if err := mkdirAllNoFollow(home, dir); err != nil {
		return err
	}
	if st, err := os.Lstat(target); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return errBotHomeSymlink
		}
		if exclusive {
			return nil
		}
		if st.Mode().IsRegular() {
			if cur, rErr := readFileNoFollow(target, int64(len(data))+1); rErr == nil && string(cur) == string(data) {
				return nil
			}
		}
	}
	tmp, err := os.CreateTemp(dir, ".gorca-bot-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// mkdirAllNoFollow creates dir (inside home) one level at a time, refusing any symlinked level.
func mkdirAllNoFollow(home, dir string) error {
	rel, err := filepath.Rel(home, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return errBotHomeOutsideRoot
	}
	cur := home
	if rel == "." {
		return nil
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		switch {
		case err == nil && st.Mode()&os.ModeSymlink != 0:
			return errBotHomeSymlink
		case err == nil && !st.IsDir():
			return fmt.Errorf("%s is not a directory", cur)
		case err == nil:
		case os.IsNotExist(err):
			if mErr := os.Mkdir(cur, 0o700); mErr != nil && !os.IsExist(mErr) {
				return mErr
			}
		default:
			return err
		}
	}
	return nil
}

// generatedBotHomeFiles are Orca-owned and rewritten whenever they differ.
func generatedBotHomeFiles(b botRecord) map[string][]byte {
	name := botString(b, "name")
	agents := strings.Join([]string{
		"# " + name,
		"",
		"You are " + name + ", a bot that runs in Orca. This folder is your home.",
		"",
		"- SOUL.md says who you are and how you work. Change it only when your owner asks.",
		"- MEMORY.md is your memory: one line per fact, details in memory/<topic>.md.",
		"- Keep it current: date new lines, never store secrets.",
		"",
		"Orca writes this file, CLAUDE.md and bot.json; edits to them are replaced.",
		"",
	}, "\n")
	meta := map[string]any{
		"id":     b["id"],
		"name":   b["name"],
		"agent":  b["agent"],
		"avatar": b["avatar"],
	}
	if m, ok := b["members"]; ok {
		meta["members"] = m
	} else {
		meta["members"] = []any{}
	}
	botJSON, _ := json.MarshalIndent(meta, "", "  ")
	return map[string][]byte{
		"AGENTS.md": []byte(agents),
		"CLAUDE.md": []byte("@AGENTS.md\n"),
		"bot.json":  append(botJSON, '\n'),
	}
}

// writeBotHome seeds SOUL.md and MEMORY.md once and rewrites the generated files. seeded overrides
// the starter content (an import); its keys are home-relative paths.
func writeBotHome(botsRoot, home string, b botRecord, seeded map[string][]byte) error {
	if err := assertBotOwnsHome(botsRoot, home, botString(b, "id")); err != nil {
		return err
	}
	if err := mkdirAllNoFollow(home, filepath.Join(home, "memory")); err != nil {
		return err
	}
	if _, ok := seeded["SOUL.md"]; !ok {
		if err := writeHomeFile(home, "SOUL.md", []byte(starterSoul(botString(b, "name"))), true); err != nil {
			return err
		}
	}
	if _, ok := seeded["MEMORY.md"]; !ok {
		if err := writeHomeFile(home, "MEMORY.md", []byte(botMemorySeed), true); err != nil {
			return err
		}
	}
	for rel, data := range seeded {
		if err := writeHomeFile(home, filepath.FromSlash(rel), data, true); err != nil {
			return err
		}
	}
	for rel, data := range generatedBotHomeFiles(b) {
		if err := writeHomeFile(home, rel, data, false); err != nil {
			return err
		}
	}
	return nil
}

// reserveBotHome makes a new, empty home folder under botsRoot, picking a free slug.
func reserveBotHome(botsRoot, name string) (folder, home string, err error) {
	if err := os.MkdirAll(botsRoot, 0o700); err != nil {
		return "", "", err
	}
	if st, err := os.Lstat(botsRoot); err != nil || st.Mode()&os.ModeSymlink != 0 {
		return "", "", errBotHomeSymlink
	}
	base := botFolderSlug(name)
	for n := 1; n < 1000; n++ {
		folder = base
		if n > 1 {
			folder = fmt.Sprintf("%s-%d", base, n)
		}
		home = filepath.Join(botsRoot, folder)
		if err := os.Mkdir(home, 0o700); err == nil {
			return folder, home, nil
		} else if !os.IsExist(err) {
			return "", "", err
		}
	}
	return "", "", errors.New("no free bot folder name")
}

// soulSpecialty is SOUL.md's first paragraph that is not a heading or the starter line.
func soulSpecialty(soul string) string {
	for _, para := range strings.Split(strings.ReplaceAll(soul, "\r\n", "\n"), "\n\n") {
		p := strings.Join(strings.Fields(para), " ")
		if p == "" || strings.HasPrefix(p, "#") {
			continue
		}
		if strings.HasPrefix(p, "Describe ") && strings.HasSuffix(p, "here: what it is for, how it talks, and what it must never do.") {
			return ""
		}
		return p
	}
	return ""
}
