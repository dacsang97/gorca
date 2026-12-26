package main

import "sync"

// windowUpdates bridges startup workers to Window.Update. Dropping even one
// refresh during the first frame would leave subsequent refreshes coalesced
// behind a callback that never runs.
type windowUpdates struct {
	mu      sync.Mutex
	update  func(func())
	pending []func()
}

func (u *windowUpdates) post(fn func()) {
	u.mu.Lock()
	update := u.update
	if update == nil {
		u.pending = append(u.pending, fn)
	}
	u.mu.Unlock()
	if update != nil {
		update(fn)
	}
}

// Window.Update only queues work, so newer posts cannot overtake the backlog.
func (u *windowUpdates) bind(update func(func())) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.update = update
	for _, fn := range u.pending {
		update(fn)
	}
	u.pending = nil
}
