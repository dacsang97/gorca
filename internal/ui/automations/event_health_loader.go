package automations

import (
	"maps"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/egoist/mygo/ui"
)

type eventOwner struct {
	machine, bot string
	epoch        uint64
}

// Deduplicate before looking up the owners in the bot catalog. A changed
// definition can add or remove a webhook without changing the owning bot.
func (s *State) eventOwners(machines []MachineInfo) map[eventOwner]int64 {
	s.Rev.Track()
	var wanted map[eventOwner]int64
	add := func(machine, bot string, updated int64) {
		if wanted == nil {
			wanted = make(map[eventOwner]int64)
		}
		key := eventOwner{machine: machine, bot: bot}
		wanted[key] = max(wanted[key], updated)
	}
	for i := range s.Rows {
		r := &s.Rows[i]
		if r.Automation.Bot != nil && len(r.Automation.On) > 0 && r.Automation.Enabled && !r.WaitClaimed {
			add(r.MachineID, r.Automation.Bot.BotID, r.Automation.UpdatedAt)
		}
	}
	d := &s.Editor
	if d.Open.Get() && d.hasEvents() && d.BotID.Get() != "" {
		add(d.MachineID.Get(), d.BotID.Get(), 0)
	}
	if len(wanted) == 0 {
		return nil
	}
	owners := make(map[eventOwner]int64, len(wanted))
	for _, m := range machines {
		if !m.Online {
			continue
		}
		for _, b := range m.Bots {
			key := eventOwner{machine: m.ID, bot: b.ID}
			if updated, ok := wanted[key]; ok && !b.Paused {
				key.epoch = b.ProfileEpoch
				owners[key] = updated
			}
		}
	}
	return owners
}

// The catalog, detail and editor share one read per host/bot. Keep at most
// four reads in flight, and never start a new batch after the page unmounts.
func (v *view) watchEventHealth(base *ui.Memo[[]MachineInfo]) *ui.Memo[[]MachineInfo] {
	type check struct {
		updated int64
		result  *EventHealth
		loading bool
	}
	checks := make(map[eventOwner]*check)
	var rev rx.Rev
	var pending []eventOwner
	var active int
	var stop func()
	c := ui.Current()
	ui.OnCleanup(func() {
		checks = nil
		pending = nil
		if stop != nil {
			stop()
		}
	})
	var pump func()
	pump = func() {
		for active < 4 && len(pending) > 0 {
			key := pending[0]
			pending = pending[1:]
			entry := checks[key]
			entry.loading = true
			active++
			v.cb.OnLoadEventHealth(key.machine, key.bot, func(health EventHealth) {
				active--
				if checks[key] == entry {
					entry.loading = false
					entry.result = &health
					rev.Touch()
				}
				pump()
			})
		}
		if active == 0 && len(checks) > 0 && stop == nil {
			stop = c.After(time.Minute, func() {
				stop = nil
				for key := range checks {
					pending = append(pending, key)
				}
				pump()
			})
		}
	}
	ui.WatchFunc(func() map[eventOwner]int64 { return v.s.eventOwners(base.Get()) }, func(wanted, _ map[eventOwner]int64) {
		pending = nil
		for key, entry := range checks {
			if updated, ok := wanted[key]; !ok || entry.updated != updated {
				delete(checks, key)
			}
		}
		for key, updated := range wanted {
			if checks[key] == nil {
				checks[key] = &check{updated: updated}
			}
			if entry := checks[key]; !entry.loading && entry.result == nil {
				pending = append(pending, key)
			}
		}
		if stop != nil && (len(pending) > 0 || len(checks) == 0) {
			stop()
			stop = nil
		}
		rev.Touch()
		pump()
	}, maps.Equal)
	return rx.DeriveDeep(func() []MachineInfo {
		machines := base.Get()
		if len(checks) == 0 {
			return machines
		}
		out := slices.Clone(machines)
		for i, m := range machines {
			copied := false
			for j, b := range m.Bots {
				entry := checks[eventOwner{m.ID, b.ID, b.ProfileEpoch}]
				if entry != nil && entry.result != nil {
					if !copied {
						out[i].Bots = slices.Clone(m.Bots)
						copied = true
					}
					out[i].Bots[j].Events = entry.result
				}
			}
		}
		return out
	}, &rev)
}
