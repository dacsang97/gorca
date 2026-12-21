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
// chats are folded, the sort and its filters, and the owner's own order of bots.
type SidebarLayout struct {
	Folded       bool     `json:"folded,omitempty"`
	Collapsed    []string `json:"collapsed,omitempty"`
	Sort         string   `json:"sort,omitempty"`
	HidePaused   bool     `json:"hidePaused,omitempty"`
	HideSleeping bool     `json:"hideSleeping,omitempty"`
	Order        []string `json:"order,omitempty"`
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
	if !slices.Contains([]string{"", "Agent Activity", "Recent", sortCustom}, out.Sort) {
		out.Sort = ""
	}
	return &out
}

// CurrentSidebarLayout is what to save now: the folds that are still on, the sort and the order.
func (s *State) CurrentSidebarLayout() SidebarLayout {
	out := SidebarLayout{Folded: s.Folded, Sort: s.view.order, HidePaused: s.view.hidePaused, HideSleeping: s.view.hideSleeping, Order: slices.Clone(s.order)}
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
	s.order = slices.Clone(l.Order)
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

// orderIndex places a bot in the owner's own order; bots it does not list follow, by name.
func (s *State) orderIndex(id string) int {
	if i := slices.Index(s.order, id); i >= 0 {
		return i
	}
	return len(s.order)
}

// moveBot puts id where the owner asked in the order shown now: visible is the list as drawn.
// It makes the owner's own order the sort. False when nothing moved.
func (s *State) moveBot(id string, visible []string, to func(from int) int) bool {
	from := slices.Index(visible, id)
	if from < 0 {
		return false
	}
	target := to(from)
	if target < 0 || target >= len(visible) || target == from {
		return false
	}
	next := slices.Clone(visible)
	next = slices.Delete(next, from, from+1)
	next = slices.Insert(next, target, id)
	// Bots the list hides keep their place after the ones shown.
	for _, other := range s.order {
		if !slices.Contains(next, other) {
			next = append(next, other)
		}
	}
	s.order, s.view.order = next, sortCustom
	return true
}

// moveBotBy moves a bot up (-1) or down (1) one place.
func (s *State) moveBotBy(id string, visible []string, delta int) bool {
	return s.moveBot(id, visible, func(from int) int { return from + delta })
}

// moveBotBefore puts a dragged bot just before the one it was dropped on.
func (s *State) moveBotBefore(id, before string, visible []string) bool {
	return s.moveBot(id, visible, func(from int) int {
		to := slices.Index(visible, before)
		if to < 0 || to == from {
			return from
		}
		if to > from {
			to--
		}
		return to
	})
}

type botRowDrag struct{ ID string }
