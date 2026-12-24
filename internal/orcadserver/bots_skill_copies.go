package orcadserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	botSkillAnchor   = ".gorca-skill-copy"
	botSkillCopy     = "copy"
	botSkillStoreDir = "bot-skill-copies"
)

var errSkillExchangeUnsupported = errors.New("atomic directory exchange unavailable")

type botSkillHashes map[string][32]byte

type botSkillCopyReceipt struct {
	Name  string         `json:"name"`
	Files botSkillHashes `json:"files"`
}

func skillSyncProblem(action string, err error) error {
	return botErr("bot_skills_sync_failed", action+": "+err.Error())
}

// Open a real direct child and compare its identity with the original directory
// entry. os.Root keeps operations confined even when an ancestor is renamed.
func openSkillDir(parent *os.Root, name string, create bool) (*os.Root, error) {
	st, err := parent.Lstat(name)
	if os.IsNotExist(err) && create {
		if err := parent.Mkdir(name, 0o700); err != nil && !os.IsExist(err) {
			return nil, err
		}
		st, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if !st.IsDir() || st.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%q is not a real directory", name)
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(st, opened) {
		dir.Close()
		return nil, fmt.Errorf("directory %q changed while opening it", name)
	}
	return dir, nil
}

func openBotSkillStore(botsRoot, botID, agent string, create bool) (*os.Root, error) {
	root, err := os.OpenRoot(filepath.Dir(botsRoot))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	copies, err := openSkillDir(root, botSkillStoreDir, create)
	if err != nil {
		return nil, err
	}
	defer copies.Close()
	bot, err := openSkillDir(copies, fmt.Sprintf("%x", sha256.Sum256([]byte(botID))), create)
	if err != nil {
		return nil, err
	}
	defer bot.Close()
	return openSkillDir(bot, strings.TrimPrefix(agent, "."), create)
}

// The marker can only point us at a receipt in this bot's store. Provenance
// requires a hard link to that receipt's anchor inode, the same skill name, and
// (at the callers) a complete match against the file digests kept outside the
// bot home. Copying or restoring a profile can split the link; the copy is then
// ours only if the anchor still names the generation and the whole tree already
// matches those digests. Never trust marker content alone or a digest manifest
// supplied by the skill itself. The next publish links the copy again.
func botSkillOwnership(store, skill *os.Root, name string) (botSkillHashes, error) {
	marker, err := readRootFile(skill, botSkillAnchor, 32)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	gen := string(marker)
	if len(gen) != 32 {
		return nil, nil
	}
	if _, err := hex.DecodeString(gen); err != nil {
		return nil, nil
	}
	root, err := openSkillDir(store, gen, false)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	local, err := skill.Lstat(botSkillAnchor)
	if err != nil {
		return nil, err
	}
	anchor, err := root.Lstat("anchor")
	if err != nil || !local.Mode().IsRegular() || !anchor.Mode().IsRegular() {
		return nil, nil
	}
	raw, err := readRootFile(root, "receipt.json", 2<<20)
	if err != nil {
		return nil, err
	}
	var receipt botSkillCopyReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return nil, err
	}
	if receipt.Name != name || len(receipt.Files) == 0 {
		return nil, nil
	}
	if !os.SameFile(local, anchor) {
		id, err := readRootFile(root, "anchor", 32)
		if err != nil {
			return nil, err
		}
		if string(id) != gen || !botSkillMatches(skill, receipt.Files, botSkillAnchor) {
			return nil, nil
		}
	}
	return receipt.Files, nil
}

func hashBotSkillFiles(files map[string][]byte) botSkillHashes {
	if len(files) == 0 {
		return nil
	}
	hashes := make(botSkillHashes, len(files))
	for path, content := range files {
		hashes[filepath.ToSlash(path)] = sha256.Sum256(content)
	}
	return hashes
}

// Check the entire tree, including extra and empty directories. A match against
// the desired source allows a legacy copy to be used, but does not make it ours.
func botSkillMatches(root *os.Root, hashes botSkillHashes, ignored string) bool {
	if len(hashes) == 0 {
		return false
	}
	dirs := make(map[string]bool)
	for path := range hashes {
		for dir := filepath.Dir(path); dir != "."; dir = filepath.Dir(dir) {
			dirs[filepath.ToSlash(dir)] = true
		}
	}
	seen := 0
	err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.Type()&fs.ModeSymlink != 0 {
			return fs.ErrInvalid
		}
		if entry.IsDir() {
			if path != "." && !dirs[path] {
				return fs.ErrInvalid
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return fs.ErrInvalid
		}
		if path == ignored {
			return nil
		}
		want, ok := hashes[path]
		if !ok {
			return fs.ErrInvalid
		}
		body, err := readRootFile(root, filepath.FromSlash(path), 1<<20)
		if err != nil || sha256.Sum256(body) != want {
			return fs.ErrInvalid
		}
		seen++
		return nil
	})
	return err == nil && seen == len(hashes)
}

func reconcileBotSkillCopies(home *os.Root, botsRoot, botID, agent string, wanted map[string]map[string][]byte) error {
	parent, err := openSkillDir(home, agent, true)
	if err != nil {
		return err
	}
	defer parent.Close()
	live, err := openSkillDir(parent, "skills", true)
	if err != nil {
		return err
	}
	defer live.Close()
	liveFD, err := live.Open(".")
	if err != nil {
		return err
	}
	defer liveFD.Close()
	entries, err := liveFD.ReadDir(-1)
	if err != nil {
		return err
	}
	if len(entries) == 0 && len(wanted) == 0 {
		return nil
	}
	store, err := openBotSkillStore(botsRoot, botID, agent, true)
	if err != nil {
		return err
	}
	defer store.Close()

	names := make([]string, 0, len(entries)+len(wanted))
	for name := range wanted {
		names = append(names, name)
	}
	for _, entry := range entries {
		if entry.IsDir() && wanted[entry.Name()] == nil {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if err := reconcileBotSkillCopy(store, live, liveFD, name, wanted[name]); err != nil {
			return err
		}
	}
	// A rename operates on opened directories, not path strings. If someone
	// swapped an ancestor, refuse the launch instead of validating the wrong tree.
	current, err := openSkillDir(home, agent, false)
	if err != nil {
		return err
	}
	defer current.Close()
	entry, err := current.Lstat("skills")
	pinned, statErr := live.Stat(".")
	if err != nil || statErr != nil || !os.SameFile(entry, pinned) {
		return fmt.Errorf("the agent skills directory changed; retry after reviewing it")
	}
	return nil
}

func reconcileBotSkillCopy(store, live *os.Root, liveFD *os.File, name string, files map[string][]byte) error {
	var before fs.FileInfo
	var owned botSkillHashes
	wanted := hashBotSkillFiles(files)
	if skill, err := openSkillDir(live, name, false); err == nil {
		defer skill.Close()
		before, err = skill.Stat(".")
		if err != nil {
			return err
		}
		owned, err = botSkillOwnership(store, skill, name)
		if err != nil {
			return err
		}
		if owned != nil {
			if !botSkillMatches(skill, owned, botSkillAnchor) {
				return skillCopyConflict(name, "the generated copy has local changes")
			}
			if maps.Equal(owned, wanted) {
				return nil
			}
		} else {
			oldManifest, err := hasBotSkillMarker(skill, botSkillManifest)
			if err != nil {
				return err
			}
			oldAnchor, err := hasBotSkillMarker(skill, botSkillAnchor)
			if err != nil {
				return err
			}
			if len(wanted) == 0 && !oldManifest && !oldAnchor {
				return nil
			}
			ignored := ""
			if oldManifest {
				ignored = botSkillManifest
			}
			if botSkillMatches(skill, wanted, ignored) {
				return nil
			}
			return skillCopyConflict(name, "ownership of the existing copy cannot be established")
		}
	} else if !os.IsNotExist(err) {
		return skillCopyConflict(name, err.Error())
	} else if len(wanted) == 0 {
		return nil
	}

	id := hexHexRandom(16)
	if err := store.Mkdir(id, 0o700); err != nil {
		return err
	}
	gen, err := openSkillDir(store, id, false)
	if err != nil {
		return err
	}
	defer gen.Close()
	genFD, err := gen.Open(".")
	if err != nil {
		return err
	}
	defer genFD.Close()
	var staged fs.FileInfo
	if len(wanted) > 0 {
		staged, err = stageBotSkillCopy(gen, id, name, files, wanted)
		if err != nil {
			// Only an unpublished candidate can be recursively removed safely.
			_ = store.RemoveAll(id)
			return err
		}
	}
	return publishBotSkillCopy(store, live, gen, liveFD, genFD, name, before, staged, owned)
}

func hasBotSkillMarker(root *os.Root, marker string) (bool, error) {
	_, err := root.Lstat(marker)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

func skillCopyConflict(name, reason string) error {
	return fmt.Errorf("skill %q: %s. Move the existing agent copy to a backup outside the agent skills folder, or rename the source in skills/; then retry", name, reason)
}

func stageBotSkillCopy(gen *os.Root, id, name string, files map[string][]byte, hashes botSkillHashes) (fs.FileInfo, error) {
	staged, err := openSkillDir(gen, botSkillCopy, true)
	if err != nil {
		return nil, err
	}
	defer staged.Close()
	for rel, content := range files {
		if err := writeRootFile(staged, rel, content, false); err != nil {
			return nil, err
		}
	}
	if !botSkillMatches(staged, hashes, "") {
		return nil, fmt.Errorf("staged skill %q is incomplete", name)
	}
	if err := writeRootFile(gen, "anchor", []byte(id), false); err != nil {
		return nil, err
	}
	if err := gen.Link("anchor", filepath.Join(botSkillCopy, botSkillAnchor)); err != nil {
		return nil, err
	}
	receipt, err := json.Marshal(botSkillCopyReceipt{Name: name, Files: hashes})
	if err != nil {
		return nil, err
	}
	if err := writeRootFile(gen, "receipt.json", receipt, false); err != nil {
		return nil, err
	}
	return staged.Stat(".")
}

// Publish a complete generation using directory-relative no-clobber renames.
// An exchange on Darwin/Linux gives existing readers either the old or new
// tree. Always check the displaced entry after the operation. Never unlink a
// displaced tree: another process may still have it open or have won a race.
func publishBotSkillCopy(store, live, gen *os.Root, liveFD, genFD *os.File, name string, before, staged fs.FileInfo, expected botSkillHashes) error {
	checkInstalled := func() error {
		actual, err := live.Lstat(name)
		if err != nil || !os.SameFile(staged, actual) {
			return skillCopyConflict(name, "the installed copy was replaced concurrently")
		}
		return nil
	}
	if before == nil {
		if err := renameNoClobberAt(genFD, botSkillCopy, liveFD, name); err != nil {
			return skillCopyConflict(name, err.Error())
		}
		return checkInstalled()
	}
	entry, err := live.Lstat(name)
	if err != nil || !os.SameFile(before, entry) {
		return skillCopyConflict(name, "the agent copy moved during setup")
	}
	parkedName := botSkillCopy
	exchanged := false
	if staged != nil {
		err = exchangeSkillDirsAt(genFD, botSkillCopy, liveFD, name)
		if err == nil {
			exchanged = true
		} else if !errors.Is(err, errSkillExchangeUnsupported) {
			return err
		}
	}
	if !exchanged {
		parkedName = "previous"
		if err := renameNoClobberAt(liveFD, name, genFD, parkedName); err != nil {
			return err
		}
	}
	restore := func() error {
		if exchanged {
			current, err := live.Lstat(name)
			if err != nil || !os.SameFile(staged, current) {
				return fmt.Errorf("the installed copy also changed")
			}
			if err := renameNoClobberAt(liveFD, name, genFD, "interrupted"); err != nil {
				return err
			}
			moved, err := gen.Lstat("interrupted")
			if err != nil || !os.SameFile(staged, moved) {
				if err := renameNoClobberAt(genFD, "interrupted", liveFD, name); err != nil {
					return fmt.Errorf("a concurrent replacement was preserved at %s: %w", filepath.Join(gen.Name(), "interrupted"), err)
				}
				return fmt.Errorf("a concurrent replacement was restored instead")
			}
		}
		return renameNoClobberAt(genFD, parkedName, liveFD, name)
	}
	keep := func(why string) error {
		if err := restore(); err != nil {
			return skillCopyConflict(name, fmt.Sprintf("%s; could not restore automatically: %v. The original entry was preserved at %s", why, err, filepath.Join(gen.Name(), parkedName)))
		}
		return skillCopyConflict(name, why+"; the original entry was restored")
	}
	parked, err := openSkillDir(gen, parkedName, false)
	if err != nil {
		return keep("the displaced entry was not the expected directory")
	}
	defer parked.Close()
	actual, err := parked.Stat(".")
	if err != nil || !os.SameFile(before, actual) || !botSkillMatches(parked, expected, botSkillAnchor) {
		return keep("the displaced copy changed during setup")
	}
	if hashes, err := botSkillOwnership(store, parked, name); err != nil || hashes == nil {
		return keep("the displaced copy no longer matches its ownership record")
	}
	if staged != nil {
		if !exchanged {
			if err := renameNoClobberAt(genFD, botSkillCopy, liveFD, name); err != nil {
				return keep("a replacement could not be installed: " + err.Error())
			}
		}
		return checkInstalled()
	}
	return nil
}
