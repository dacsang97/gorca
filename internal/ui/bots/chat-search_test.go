package bots

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestOnlyRunningWorkersOfferStopAndItIsTheirOwnClick(t *testing.T) {
	b := Bot{ID: "a", Name: "Scout", Agent: "claude", ChatSessionID: "main"}
	s := NewState()
	s.SetBots([]Bot{b})
	var stopped []string
	cb := Callbacks{Palette: theme.Dark, LocalActions: LocalActions{OnStopWorker: func(_ Bot, w Work) { stopped = append(stopped, w.DispatchID) }}}
	work := []Work{
		{DispatchID: "d1", ChatID: "side", Title: "Fix login", WorkerStatus: "running"},
		{DispatchID: "d2", ChatID: "side", Title: "Old job", WorkerStatus: "gone"},
		{DispatchID: "d3", Title: "Unattached", WorkerStatus: "running"},
	}
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			v := newView(s, cb).about(func() Bot { return b })
			for _, w := range work {
				v.worker(w)
			}
		})
	}, 420, 400)
	t.Cleanup(func() { checkReactive(t, tt) })
	tt.Frame()
	if len(stopped) != 0 {
		t.Fatal("rendering stopped a worker")
	}
	if _, ok := tt.Find("Stop worker Old job"); ok {
		t.Fatal("a finished worker offers Stop")
	}
	if err := tt.Click("Stop worker Fix login"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	if err := tt.Click("Stop worker Unattached"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	if len(stopped) != 2 || stopped[0] != "d1" || stopped[1] != "d3" {
		t.Fatalf("stopped = %v", stopped)
	}
	if s.Tab != TabChat || s.ChatID != "" {
		t.Fatal("stopping must not open the worker's chat")
	}
}
