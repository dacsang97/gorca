// Package rx connects state kept in plain Go values to the signals views follow.
//
// A view runs once; what it shows afterwards follows signals. A model that
// keeps its state in plain fields holds a Rev and calls Touch after changing
// them. Views read the model through Derive, whose readers wake only when the
// derived value differs, so a touch costs a few comparisons, not a rebuild.
package rx

import (
	"reflect"

	"github.com/egoist/mygo/ui"
)

// Rev counts the changes of a model kept in plain Go values. The zero value
// is ready to use. All its methods run on the UI thread.
type Rev struct {
	sig *ui.Signal[uint64]
	n   uint64
}

func (r *Rev) signal() *ui.Signal[uint64] {
	if r.sig == nil {
		r.sig = ui.NewSignal(r.n)
	}
	return r.sig
}

// Touch tells the views reading the model that it changed.
func (r *Rev) Touch() {
	r.n++
	r.signal().Set(r.n)
}

// Track subscribes the binding, memo or effect running to the model.
func (r *Rev) Track() { r.signal().Get() }

// Derive returns a memo of what fn reads from the models of revs. Its readers
// wake only when the value changes. Like any memo it belongs to the view that
// makes it: do not keep it on a model.
func Derive[T comparable](fn func() T, revs ...*Rev) *ui.Memo[T] {
	return ui.NewMemo(func() T {
		track(revs)
		return fn()
	})
}

// DeriveDeep is Derive for values == cannot compare, as slices of rows. Give
// it copies: a value sharing memory the model edits in place always looks
// unchanged.
func DeriveDeep[T any](fn func() T, revs ...*Rev) *ui.Memo[T] {
	return ui.NewMemoFunc(func() T {
		track(revs)
		return fn()
	}, func(a, b T) bool { return reflect.DeepEqual(a, b) })
}

func track(revs []*Rev) {
	for _, r := range revs {
		r.Track()
	}
}

// Mirror returns a signal that follows get, for a widget that edits a value a
// plain model owns: write the user's edits back in the widget's change handler.
func Mirror[T comparable](get func() T) *ui.Signal[T] {
	sig := ui.NewSignal(ui.Untrack(get))
	ui.Watch(get, func(v, _ T) { sig.Set(v) })
	return sig
}

// On calls an optional condition: nil is false.
func On(cond func() bool) bool { return cond != nil && cond() }

// Not negates an optional condition.
func Not(cond func() bool) func() bool { return func() bool { return !On(cond) } }

// Const is a condition or value that never changes.
func Const[T any](v T) func() T { return func() T { return v } }
