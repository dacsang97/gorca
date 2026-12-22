package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ToolEditor belongs to one dialog. Async results never populate a different bot's draft.
type ToolEditor struct {
	Name, Source, URL, Command     string
	Args                           []string
	Version                        int
	Remote, Loading, Saving, Saved bool
	Error                          string
}

func (e *ToolEditor) source() *string {
	switch {
	case e.Name == "":
		return &e.Source
	case e.Remote:
		return &e.URL
	}
	return &e.Command
}

// toolEditor is the dialog of e, the same from when it opens to when it closes.
func (v *view) toolEditor(e *ToolEditor) {
	d, cb := v.prefs(), v.cb
	editing := e.Name != ""
	open := ui.NewSignal(true)
	closed := func() {
		if d.editor == e {
			v.change(func() { d.editor = nil })
		}
	}
	ui.Watch(v.read(func() bool { return e.Saved }), func(saved, _ bool) {
		if saved {
			open.Set(false)
		}
	})
	uikit.Modal(open, v.p, uikit.ModalProps{
		Title: choose(editing, "Edit tool", "Add a tool"), OkText: choose(editing, "Save", "Add tool"),
		SubtitleFunc: func() string {
			b := v.bot()
			subtitle := "Only " + b.Name + " gets it, in addition to your own tools."
			if b.Agent == "omp" {
				subtitle += " Oh My Pi won’t use MCP tools until you switch agents."
			}
			return subtitle
		},
		OkDisabled: v.read(func() bool {
			return e.Loading || e.Saving || strings.TrimSpace(*e.source()) == "" || cb.SaveTool == nil
		}),
		OnOk:    func() { v.change(func() { cb.SaveTool(v.bot(), e) }) },
		OnClose: closed,
	}, func() { v.toolFields(e) })
}

func (v *view) toolFields(e *ToolEditor) {
	const (
		ready = iota
		saving
		loading
		unread
	)
	ui.DynamicOn(v.read(func() int {
		switch {
		case e.Saving:
			return saving
		case e.Loading:
			return loading
		case e.Name != "" && e.Version == 0:
			return unread
		}
		return ready
	}), func(state int) {
		switch state {
		case saving:
			v.panelNote("Saving…")
			return
		case loading:
			v.panelNote("Reading tool details…")
			return
		}
		problem := v.read(func() string { return e.Error })
		ui.Show(func() bool { return problem() != "" }, func() { ui.Text(problem).Style(v.small(v.p.Warning)) })
		if state == unread {
			return
		}
		source := e.source()
		field := func(key, label, hint string) {
			v.input(func() string { return *source }, func(text string) { *source = text }, uikit.InputProps{Label: label, Placeholder: hint, AutoFocus: true}).Key(key)
		}
		switch {
		case e.Name == "":
			field("tool-source", "Tool command or URL", "https://… or npx …")
		case e.Remote:
			field("tool-url", "URL", "https://…")
		default:
			field("tool-command", "Command", "Command")
			v.toolArgs(e)
		}
	})
}

func (v *view) toolArgs(e *ToolEditor) {
	places := ui.NewMemoFunc(v.read(func() []int {
		places := make([]int, len(e.Args))
		for i := range places {
			places[i] = i
		}
		return places
	}), slices.Equal)
	ui.For(places, func(i int) int { return i }, func(i int) {
		ui.Row().Key(fmt.Sprintf("arg-%d", i)).Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
			// The last place reads once more as its argument goes.
			v.input(func() string {
				if i < len(e.Args) {
					return e.Args[i]
				}
				return ""
			}, func(text string) {
				if i < len(e.Args) {
					e.Args[i] = text
				}
			}, uikit.InputProps{Label: fmt.Sprintf("Argument %d", i+1), Placeholder: "Argument", Grow: true}).Key(fmt.Sprintf("value-%d", i))
			v.panelIcon(fmt.Sprintf("Remove argument %d", i+1), icons.Close, func() {
				if i < len(e.Args) {
					e.Args = slices.Delete(e.Args, i, i+1)
				}
			})
		})
	})
	v.action("add-arg", "Add argument", nil, func() { e.Args = append(e.Args, "") })
}
