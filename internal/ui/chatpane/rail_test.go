package chatpane

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestPromptRail(t *testing.T) {
	for i := range 151 {
		marks := railIndices(151, 35, i)
		if len(marks) != 20 || marks[0] != 0 || marks[19] != 150 || !slices.Contains(marks, i) || !slices.IsSorted(marks) {
			t.Fatal(i, marks)
		}
	}
	var rows []obj
	for i := 1; i <= 30; i++ {
		rows = append(rows, row(fmt.Sprint(i), i, userMsg(fmt.Sprintf("Message %d", i))))
	}
	s := newChat(t, snapshot(t, false, nil, rows...))
	tt := pane(t, s, &Callbacks{Palette: theme.Light}, 375, 550)
	tt.Frame()
	tt.Frame()
	if err := tt.Click("Go to prompt 1"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	tt.Frame()
	if first, _ := s.list.Visible(); first != 0 {
		t.Fatal(first)
	}
	savePNG(t, "rail-light", tt)
}
