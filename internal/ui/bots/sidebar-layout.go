package bots

import (
	"encoding/json"
	"slices"
)

// SidebarUIKey is the profile ui setting that keeps the Bots sidebar between runs.
const SidebarUIKey = "gorcaBotsSidebar"

// sortCustom is the sort the owner's own order (Move up, Move down, drag) puts the list in.
const sortCustom = "Custom"

// SidebarLayout is what the Bots sidebar remembers: whether the section is folded, which bots'
// chats are folded, the sort and its filters, the folders, and the owner's own order of rows: bots by
// id, groups and folders by their row key.
type SidebarLayout struct {
	Folded       bool        `json:"folded,omitempty"`
	Collapsed    []string    `json:"collapsed,omitempty"`
	Sort         string      `json:"sort,omitempty"`
	HidePaused   bool        `json:"hidePaused,omitempty"`
	HideSleeping bool        `json:"hideSleeping,omitempty"`
	Order        []string    `json:"order,omitempty"`
	Folders      []BotFolder `json:"folders,omitempty"`
	Pins         []string    `json:"pins,omitempty"`
}

// ParseSidebarLayout reads the gorcaBotsSidebar ui setting; nil when none was saved or it is not
// one.
func ParseSidebarLayout(v any) *SidebarLayout {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out SidebarLayout
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	if !slices.Contains([]string{"", "Name", "Agent Activity", "Recent", sortCustom}, out.Sort) {
		out.Sort = ""
	}
	out.Folders = readFolders(out.Folders)
	return &out
}

// CurrentSidebarLayout is what to save now: the folds that are still on, the sort, the folders and the order.
func (s *State) CurrentSidebarLayout() SidebarLayout {
	out := SidebarLayout{Folded: s.Folded, Sort: s.view.order, HidePaused: s.view.hidePaused, HideSleeping: s.view.hideSleeping, Order: slices.Clone(s.order), Folders: cloneFolders(s.folders), Pins: slices.Clone(s.pins)}
	for id, on := range s.Collapsed {
		if on {
			out.Collapsed = append(out.Collapsed, id)
		}
	}
	slices.Sort(out.Collapsed)
	return out
}

// ApplySidebarLayout takes a saved layout in. It runs once, with the first answer, so a later
// reload never undoes a change made here.
func (s *State) ApplySidebarLayout(l *SidebarLayout) {
	if s.layoutRead {
		return
	}
	s.layoutRead = true
	if l == nil {
		return
	}
	s.Folded = l.Folded
	s.Collapsed = map[string]bool{}
	for _, id := range l.Collapsed {
		s.Collapsed[id] = true
	}
	s.view.order, s.view.hidePaused, s.view.hideSleeping = l.Sort, l.HidePaused, l.HideSleeping
	s.order, s.folders = slices.Clone(l.Order), cloneFolders(l.Folders)
	s.pins = slices.Clone(l.Pins)
}

// LayoutRead says whether the saved layout has been taken in (or none was saved).
func (s *State) LayoutRead() bool { return s.layoutRead }

// saveLayout hands the layout to the shell to keep. It runs only from a click that changed it,
// never from drawing.
func (s *State) saveLayout(cb Callbacks) {
	if cb.OnSidebarLayout != nil {
		cb.OnSidebarLayout(s.CurrentSidebarLayout())
	}
}

func (s *State) orderIndex(id string) int {
	if i := slices.Index(s.order, id); i >= 0 {
		return i
	}
	return len(s.order)
}
