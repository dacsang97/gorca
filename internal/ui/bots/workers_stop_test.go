package bots

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestRunningWorkersCanBeStoppedOnlyByTheirOwnClick(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b1", Name: "Alpha", Agent: "claude"}})
	s.Phase6().Activity = ParseActivity(map[string]any{"recordedWorkers": []any{
		map[string]any{"dispatchId": "d1", "title": "Fix login", "status": "running"},
		map[string]any{"dispatchId": "d2", "title": "Old job", "status": "done"},
	}})
	b := s.Bots[0]
	var stopped []string
	cb := Callbacks{Palette: theme.Dark, OnStopWorker: func(_ Bot, _ ChatTreeChat, w ChatTreeWorker) { stopped = append(stopped, w.DispatchID) }}
	tester := ui.NewTester(func(c *ui.Context) { renderActivityPanel(c, s, b, theme.Dark, cb) }, 500, 600)
	tester.Frame()
	if len(stopped) != 0 {
		t.Fatal("rendering stopped a worker")
	}
	if _, ok := tester.Find("Stop worker Old job"); ok {
		t.Fatal("a finished worker offers Stop")
	}
	if err := tester.Click("Stop worker Fix login"); err != nil {
		t.Fatal(err)
	}
	if len(stopped) != 1 || stopped[0] != "d1" {
		t.Fatalf("stopped = %v", stopped)
	}
}
