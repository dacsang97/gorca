package shell

import (
	"errors"
	"fmt"
	"time"

	"github.com/dacsang97/gorca/internal/botbundle"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

// gatherBots reads the ticked bots' exports from their computers, one after another, while the
// dialog shows. Bots ticked meanwhile join in.
func (a *App) gatherBots(d *bots.BatchDraft) {
	if !d.StartGathering() {
		return
	}
	next := func() (e *bots.BatchEntry) {
		a.stepBatch(func() {
			if a.Bots.Batch == d {
				e = d.NextToGather()
			}
		})
		return e
	}
	go func() {
		for e := next(); e != nil; e = next() {
			var opened *bots.OpenBundle
			zip, err := a.fetchBotExport(e.Draft.Bot, func() bool {
				return askUI(a, func() bool { return a.Bots.Batch == d && e.Wanted() })
			})
			if err == nil {
				opened, err = bots.ReadBundle(zip)
			}
			if errors.Is(err, errExportClosed) {
				err = nil
			}
			a.stepBatch(func() { e.Gathered(opened, bundleReason(err)) })
		}
	}()
}

// stepBatch edits the Bots area's model from another goroutine and returns once that is done.
func (a *App) stepBatch(step func()) {
	done := make(chan struct{})
	a.changeBots(func() { step(); close(done) })
	<-done
}

func (a *App) saveBatchExport(d *bots.BatchDraft) {
	var bundles []botbundle.Bundle
	var folders []botbundle.BatchFolder
	a.stepBatch(func() { bundles, folders = d.Chosen() })
	now, title := time.Now(), fmt.Sprintf("Exported %d bots", len(bundles))
	if len(bundles) == 1 {
		title = "Exported " + bundles[0].Bot.Name
	}
	saved, err := a.saveBotZip("GOrca bots "+now.Format(time.DateOnly)+".zip", title, func() ([]byte, error) { return botbundle.WriteBatch(bundles, folders, now) })
	a.changeBots(func() {
		d.Working, d.Problem = false, bundleReason(err)
		if saved && a.Bots.Batch == d {
			a.Bots.Batch = nil
		}
	})
}

// importBatch makes the queued bots one after another. One that fails does not hold up the rest.
func (a *App) importBatch(d *bots.BatchDraft) {
	made := false
	for {
		var e *bots.BatchEntry
		var bundle botbundle.Bundle
		a.stepBatch(func() {
			if e = d.NextToCreate(); e != nil {
				bundle = e.Draft.Chosen()
			}
		})
		if e == nil {
			break
		}
		bot, notes, err := a.sendBotBundle(d.Machine, bundle)
		a.stepBatch(func() {
			if err != nil {
				e.NotCreated(importReason(err))
				return
			}
			made = true
			a.Bots.Created(d, e, bot.ID, notes, bots.Callbacks{OnSidebarLayout: a.saveSidebarLayout})
		})
	}
	if made {
		a.refreshBots(false, "")
	}
}
