package chatpane

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/linediff"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// toolKind groups the tools of every agent by what they do.
type toolKind int

const (
	toolOther toolKind = iota
	toolShell
	toolRead
	toolEdit
	toolWrite
	toolDelete
	toolSearch
	toolList
	toolFetch
	toolWebSearch
	toolAgent
	toolPlan
	toolThink
	toolMCP
)

// toolSummary is a tool call in a line: what it does and to what.
type toolSummary struct {
	kind toolKind
	// target is the command, path, pattern, address or task.
	target string
	// name is the tool's own name, shown for kinds without a verb.
	name string
}

var toolKinds = map[string]toolKind{
	"bash": toolShell, "shell": toolShell, "exec": toolShell, "execute": toolShell, "exec_command": toolShell,
	"local_shell": toolShell, "run_terminal_cmd": toolShell, "run_command": toolShell, "run_shell_command": toolShell,
	"command": toolShell, "terminal": toolShell, "commandexecution": toolShell,

	"read": toolRead, "read_file": toolRead, "view_file": toolRead, "view": toolRead, "cat": toolRead,
	"readfile": toolRead, "notebookread": toolRead, "read_many_files": toolRead,

	"edit": toolEdit, "multiedit": toolEdit, "str_replace": toolEdit, "str_replace_editor": toolEdit,
	"str_replace_based_edit_tool": toolEdit, "apply_patch": toolEdit, "patch": toolEdit, "edit_file": toolEdit,
	"replace": toolEdit, "notebookedit": toolEdit, "replace_file_content": toolEdit,
	"multi_replace_file_content": toolEdit, "filechange": toolEdit, "move": toolEdit,

	"write": toolWrite, "write_file": toolWrite, "create_file": toolWrite, "write_to_file": toolWrite,
	"create": toolWrite,

	"delete": toolDelete, "delete_file": toolDelete, "remove_file": toolDelete,

	"grep": toolSearch, "glob": toolSearch, "search": toolSearch, "grep_search": toolSearch,
	"find_by_name": toolSearch, "find": toolSearch, "codebase_search": toolSearch, "file_search": toolSearch,
	"search_files": toolSearch, "rg": toolSearch, "search_file_content": toolSearch,

	"ls": toolList, "list": toolList, "list_dir": toolList, "list_directory": toolList, "list_files": toolList,

	"webfetch": toolFetch, "web_fetch": toolFetch, "fetch": toolFetch, "read_url_content": toolFetch,
	"fetch_url": toolFetch,

	"websearch": toolWebSearch, "web_search": toolWebSearch, "search_web": toolWebSearch, "web search": toolWebSearch,

	"task": toolAgent, "agent": toolAgent, "subagent": toolAgent, "spawn_agent": toolAgent,
	"dispatch_agent": toolAgent, "collabagenttoolcall": toolAgent, "spawnagent": toolAgent,

	"todowrite": toolPlan, "todo_write": toolPlan, "update_plan": toolPlan, "update_steps": toolPlan, "todo": toolPlan,

	"think": toolThink,
}

// inputKeys are the fields of a tool's input that hold its target, most
// telling first.
var inputKeys = map[toolKind][]string{
	toolShell:     {"command", "cmd", "script", "commandLine"},
	toolRead:      {"file_path", "path", "filePath", "absolute_path", "notebook_path", "target_file", "filename", "file"},
	toolEdit:      {"file_path", "path", "filePath", "absolute_path", "notebook_path", "target_file", "filename", "file"},
	toolWrite:     {"file_path", "path", "filePath", "absolute_path", "target_file", "filename", "file"},
	toolDelete:    {"file_path", "path", "filePath", "absolute_path", "target_file", "filename", "file"},
	toolSearch:    {"pattern", "query", "regex", "glob", "name", "include"},
	toolList:      {"path", "dir", "directory", "dir_path", "target_directory"},
	toolFetch:     {"url", "uri", "href"},
	toolWebSearch: {"query", "q", "search_term"},
	toolAgent:     {"description", "title", "task", "prompt", "subagent_type"},
	toolOther:     {"description", "title", "query", "path", "file_path", "url", "command", "name"},
	toolMCP:       {"query", "title", "name", "path", "url", "id"},
}

// summarizeTool reads what a tool call does from its name and its input.
func summarizeTool(name string, input json.RawMessage) toolSummary {
	sum := toolSummary{name: name}
	if server, tool, ok := mcpName(name); ok {
		sum.kind, sum.name = toolMCP, tool+" · "+server
	} else {
		sum.kind = toolKinds[strings.ToLower(name)]
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil {
		return sum
	}
	if sum.kind == toolEdit {
		// A patch over several files names them in a list.
		var changes []struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(fields["changes"], &changes) == nil && len(changes) > 0 {
			sum.target = changes[0].Path
			if len(changes) > 1 {
				sum.target = strconv.Itoa(len(changes)) + " files"
			}
			return sum
		}
	}
	for _, key := range inputKeys[sum.kind] {
		if text := scalarText(fields[key]); text != "" {
			sum.target = text
			break
		}
	}
	switch sum.kind {
	case toolSearch:
		if where := scalarText(fields["path"]); where != "" && sum.target != "" {
			sum.target += " in " + where
		}
	case toolFetch:
		sum.target = strings.TrimPrefix(strings.TrimPrefix(sum.target, "https://"), "http://")
	case toolAgent, toolOther, toolMCP:
		sum.target = firstLine(sum.target)
	}
	return sum
}

// mcpName splits `mcp__server__tool`.
func mcpName(name string) (server, tool string, ok bool) {
	rest, found := strings.CutPrefix(name, "mcp__")
	if !found {
		return "", "", false
	}
	server, tool, ok = strings.Cut(rest, "__")
	return server, tool, ok && server != "" && tool != ""
}

// scalarText reads a string, or a command given as its arguments. A shell
// wrapper (`bash -lc "…"`) gives the script it runs.
func scalarText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var args []string
	if json.Unmarshal(raw, &args) != nil || len(args) == 0 {
		return ""
	}
	if len(args) == 3 && strings.HasPrefix(args[1], "-") && strings.HasSuffix(args[1], "c") {
		return strings.TrimSpace(args[2])
	}
	return strings.Join(args, " ")
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return line
}

// verb is the summary's action in the tense of the call's state.
func (t toolSummary) verb(state string) string {
	var doing, done, tried string
	switch t.kind {
	case toolShell:
		doing, done, tried = "Running", "Ran", "Tried to run"
	case toolRead:
		doing, done, tried = "Reading", "Read", "Tried to read"
	case toolEdit:
		doing, done, tried = "Editing", "Edited", "Tried to edit"
	case toolWrite:
		doing, done, tried = "Writing", "Wrote", "Tried to write"
	case toolDelete:
		doing, done, tried = "Deleting", "Deleted", "Tried to delete"
	case toolSearch:
		doing, done, tried = "Searching", "Searched", "Tried to search"
	case toolList:
		doing, done, tried = "Listing", "Listed", "Tried to list"
	case toolFetch:
		doing, done, tried = "Fetching", "Fetched", "Tried to fetch"
	case toolWebSearch:
		doing, done, tried = "Searching the web", "Searched the web", "Tried to search the web"
	case toolPlan:
		doing, done, tried = "Updating the plan", "Updated the plan", "Tried to update the plan"
	case toolThink:
		doing, done, tried = "Thinking", "Thought", "Thought"
	case toolAgent:
		return "Agent"
	default:
		return t.name
	}
	switch state {
	case "running":
		return doing
	case "failed":
		return tried
	}
	return done
}

func (t toolSummary) icon() *ui.SVG {
	switch t.kind {
	case toolShell:
		return icons.Terminal
	case toolRead:
		return icons.ChatRead
	case toolEdit, toolWrite:
		return icons.ChatEdit
	case toolDelete:
		return icons.Trash
	case toolSearch:
		return icons.Search
	case toolList:
		return icons.Folder
	case toolFetch, toolWebSearch:
		return icons.Globe
	case toolAgent:
		return icons.Bot
	case toolPlan:
		return icons.ChatPlan
	case toolThink:
		return icons.ChatThinking
	case toolMCP:
		return icons.ChatPlug
	}
	return icons.ChatTool
}

// code reports whether the target reads as code: a command, a path, a pattern.
func (t toolSummary) code() bool {
	switch t.kind {
	case toolShell, toolRead, toolEdit, toolWrite, toolDelete, toolSearch, toolList:
		return true
	}
	return false
}

// path reports whether the target is a file path, whose end tells most.
func (t toolSummary) path() bool {
	switch t.kind {
	case toolRead, toolEdit, toolWrite, toolDelete, toolList:
		return true
	}
	return false
}

// rowDerived is what showing a row reads out of its body, kept for as long
// as the journal holds the same row object. A row that changed otherwise,
// as by more output, keeps what was read of its input and its patch.
type rowDerived struct {
	item *orcarpc.ChatItem
	tool toolSummary
	// input is a tool's input as its detail shows it.
	input string
	// files are the diff a diff row carries, or, once inputFiles read them,
	// the diffs a tool's own input describes.
	files     []fileDiff
	filesRead bool
	plan      []planTask
}

// inputFiles are the diffs a tool row's input describes.
func (d *rowDerived) inputFiles() []fileDiff {
	if !d.filesRead {
		d.files, d.filesRead = inputDiffs(d.tool, d.item.Body.Input), true
	}
	return d.files
}

// shownLimit bounds the text of one block of a row's detail.
const shownLimit = 96 << 10

func (s *SessionState) derive(it *orcarpc.ChatItem) *rowDerived {
	was := s.derived[it.ItemID]
	if was != nil && was.item == it {
		return was
	}
	d := &rowDerived{item: it}
	body := &it.Body
	same := was != nil && was.item.Body.Kind == body.Kind
	switch body.Kind {
	case "tool-call":
		if same && was.item.Body.Name == body.Name && bytes.Equal(was.item.Body.Input, body.Input) {
			d.tool, d.input, d.files, d.filesRead = was.tool, was.input, was.files, was.filesRead
			break
		}
		d.tool = summarizeTool(body.Name, body.Input)
		d.input = toolInputText(d.tool, body.Input)
	case "diff":
		if same && body.Patch != nil && was.item.Body.Patch != nil &&
			was.item.Body.Path == body.Path && was.item.Body.Patch.Head == body.Patch.Head {
			d.files = was.files
			break
		}
		if body.Patch != nil {
			d.files = []fileDiff{parsedDiff(body.Path, body.Patch.Head)}
		}
	case "status":
		d.plan = parsePlan(body.Text)
	}
	s.derived[it.ItemID] = d
	return d
}

// toolInputText is a tool's input for reading: the command of a shell
// call, indented JSON otherwise.
func toolInputText(sum toolSummary, input json.RawMessage) string {
	if sum.kind == toolShell && sum.target != "" {
		return clip(sum.target)
	}
	trimmed := bytes.TrimSpace(input)
	if len(trimmed) == 0 || string(trimmed) == "{}" || string(trimmed) == "null" {
		return ""
	}
	var out bytes.Buffer
	if json.Indent(&out, trimmed, "", "  ") != nil {
		return clip(string(trimmed))
	}
	return clip(out.String())
}

// clip cuts text for drawing at shownLimit, on a character.
func clip(text string) string {
	if len(text) <= shownLimit {
		return text
	}
	cut := shownLimit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// toolDiffs are the diffs to show for a tool row: those of its diff rows,
// or else the ones its input describes.
func (s *SessionState) toolDiffs(it *orcarpc.ChatItem) (rows []string, files []*fileDiff) {
	for _, kid := range s.tl.children[it.ItemID] {
		if kid.Body.Kind == "diff" {
			rows = append(rows, kid.ItemID)
			files = appendFiles(files, s.derive(kid).files)
		}
	}
	if len(rows) == 0 {
		files = appendFiles(nil, s.derive(it).inputFiles())
	}
	return rows, files
}

func appendFiles(to []*fileDiff, files []fileDiff) []*fileDiff {
	for i := range files {
		to = append(to, &files[i])
	}
	return to
}

func (r item) renderTool() {
	s, p, cb := r.s, r.p, r.cb
	sum := ui.NewMemo(func() toolSummary { return s.derive(r.it.Get()).tool })
	input := r.textMemo(func(it *orcarpc.ChatItem) string { return s.derive(it).input })
	state := ui.NewMemo(func() string {
		if at := r.body().State; at != "running" || r.working.Get() {
			return at
		}
		// Nothing runs once the agent stopped, whatever the row last said.
		return "completed"
	})
	diffRows := r.rowIDs(func() []string { rows, _ := s.toolDiffs(r.it.Get()); return rows })
	files := ui.NewMemoFunc(func() []*fileDiff {
		s.shown.Track()
		_, files := s.toolDiffs(r.it.Get())
		return files
	}, slices.Equal)
	kids := r.rowIDs(func() []string {
		var ids []string
		for _, kid := range s.tl.children[r.id] {
			if kid.Body.Kind != "diff" {
				ids = append(ids, kid.ItemID)
			}
		}
		return ids
	})
	output := func() *orcarpc.ChatItem {
		if it := r.it.Get(); it.Body.Output != nil && it.Body.Output.Head != "" {
			return it
		}
		return nil
	}
	// A row with nothing under it is a plain line, not a fold.
	folds := ui.NewMemo(func() bool {
		return len(files.Get()) > 0 || input.Get() != "" || len(kids.Get()) > 0 || len(diffRows.Get()) > 0 || output() != nil ||
			(r.it.Get().Shortened && cb.OnLoadRow != nil)
	})
	open := follow(s, func() bool { return folds.Get() && s.open(r.id, false) })
	label := func() string {
		of, at := sum.Get(), state.Get()
		text := of.verb(at)
		if of.target != "" {
			text += " " + of.target
		}
		if at == "failed" {
			// Only the glyph's color says so on screen.
			text += ", failed"
		}
		return text
	}
	ui.Column().Style(style.Width(style.Fill), style.Padding(1, 0, 1, 0)).Children(func() {
		ui.DynamicOn(folds.Get, func(folds bool) {
			line := rowLine(label, folds)
			if folds {
				line.OnClick(r.toggle)
			}
			line.Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(rowGap)).Children(func() {
					renderToolGlyph(sum, state, p)
					renderToolWords(sum, state, p)
					diffStat(files.Get, p)
					exit := ui.NewMemo(func() int {
						if code := r.body().ExitCode; code != nil {
							return *code
						}
						return 0
					})
					ui.Show(func() bool { return exit.Get() != 0 }, func() {
						ui.Text(func() string { return "exit " + strconv.Itoa(exit.Get()) }).Style(style.FontSize(theme.FontXS), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
					})
					if folds {
						chevron(open, p)
					}
				})
			})
		})
		ui.Show(open, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(4, 0, 8, rowIndent), style.Gap(8)).Children(func() {
				ui.For(diffRows, func(id string) string { return id }, func(id string) { r.row(id, true).renderDiff(true) })
				eachIndexed(func() []*fileDiff {
					if len(diffRows.Get()) > 0 {
						return nil
					}
					return files.Get()
				}, func(i int, f *fileDiff) {
					r.renderFileDiff(foldKey(r.id, i), rx.Const(f), true, nil)
				})
				// An edit's input is the change its diff already shows.
				ui.Show(func() bool { return len(files.Get()) == 0 && input.Get() != "" }, func() {
					codeBlock(func() string {
						if sum.Get().kind == toolShell {
							return "Command"
						}
						return "Input"
					}, input, p)
				})
				ui.For(kids, func(id string) string { return id }, func(id string) {
					ui.Column().Style(style.Width(style.Fill)).Children(func() { r.renderItem(id, true) })
				})
				ui.Show(func() bool { return output() != nil }, func() {
					codeBlock(func() string {
						it := output()
						if it == nil || !it.Body.Output.Truncated {
							return "Output"
						}
						out := it.Body.Output
						return fmt.Sprintf("Output · first %s of %s", byteSize(len(out.Head)), byteSize(out.ByteLength))
					}, ui.NewMemo(func() string {
						if it := output(); it != nil {
							return clip(it.Body.Output.Head)
						}
						return ""
					}), p)
				})
				r.renderRest()
			})
		})
	})
}

func renderToolGlyph(sum *ui.Memo[toolSummary], state *ui.Memo[string], p theme.Palette) {
	type mark struct {
		glyph           *ui.SVG
		running, failed bool
	}
	ui.DynamicOn(func() mark {
		return mark{sum.Get().icon(), state.Get() == "running", state.Get() == "failed"}
	}, func(m mark) {
		ink := p.TextMuted
		if m.failed {
			ink = p.Danger
		}
		if m.running {
			uikit.Spinner(rowGlyph, ink)
			return
		}
		ui.Icon(m.glyph).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(ink), style.NoShrink(true))
	})
}

func renderToolWords(sum *ui.Memo[toolSummary], state *ui.Memo[string], p theme.Palette) {
	// A shell call reads as its command alone.
	ui.Show(func() bool { return sum.Get().kind != toolShell || sum.Get().target == "" }, func() {
		ui.Text(func() string { return sum.Get().verb(state.Get()) }).
			Style(style.FontSize(theme.FontBase), style.SingleLine(true), style.NoShrink(true), rowInk(p.TextMuted, p.TextSecondary))
	})
	type face struct{ shown, code, path bool }
	ui.DynamicOn(func() face {
		of := sum.Get()
		return face{of.target != "", of.code(), of.path()}
	}, func(f face) {
		if !f.shown {
			return
		}
		target := ui.Text(func() string { return sum.Get().target }).
			Style(style.FontSize(theme.FontBase), style.SingleLine(true), style.Shrink(1), style.MinWidth(0), rowInk(p.TextSecondary, p.TextPrimary))
		if f.code {
			target.Style(style.Font("monospace"), style.FontSize(theme.FontSM))
		}
		if f.path {
			target.TruncateStart()
		}
	})
}

// renderRest reads a shortened row whole while its detail shows, and says so.
func (r item) renderRest() {
	s, p, cb := r.s, r.p, r.cb
	if cb.OnLoadRow == nil {
		return
	}
	type rest struct {
		due, loading bool
		err          string
	}
	state := follow(s, func() rest {
		it := r.it.Get()
		if !it.Shortened {
			return rest{}
		}
		w := s.f.work[r.id]
		return rest{due: !w.loading && w.loadErr == "" && w.loadedRev != it.Revision, loading: w.loading, err: w.loadErr}
	})
	ui.Watch(func() bool { return state.Get().due }, func(due, _ bool) {
		if due {
			s.beginLoad(r.held(), cb)
		}
	})
	ui.Show(func() bool { return state.Get().loading }, func() {
		ui.Row().Style(style.Gap(6)).Children(func() {
			uikit.Spinner(11, p.TextMuted)
			ui.Text("Loading the rest…").Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextMuted), style.SingleLine(true))
		})
	}, func() {
		ui.Show(func() bool { return state.Get().err != "" }, func() {
			ui.Row().Style(style.Gap(8)).Children(func() {
				ui.Text(func() string { return "Couldn't load the rest: " + state.Get().err }).Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.Danger), style.Grow(1), style.MinWidth(0))
				uikit.Button("Retry", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).OnClick(func() { s.beginLoad(r.held(), cb) })
			})
		})
	})
}

func (s *SessionState) beginLoad(it *orcarpc.ChatItem, cb Callbacks) {
	rev := it.Revision
	s.setWork(it.ItemID, func(w *rowWork) { w.loading, w.loadedRev, w.loadErr = true, rev, "" })
	w := s.f.work[it.ItemID]
	w.loading, w.loadedRev, w.loadErr = true, rev, ""
	s.f.work[it.ItemID] = w
	cb.OnLoadRow(s.SessionID, it.ItemID)
	s.Rev.Touch()
}

func byteSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return strconv.Itoa(n) + " B"
}

// codeBlock shows text of a tool's detail in a box that scrolls past its height.
func codeBlock(title func() string, text *ui.Memo[string], p theme.Palette) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
		ui.Text(title).Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextMuted), style.SingleLine(true))
		ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(260), style.Radius(theme.RadiusSM), style.Background(p.FillQuaternary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
			ui.Text(text).Style(style.Font("monospace"), style.FontSize(theme.FontSM), style.LineHeight(1.45), style.TextColor(p.TextSecondary), style.Padding(8, 10)).Selectable()
		})
	})
}

// diffStat shows the lines a tool added and removed.
func diffStat(files func() []*fileDiff, p theme.Palette) {
	type stat struct{ added, removed int }
	sum := ui.NewMemo(func() stat {
		var st stat
		for _, f := range files() {
			st.added += f.added
			st.removed += f.removed
		}
		return st
	})
	ui.Show(func() bool { return sum.Get() != stat{} }, func() {
		count := func(text func() string, ink style.Color) {
			ui.Text(text).Style(style.FontSize(theme.FontXS+0.5), style.FontFeatures("tnum"), style.TextColor(ink), style.SingleLine(true))
		}
		ui.Row().Style(style.Gap(5), style.NoShrink(true)).Children(func() {
			ui.Show(func() bool { return sum.Get().added > 0 }, func() {
				count(func() string { return "+" + strconv.Itoa(sum.Get().added) }, p.Success)
			})
			ui.Show(func() bool { return sum.Get().removed > 0 }, func() {
				count(func() string { return "−" + strconv.Itoa(sum.Get().removed) }, p.Danger)
			})
		})
	})
}

// inputDiffs derives the diffs of an edit whose host sent no diff rows,
// from the texts a Claude-style Edit, MultiEdit or Write input carries.
func inputDiffs(sum toolSummary, input json.RawMessage) []fileDiff {
	if sum.kind != toolEdit && sum.kind != toolWrite {
		return nil
	}
	var in struct {
		OldString *string `json:"old_string"`
		NewString *string `json:"new_string"`
		Content   *string `json:"content"`
		Edits     []struct {
			OldString string `json:"old_string"`
			NewString string `json:"new_string"`
		} `json:"edits"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	// The edits of one call are passages of one file: one diff holds them.
	file := fileDiff{path: sum.target, excerpt: true}
	add := func(before, after string) {
		file.hunks = append(file.hunks, linediff.Parse(linediff.Unified(sum.target, before, after))...)
	}
	switch {
	case len(in.Edits) > 0:
		for _, e := range in.Edits {
			add(e.OldString, e.NewString)
		}
	case in.OldString != nil && in.NewString != nil:
		add(*in.OldString, *in.NewString)
	case in.Content != nil:
		add("", *in.Content)
	}
	if len(file.hunks) == 0 {
		return nil
	}
	file.added, file.removed = linediff.Stat(file.hunks)
	return []fileDiff{file}
}
