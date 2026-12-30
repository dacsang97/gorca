package bots

import (
	"cmp"
	"crypto/rand"
	"slices"
	"strings"
)

// BotFolder keeps bots and groups together in the sidebar. Keys are its members: a bot's id, or a
// group's row key. A key whose bot is not listed now stays, as its computer may only be offline.
type BotFolder struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Icon   string   `json:"icon,omitempty"`
	Color  string   `json:"color,omitempty"`
	Folded bool     `json:"folded,omitempty"`
	Keys   []string `json:"keys,omitempty"`
}

const (
	folderNameMax   = 55
	noFolder        = "No folder" // the menu's way to the top level, so not a name
	groupKeyPrefix  = "group:"
	folderKeyPrefix = "folder:"
)

func groupKey(id string) string         { return groupKeyPrefix + id }
func folderKey(id string) string        { return folderKeyPrefix + id }
func isFolderKey(key string) bool       { return strings.HasPrefix(key, folderKeyPrefix) }
func folderNameKey(n string) string     { return strings.ToLower(strings.TrimSpace(n)) }
func cloneFolder(f BotFolder) BotFolder { f.Keys = slices.Clone(f.Keys); return f }

func cloneFolders(folders []BotFolder) []BotFolder {
	var out []BotFolder
	for _, f := range folders {
		out = append(out, cloneFolder(f))
	}
	return out
}

// readFolders keeps what is sound of saved folders: each has an id and a name of its own, and a
// member is in one folder only.
func readFolders(saved []BotFolder) []BotFolder {
	var out []BotFolder
	ids, claimed := map[string]bool{}, map[string]bool{}
	for _, f := range saved {
		f.Name = strings.TrimSpace(f.Name)
		if f.ID == "" || f.Name == "" || ids[f.ID] {
			continue
		}
		ids[f.ID] = true
		var keys []string
		for _, key := range f.Keys {
			if key != "" && !claimed[key] && !isFolderKey(key) {
				claimed[key] = true
				keys = append(keys, key)
			}
		}
		f.Keys = keys
		out = append(out, f)
	}
	return out
}

func (s *State) folder(id string) *BotFolder {
	if i := slices.IndexFunc(s.folders, func(f BotFolder) bool { return f.ID == id }); i >= 0 {
		return &s.folders[i]
	}
	return nil
}

// folderOf is the folder a bot or group is in, "" for none.
func (s *State) folderOf(key string) string {
	for _, f := range s.folders {
		if slices.Contains(f.Keys, key) {
			return f.ID
		}
	}
	return ""
}

// folderNameProblem tells why a folder can't be called name, "" when it can. id is the folder being
// renamed.
func (s *State) folderNameProblem(name, id string) string {
	key := folderNameKey(name)
	switch {
	case key == "":
		return "Enter a name."
	case len([]rune(strings.TrimSpace(name))) > folderNameMax:
		return "Use a shorter name."
	case key == folderNameKey(noFolder) || slices.ContainsFunc(s.folders, func(f BotFolder) bool { return f.ID != id && folderNameKey(f.Name) == key }):
		return "This name is already in use."
	}
	return ""
}

// addFolder makes a folder above the others and returns its id.
func (s *State) addFolder(name, icon, color string) string {
	f := BotFolder{ID: rand.Text(), Name: strings.TrimSpace(name), Icon: icon, Color: color}
	s.folders = slices.Insert(s.folders, 0, f)
	return f.ID
}

// deleteFolder takes a folder away; its bots and groups go back to the top level.
func (s *State) deleteFolder(id string) {
	s.folders = slices.DeleteFunc(s.folders, func(f BotFolder) bool { return f.ID == id })
	s.order = slices.DeleteFunc(s.order, func(key string) bool { return key == folderKey(id) })
}

// file puts bots and groups in a folder, "" for the top level. In the owner's own order they go last
// there. False when all of them were there already.
func (s *State) file(keys []string, folder string) bool {
	dest := s.folder(folder)
	if folder != "" && dest == nil {
		return false
	}
	var moving []string
	for _, key := range keys {
		if s.folderOf(key) != folder {
			moving = append(moving, key)
		}
	}
	if len(moving) == 0 {
		return false
	}
	gone := func(key string) bool { return slices.Contains(moving, key) }
	for i := range s.folders {
		s.folders[i].Keys = slices.DeleteFunc(slices.Clone(s.folders[i].Keys), gone)
	}
	if dest != nil {
		dest.Keys = append(dest.Keys, moving...)
	}
	if s.view.order == sortCustom {
		s.order = append(slices.DeleteFunc(slices.Clone(s.order), gone), moving...)
	}
	return true
}

// arrangement is the sidebar's rows by key as sorted now: the top level, and each folder's members,
// also of a folded one.
type arrangement struct {
	root    []string
	members map[string][]string // by folder id
}

func (s *State) arrange(entries []sidebarEntry, groups []Group) arrangement {
	slots := s.groupSlots(entries, groups)
	var flat []string
	for i := range slots {
		for _, g := range slots[i] {
			flat = append(flat, groupKey(g.ID))
		}
		if i < len(entries) {
			flat = append(flat, entries[i].bot.ID)
		}
	}
	home := map[string]string{}
	at := arrangement{members: map[string][]string{}}
	for _, f := range s.folders {
		at.root = append(at.root, folderKey(f.ID))
		at.members[f.ID] = nil
		for _, key := range f.Keys {
			home[key] = f.ID
		}
	}
	if s.view.order == sortCustom {
		s.sortCustom(flat)
	}
	for _, key := range flat {
		if id, filed := home[key]; filed {
			at.members[id] = append(at.members[id], key)
		} else {
			at.root = append(at.root, key)
		}
	}
	if s.view.order == sortCustom {
		s.sortCustom(at.root)
	}
	return at
}

// sortCustom puts keys in the owner's own order. What it does not list yet stands above it if a
// folder or a group, and below it if a bot.
func (s *State) sortCustom(keys []string) {
	place := make(map[string]int, len(s.order))
	for i, key := range s.order {
		place[key] = i
	}
	rank := func(key string) int {
		if i, ok := place[key]; ok {
			return i
		}
		switch {
		case isFolderKey(key):
			return -2
		case strings.HasPrefix(key, groupKeyPrefix):
			return -1
		}
		return len(s.order)
	}
	slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(rank(a), rank(b)) })
}

// siblings are the rows key moves among: its folder's members, or the top level.
func (a arrangement) siblings(key string) (folder string, keys []string) {
	for id, members := range a.members {
		if slices.Contains(members, key) {
			return id, members
		}
	}
	return "", a.root
}

func (a arrangement) with(folder string, keys []string) arrangement {
	if folder == "" {
		a.root = keys
		return a
	}
	members := make(map[string][]string, len(a.members))
	for id, m := range a.members {
		members[id] = m
	}
	members[folder] = keys
	a.members = members
	return a
}

// keepOrder makes at the owner's own order, and that the sort. Rows the list hides keep their place
// after the ones shown.
func (s *State) keepOrder(at arrangement) {
	var next []string
	for _, key := range at.root {
		next = append(next, key)
		if id, ok := strings.CutPrefix(key, folderKeyPrefix); ok {
			next = append(next, at.members[id]...)
		}
	}
	listed := make(map[string]bool, len(next))
	for _, key := range next {
		listed[key] = true
	}
	for _, key := range s.order {
		if !listed[key] {
			next = append(next, key)
		}
	}
	s.order, s.view.order = next, sortCustom
	s.sortFolders(at.root)
}

// sortFolders puts the folders in the order keys has them, which the other sorts show them in.
func (s *State) sortFolders(keys []string) {
	slices.SortStableFunc(s.folders, func(a, b BotFolder) int {
		return cmp.Compare(slices.Index(keys, folderKey(a.ID)), slices.Index(keys, folderKey(b.ID)))
	})
}

// moveRow puts a row where the owner asked among its siblings as shown now. It makes the owner's own
// order the sort, but for a folder moved among folders, which every sort shows in the owner's order.
// False when nothing moved.
func (s *State) moveRow(key string, at arrangement, to func(from int, keys []string) int) bool {
	folder, keys := at.siblings(key)
	from := slices.Index(keys, key)
	if from < 0 {
		return false
	}
	target := to(from, keys)
	if target < 0 || target >= len(keys) || target == from {
		return false
	}
	pin, other := slices.Index(s.pins, key), slices.Index(s.pins, keys[target])
	if pin >= 0 && other >= 0 {
		s.pins = slices.Delete(s.pins, pin, pin+1)
		s.pins = slices.Insert(s.pins, other, key)
		return true
	}
	among := isFolderKey(key) && isFolderKey(keys[target])
	next := slices.Insert(slices.Delete(slices.Clone(keys), from, from+1), target, key)
	if among && s.view.order != sortCustom {
		s.sortFolders(next)
		return true
	}
	s.keepOrder(at.with(folder, next))
	return true
}

// moveRowBy moves a row up (-1) or down (1) one place.
func (s *State) moveRowBy(key string, at arrangement, delta int) bool {
	return s.moveRow(key, at, func(from int, _ []string) int { return from + delta })
}

// moveRowBefore puts a row just before one of its siblings.
func (s *State) moveRowBefore(key, before string, at arrangement) bool {
	return s.moveRow(key, at, func(from int, keys []string) int {
		to := slices.Index(keys, before)
		if to > from {
			to--
		}
		return to
	})
}

// dropRow takes a row dragged onto another. A folder lands before the folder or row it is dropped on.
// A bot or group goes into the folder it is dropped on; on another row it joins that one where it is,
// just before it where the owner's own order is the sort.
func (s *State) dropRow(key, onto string, at arrangement) bool {
	if key == onto {
		return false
	}
	dest := s.folderOf(onto)
	if isFolderKey(key) {
		if dest != "" {
			onto = folderKey(dest)
		}
		return s.moveRowBefore(key, onto, at)
	}
	if id, ok := strings.CutPrefix(onto, folderKeyPrefix); ok {
		return s.file([]string{key}, id)
	}
	if s.folderOf(key) == dest {
		return s.moveRowBefore(key, onto, at)
	}
	if !s.file([]string{key}, dest) {
		return false
	}
	if s.view.order == sortCustom {
		from, old := at.siblings(key)
		at = at.with(from, slices.DeleteFunc(slices.Clone(old), func(k string) bool { return k == key }))
		_, joined := at.siblings(onto)
		at = at.with(dest, slices.Insert(slices.Clone(joined), max(0, slices.Index(joined, onto)), key))
		s.keepOrder(at)
	}
	return true
}

// sidebarDrag is a sidebar row being dragged, by its key.
type sidebarDrag struct{ Key string }
