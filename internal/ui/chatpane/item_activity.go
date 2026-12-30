package chatpane

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strconv"

	shlex "github.com/anmitsu/go-shlex"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// botUpdate is a receipt for a completed item mutation, not a live item snapshot.
// The original command and output remain available inside the turn disclosure.
type botUpdate struct {
	number             int
	title, status, ask string
	answered           bool
	count              int
}

func itemMutation(b *orcarpc.ChatBody) (botUpdate, bool) {
	if b.State != "completed" || (b.ExitCode != nil && *b.ExitCode != 0) || !bytes.Contains(b.Input, []byte("bot item ")) {
		return botUpdate{}, false
	}
	tool := summarizeTool(b.Name, b.Input)
	if tool.kind != toolShell {
		return botUpdate{}, false
	}
	args, err := shlex.Split(tool.target, true)
	if err != nil || len(args) < 5 || args[1] != "bot" || args[2] != "item" {
		return botUpdate{}, false
	}
	switch filepath.Base(args[0]) {
	case "orca", "gorca":
	default:
		return botUpdate{}, false
	}
	switch args[3] {
	case "set", "add", "done", "cancel", "comment", "link":
	default:
		return botUpdate{}, false
	}
	var u botUpdate
	if b.Output != nil {
		var result struct {
			Item struct {
				Number        int
				Title, Status string
				Questions     []struct{ Text string }
			}
		}
		if json.Unmarshal([]byte(b.Output.Head), &result) == nil && result.Item.Number > 0 {
			it := result.Item
			u.number, u.title, u.status = it.Number, it.Title, it.Status
			if args[3] == "set" && it.Status == "needs_you" && len(it.Questions) > 0 {
				u.ask = it.Questions[0].Text
			}
		}
	}
	// Some providers truncate the result before the question. Only use literal
	// arguments of a successful set, never text quoted inside another command.
	if args[3] == "set" && u.ask == "" && (u.status == "" || u.status == "needs_you") {
		if u.number == 0 {
			u.number, _ = strconv.Atoi(args[4])
		}
		for i, arg := range args[5:] {
			if arg == "--ask" && i+6 < len(args) {
				u.ask = args[i+6]
				break
			}
		}
	}
	return u, u.number > 0 && (u.ask != "" || u.title != "")
}

// Keep the last change to each item in a collapsed turn. Later transitions
// out of Needs you settle earlier asks, without consulting the current clock.
func (t *timeline) collectUpdates(rows []*orcarpc.ChatItem, folded, expanded map[string]bool) {
	var pending map[int]string
	type change struct {
		turn   string
		number int
	}
	var latest map[change]string
	for _, it := range rows {
		if it.Body.Kind != "tool-call" || !folded[it.ItemID] {
			continue
		}
		u, ok := itemMutation(&it.Body)
		if !ok {
			continue
		}
		if t.updates == nil {
			t.updates = make(map[string]botUpdate)
			pending = make(map[int]string)
			latest = make(map[change]string)
		}
		if prior := pending[u.number]; prior != "" && u.status != "" && u.status != "needs_you" {
			old := t.updates[prior]
			old.answered = true
			t.updates[prior] = old
			delete(pending, u.number)
		}
		turn := it.TurnItemID()
		if expanded[turn] {
			continue
		}
		key := change{turn, u.number}
		if prev := latest[key]; prev != "" {
			if t.updates[prev].ask != "" && u.ask == "" {
				continue
			}
			delete(t.updates, prev)
		}
		latest[key] = it.ItemID
		t.updates[it.ItemID] = u
		if u.ask != "" {
			pending[u.number] = it.ItemID
		}
	}
	if len(t.updates) < 2 {
		return
	}
	// Summarize consecutive informational receipts, leaving each question
	// independently actionable. Expanding the turn exposes all original rows.
	var first string
	for _, it := range rows {
		u, ok := t.updates[it.ItemID]
		if !ok || u.ask != "" {
			if !folded[it.ItemID] || ok || it.Body.Kind == "diff" {
				first = ""
			}
			continue
		}
		if first == "" || t.byID[first].TurnItemID() != it.TurnItemID() {
			first = it.ItemID
			u.count = 1
			t.updates[first] = u
			continue
		}
		head := t.updates[first]
		head.count++
		t.updates[first] = head
		delete(t.updates, it.ItemID)
	}
}

func (v *view) renderUpdate(u botUpdate) {
	p, s := v.p, v.s
	label, text := "Updated", u.title
	ink := p.TextMuted
	glyph := icons.Layers
	switch {
	case u.answered:
		label, text, glyph = "Answered", u.ask, icons.Check
	case u.ask != "":
		label, text, ink, glyph = "Needs you", u.ask, style.Hex("#f97316"), nil
	case u.count > 1:
		label = strconv.Itoa(u.count) + " updates"
	case u.status == "done":
		label, glyph = "Done", icons.Check
	case u.status == "planned":
		label = "Planned"
	case u.status == "working":
		label = "In progress"
	case u.status == "waiting":
		label = "Waiting"
	case u.status == "canceled":
		label = "Canceled"
	}
	link := "item:" + strconv.Itoa(u.number)
	ui.DynamicOn(func() bool { return u.count < 2 && s.MDOpts.OnLink != nil && s.ItemLinks != nil && s.ItemLinks() }, func(active bool) {
		line := rowLine(func() string { return label + ": " + text }, active).Style(style.MinHeight(34)).Tooltip(func() string { return "#" + strconv.Itoa(u.number) + " · " + text })
		if active {
			line.OnClick(func() { s.MDOpts.OnLink(link) })
		}
		line.Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
				if glyph != nil {
					ui.Icon(glyph).Style(style.Width(15), style.Height(15), style.NoShrink(true), style.TextColor(ink))
				} else {
					ui.Box().Style(style.Width(10), style.Height(10), style.Margin(0, 3), style.NoShrink(true), style.Radius(theme.RadiusPill), style.Background(ink))
				}
				ui.Text(label).Style(style.FontSize(theme.FontSM), style.TextColor(ink), style.SingleLine(true), style.NoShrink(true))
				color := p.TextMuted
				if glyph == nil {
					color = p.TextPrimary
				}
				ui.Text(text).Style(style.FontSize(theme.FontMD), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"), rowInk(color, p.TextPrimary))
				if active && !u.answered {
					ui.Icon(icons.ArrowUp).Style(style.Rotate(45), style.Width(13), style.Height(13), style.NoShrink(true), rowInk(p.TextMuted, p.TextPrimary))
				}
			})
		})
	})
}
