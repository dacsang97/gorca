package orcadserver

// A bot's home folder: who it is (SOUL.md), what it remembers (MEMORY.md, memory/) and the files
// that point its agent at both. Every write stays inside the profile's bots root and never follows
// a symlink, so nothing written here can land in Orca's ~/.orca or anywhere else.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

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

// purposeSoul is a new soul: the heading and one line of purpose (one line, cut like Orca's).
func purposeSoul(name, purpose string) string {
	return fmt.Sprintf("# %s\n\n%s\n", name, capPurpose(strings.Join(strings.Fields(purpose), " ")))
}

// capPurpose cuts a one-line purpose to botPurposeMax characters with an ellipsis.
func capPurpose(p string) string {
	r := []rune(p)
	if len(r) <= botPurposeMax {
		return p
	}
	cut := string(r[:botPurposeMax-1])
	if i := strings.LastIndex(cut, " "); i > 60 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ") + "…"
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

// openBotHomeRoot opens a bot's home as an os.Root reached through the bots root. The home must
// be a direct child of botsRoot and not a link; every later open, mkdir and rename goes through
// the Root, so a folder swapped for a link meanwhile can never send a write outside the home.
func openBotHomeRoot(botsRoot, home string) (*os.Root, error) {
	if filepath.Clean(filepath.Dir(home)) != filepath.Clean(botsRoot) {
		return nil, errBotHomeOutsideRoot
	}
	if st, err := os.Lstat(botsRoot); err != nil {
		return nil, err
	} else if st.Mode()&os.ModeSymlink != 0 {
		return nil, errBotHomeSymlink
	}
	br, err := os.OpenRoot(botsRoot)
	if err != nil {
		return nil, err
	}
	defer br.Close()
	name := filepath.Base(home)
	st, err := br.Lstat(name)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil, errBotHomeSymlink
	}
	hr, err := br.OpenRoot(name)
	if err != nil {
		return nil, rootErr(err)
	}
	return hr, nil
}

// rootErr maps os.Root's refusal to leave the root onto the link error callers check.
// os.Root reports a path that would leave the root with an unexported error ("path escapes from
// parent"), and a refused final link with ELOOP; TestRootErrMapsEscapes pins both for this Go.
func rootErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.ELOOP) {
		return errBotHomeSymlink
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) && pathErr.Err != nil && pathErr.Err.Error() == "path escapes from parent" {
		return errBotHomeSymlink
	}
	if strings.Contains(err.Error(), "path escapes from parent") { // fallback for wrapped forms
		return errBotHomeSymlink
	}
	return err
}

// assertBotOwnsHome refuses a home outside the bots root (or not directly in it), a linked home,
// and a home whose bot.json names another bot.
func assertBotOwnsHome(botsRoot, home, botID string) error {
	r, err := openBotHomeRoot(botsRoot, home)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // a home not made yet is this bot's
		}
		return err
	}
	defer r.Close()
	return assertRootOwnedBy(r, botID, false)
}

// assertRootOwnedBy checks bot.json; required means it must exist and name botID.
func assertRootOwnedBy(r *os.Root, botID string, required bool) error {
	raw, err := readRootFile(r, "bot.json", 1<<20)
	if err != nil {
		if errors.Is(err, errBotHomeSymlink) {
			return err
		}
		if required {
			return errBotFolderNotOwned
		}
		return nil
	}
	var rec struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &rec) != nil || (rec.ID == "" && required) || (rec.ID != "" && rec.ID != botID) {
		return errBotFolderNotOwned
	}
	return nil
}

// readRootFile reads a regular file inside r, refusing a link, up to max bytes.
func readRootFile(r *os.Root, rel string, max int64) ([]byte, error) {
	return readRootFileN(r, rel, max, false)
}

// readRootFileN is readRootFile; with prefix set a longer file is cut at max bytes, not refused.
func readRootFileN(r *os.Root, rel string, max int64, prefix bool) ([]byte, error) {
	st, err := r.Lstat(rel)
	if err != nil {
		return nil, rootErr(err)
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, errBotHomeSymlink
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", rel)
	}
	f, err := r.Open(rel)
	if err != nil {
		return nil, rootErr(err)
	}
	defer f.Close()
	if fst, err := f.Stat(); err != nil || !fst.Mode().IsRegular() || !os.SameFile(st, fst) {
		return nil, errBotHomeSymlink
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		if prefix {
			return data[:max], nil
		}
		return nil, fmt.Errorf("%s is too large", rel)
	}
	return data, nil
}

// readHomeFilePrefix reads up to max bytes from the start of one file of a bot's home.
func readHomeFilePrefix(botsRoot, home, rel string, max int64) ([]byte, error) {
	r, err := openBotHomeRoot(botsRoot, home)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return readRootFileN(r, rel, max, true)
}

// readHomeFile reads one file of a bot's home through its Root.
func readHomeFile(botsRoot, home, rel string, max int64) ([]byte, error) {
	r, err := openBotHomeRoot(botsRoot, home)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return readRootFile(r, rel, max)
}

const botTempPrefix = ".gorca-bot-"

// writeRootFile writes rel inside r through a temp file and a rename, both inside the Root.
// Every existing level and the target are checked for links first; the Root refuses any path
// that would leave the home even if a level is swapped for a link after that check.
// exclusive leaves an existing file untouched.
func writeRootFile(r *os.Root, rel string, data []byte, exclusive bool) error {
	rel = filepath.Clean(rel)
	if rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errBotHomeOutsideRoot
	}
	dir := filepath.Dir(rel)
	if dir != "." {
		cur := ""
		for _, part := range strings.Split(dir, string(filepath.Separator)) {
			cur = filepath.Join(cur, part)
			if st, err := r.Lstat(cur); err == nil && (st.Mode()&os.ModeSymlink != 0 || !st.IsDir()) {
				return errBotHomeSymlink
			}
		}
		if err := r.MkdirAll(dir, 0o700); err != nil {
			return rootErr(err)
		}
	}
	if st, err := r.Lstat(rel); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return errBotHomeSymlink
		}
		if exclusive {
			return nil
		}
		if cur, rErr := readRootFile(r, rel, int64(len(data))+1); rErr == nil && string(cur) == string(data) {
			return nil
		}
	}
	tmp := filepath.Join(dir, botTempPrefix+hexHexRandom(8))
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return rootErr(err)
	}
	_, wErr := f.Write(data)
	cErr := f.Close()
	if wErr == nil {
		wErr = cErr
	}
	if wErr == nil {
		wErr = rootErr(r.Rename(tmp, rel))
	}
	if wErr != nil {
		_ = r.Remove(tmp)
	}
	return wErr
}

// writeHomeFile opens the home's Root and writes one file in it.
func writeHomeFile(botsRoot, home, rel string, data []byte, exclusive bool) error {
	r, err := openBotHomeRoot(botsRoot, home)
	if err != nil {
		return err
	}
	defer r.Close()
	return writeRootFile(r, rel, data, exclusive)
}

// removeTempFiles drops temp files an interrupted write left where writeRootFile makes them: the
// home's top folder and memory/. Nothing else is walked.
func removeTempFiles(r *os.Root) {
	for _, dir := range []string{".", "memory"} {
		f, err := r.Open(dir)
		if err != nil {
			continue
		}
		entries, _ := f.ReadDir(-1)
		_ = f.Close()
		for _, ent := range entries {
			if ent.Type().IsRegular() && strings.HasPrefix(ent.Name(), botTempPrefix) {
				_ = r.Remove(filepath.Join(dir, ent.Name()))
			}
		}
	}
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
	r, err := openBotHomeRoot(botsRoot, home)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := assertRootOwnedBy(r, botString(b, "id"), false); err != nil {
		return err
	}
	removeTempFiles(r)
	if err := r.MkdirAll("memory", 0o700); err != nil {
		return rootErr(err)
	}
	if _, ok := seeded["SOUL.md"]; !ok {
		if err := writeRootFile(r, "SOUL.md", []byte(starterSoul(botString(b, "name"))), true); err != nil {
			return err
		}
	}
	if _, ok := seeded["MEMORY.md"]; !ok {
		if err := writeRootFile(r, "MEMORY.md", []byte(botMemorySeed), true); err != nil {
			return err
		}
	}
	for rel, data := range seeded {
		if err := writeRootFile(r, filepath.FromSlash(rel), data, true); err != nil {
			return err
		}
	}
	for rel, data := range generatedBotHomeFiles(b) {
		if err := writeRootFile(r, rel, data, false); err != nil {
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

// botPurposeMax is how long a bot's purpose line is (Orca's own cut).
const botPurposeMax = 120

// isStarterPurpose reports whether a paragraph is the placeholder starterSoul writes.
func isStarterPurpose(p string) bool {
	return strings.HasPrefix(p, "Describe ") && strings.HasSuffix(p, "here: what it is for, how it talks, and what it must never do.")
}

// soulWithPurpose returns soul with its purpose paragraph set to purpose (one line, capped).
// The heading and any other paragraphs stay as they were. An empty purpose removes the purpose
// paragraph; a soul with no body left keeps its heading only.
func soulWithPurpose(soul, name, purpose string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(soul, "\r\n", "\n"))
	if norm == "" {
		if strings.TrimSpace(purpose) == "" {
			return starterSoul(name)
		}
		return purposeSoul(name, purpose)
	}
	var paras []string
	for _, raw := range strings.Split(norm, "\n\n") {
		if p := strings.TrimSpace(raw); p != "" {
			paras = append(paras, p)
		}
	}
	firstBody := -1
	for i, p := range paras {
		if !strings.HasPrefix(strings.TrimSpace(p), "#") {
			firstBody = i
			break
		}
	}
	newPara := ""
	if strings.TrimSpace(purpose) != "" {
		newPara = capPurpose(strings.Join(strings.Fields(purpose), " "))
	}
	switch {
	case firstBody >= 0 && newPara != "":
		paras[firstBody] = newPara
	case firstBody >= 0 && newPara == "":
		paras = append(paras[:firstBody], paras[firstBody+1:]...)
	case firstBody < 0 && newPara != "":
		if len(paras) == 0 || !strings.HasPrefix(strings.TrimSpace(paras[0]), "#") {
			paras = append([]string{"# " + name}, paras...)
		}
		paras = append(paras, newPara)
	}
	return strings.TrimRight(strings.Join(paras, "\n\n"), "\n") + "\n"
}

// soulSpecialty is a bot's purpose as Orca shows it: SOUL.md's first paragraph that is not a
// heading or the starter line, on one line, cut at 120 characters with an ellipsis. A bot has
// no purpose field of its own; `--purpose` is written into SOUL.md.
func soulSpecialty(soul string) string {
	for _, para := range strings.Split(strings.ReplaceAll(soul, "\r\n", "\n"), "\n\n") {
		p := strings.Join(strings.Fields(para), " ")
		if p == "" || strings.HasPrefix(p, "#") {
			continue
		}
		if isStarterPurpose(p) {
			return ""
		}
		return capPurpose(p)
	}
	return ""
}
