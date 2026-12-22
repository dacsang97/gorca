package splittree

import (
	"strconv"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/egoist/mygo/ui"
)

// shape is the structure of the tree without what panes and splits hold: a
// leaf keyed by its pane ID, or a split keyed by its node ID.
type shape struct {
	key           string
	axis          Axis
	first, second *shape
}

// arrangement is what the workbench shows: the tree, or one zoomed pane of it.
type arrangement struct {
	root   *shape
	zoomed string
}

func (l *Layout) arrangement() arrangement {
	l.Lock()
	defer l.Unlock()
	if l.Root == nil {
		return arrangement{}
	}
	a := arrangement{root: shapeOf(l.Root, splitKeys(l.Root))}
	if l.FindPane(l.ZoomedPaneID) != nil {
		a.zoomed = l.ZoomedPaneID
	}
	return a
}

func shapeOf(n *Node, keys map[*Node]string) *shape {
	if n == nil {
		return nil
	}
	if !n.IsSplit {
		return &shape{key: n.PaneID}
	}
	axis := AxisHorizontal
	if n.Axis == AxisVertical {
		axis = AxisVertical
	}
	return &shape{key: keys[n], axis: axis, first: shapeOf(n.First, keys), second: shapeOf(n.Second, keys)}
}

// splitKeys names every split by its ID. A saved file may miss an ID or hold
// one twice: such a split is named by its place in the walk.
func splitKeys(root *Node) map[*Node]string {
	keys, seen := map[*Node]string{}, map[string]bool{}
	var walk func(*Node)
	walk = func(n *Node) {
		if n == nil || !n.IsSplit {
			return
		}
		key := n.ID
		if key == "" || seen[key] {
			key += "#" + strconv.Itoa(len(keys))
		}
		keys[n], seen[key] = key, true
		walk(n.First)
		walk(n.Second)
	}
	walk(root)
	return keys
}

// withSplit runs fn with the split named key, if the tree still has it.
func (l *Layout) withSplit(key string, fn func(*Node)) {
	l.Lock()
	defer l.Unlock()
	for n, k := range splitKeys(l.Root) {
		if k == key {
			fn(n)
			return
		}
	}
}

type splitItem struct {
	key  string
	axis Axis
}

func (a arrangement) panes() []string {
	var out []string
	a.root.walk(func(n *shape) {
		if n.axis == "" {
			out = append(out, n.key)
		}
	})
	return out
}

func (a arrangement) splits() []splitItem {
	var out []splitItem
	a.root.walk(func(n *shape) {
		if n.axis != "" {
			out = append(out, splitItem{n.key, n.axis})
		}
	})
	return out
}

func (n *shape) walk(fn func(*shape)) {
	if n == nil {
		return
	}
	fn(n)
	n.first.walk(fn)
	n.second.walk(fn)
}

// workbench keeps one element per pane and per split and moves them into each
// other as the tree changes, so no pane is made anew because another one split,
// closed, moved or zoomed.
type workbench struct {
	arrangement *ui.Memo[arrangement]
	// tree holds the root of the tree, zoom the zoomed pane. New elements are
	// made in pool, and those of a split that goes wait there for their place.
	tree, zoom, pool ui.Element
	panes            map[string]*placed
	splits           map[string]*splitView
}

// placed is an element and where it is now.
type placed struct {
	el, parent ui.Element
}

type splitView struct {
	placed
	slots [2]ui.Element
}

func (w *workbench) move(v *placed, parent ui.Element) {
	if v.parent != parent && v.el.ReparentTo(parent) {
		v.parent = parent
	}
}

// sync puts every element where the arrangement has it. Rows are made and
// changes heard in no fixed order, so it skips what is not made yet: the row
// making it calls sync again.
func (w *workbench) sync() {
	a := w.arrangement.Peek()
	zoomed := a.zoomed != "" && w.panes[a.zoomed] != nil
	// Shown before the moves: an element moved into a hidden one loses the focus.
	if zoomed {
		w.zoom.Hidden(false)
	} else {
		w.tree.Hidden(false)
	}
	var place func(n *shape, parent ui.Element)
	place = func(n *shape, parent ui.Element) {
		if n == nil {
			return
		}
		if n.axis == "" {
			v := w.panes[n.key]
			if v == nil {
				return
			}
			if n.key == a.zoomed {
				parent = w.zoom
			}
			w.move(v, parent)
			return
		}
		if v := w.splits[n.key]; v != nil {
			w.move(&v.placed, parent)
			place(n.first, v.slots[0])
			place(n.second, v.slots[1])
		}
	}
	place(a.root, w.tree)
	w.tree.Hidden(zoomed)
	w.zoom.Hidden(!zoomed)
}

// addPane and addSplit keep an element made in the pool for as long as the row
// making it lasts.
func (w *workbench) addPane(id string, render func() ui.Element) {
	v := &placed{parent: w.pool}
	w.pool.Children(func() { v.el = render() })
	w.panes[id] = v
	ui.OnCleanup(func() {
		if w.panes[id] == v {
			delete(w.panes, id)
		}
		v.el.Remove()
	})
	w.sync()
}

func (w *workbench) addSplit(key string, render func() (el, first, second ui.Element)) {
	v := &splitView{placed: placed{parent: w.pool}}
	w.pool.Children(func() { v.el, v.slots[0], v.slots[1] = render() })
	w.splits[key] = v
	ui.OnCleanup(func() {
		if w.splits[key] == v {
			delete(w.splits, key)
		}
		// Removing the split removes what is in it.
		for _, slot := range v.slots {
			for _, pane := range w.panes {
				if pane.parent == slot {
					w.move(pane, w.pool)
				}
			}
			for _, split := range w.splits {
				if split.parent == slot {
					w.move(&split.placed, w.pool)
				}
			}
		}
		v.el.Remove()
	})
	w.sync()
}

func newWorkbench(layout *Layout) *workbench {
	return &workbench{
		arrangement: rx.DeriveDeep(layout.arrangement, &layout.Rev),
		panes:       map[string]*placed{},
		splits:      map[string]*splitView{},
	}
}
