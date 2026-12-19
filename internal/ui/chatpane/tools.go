package chatpane

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/linediff"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

// rowDerived is what drawing a row reads out of its body, kept for as long
// as the journal holds the same row object.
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
	if d := s.derived[it.ItemID]; d != nil && d.item == it {
		return d
	}
	d := &rowDerived{item: it}
	body := &it.Body
	switch body.Kind {
	case "tool-call":
		d.tool = summarizeTool(body.Name, body.Input)
		d.input = toolInputText(d.tool, body.Input)
	case "diff":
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
func (s *SessionState) toolDiffs(it *orcarpc.ChatItem) (rows []*orcarpc.ChatItem, files []fileDiff) {
	for _, kid := range s.tl.children[it.ItemID] {
		if kid.Body.Kind == "diff" {
			rows = append(rows, kid)
			files = append(files, s.derive(kid).files...)
		}
	}
	if len(rows) == 0 {
		files = s.derive(it).inputFiles()
	}
	return rows, files
}

func renderTool(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, cb Callbacks) {
	p := cb.Palette
	body := &it.Body
	d := s.derive(it)
	sum := d.tool
	state := body.State
	if state == "running" && !s.f.working {
		// Nothing runs once the agent stopped, whatever the row last said.
		state = "completed"
	}
	failed := state == "failed"
	diffRows, files := s.toolDiffs(it)
	kids := s.tl.children[it.ItemID]
	// A row with nothing under it is a plain line, not a fold.
	folds := len(files) > 0 || d.input != "" || len(kids) > 0 ||
		(body.Output != nil && body.Output.Head != "") || (it.Shortened && cb.OnLoadRow != nil)
	open := folds && s.open(it.ItemID, false)

	verb := sum.verb(state)
	label := verb
	if sum.target != "" {
		label += " " + sum.target
	}
	if failed {
		// Only the glyph's color says so on screen.
		label += ", failed"
	}
	ui.Column(c).FillWidth().PaddingY(1).Children(func() {
		line, lit := rowLine(c, label, folds)
		line.Children(func() {
			ui.Row(c).FillWidth().Gap(rowGap).Children(func() {
				glyphInk := p.TextMuted
				if failed {
					glyphInk = p.Danger
				}
				if state == "running" {
					uikit.Spinner(c, rowGlyph, glyphInk)
				} else {
					ui.Icon(c, sum.icon()).Size(rowGlyph, rowGlyph).TextColor(glyphInk).Shrink(0)
				}
				// A shell call reads as its command alone.
				if sum.kind != toolShell || sum.target == "" {
					ui.Text(c, verb).FontSize(theme.FontBase).SingleLine().Shrink(0).
						TextColor(rowInk(line, "verb", lit, p.TextMuted, p.TextSecondary))
				}
				if sum.target != "" {
					target := ui.Text(c, sum.target).FontSize(theme.FontBase).SingleLine().Shrink(1).MinWidth(0).
						TextColor(rowInk(line, "target", lit, p.TextSecondary, p.TextPrimary))
					if sum.code() {
						target.Font("monospace").FontSize(theme.FontSM)
					}
					if sum.path() {
						target.TruncateStart()
					}
				}
				diffStat(c, files, p)
				if code := body.ExitCode; code != nil && *code != 0 {
					ui.Text(c, "exit "+strconv.Itoa(*code)).FontSize(theme.FontXS).FontFeatures("tnum").
						TextColor(p.TextMuted).SingleLine().Shrink(0)
				}
				if folds {
					chevron(c, open, p)
				}
			})
		})
		if folds && line.Clicked() {
			s.toggle(it.ItemID, false)
		}
		if !open {
			return
		}
		ui.Column(c).FillWidth().PaddingLeft(rowIndent).PaddingTop(4).PaddingBottom(8).Gap(8).Children(func() {
			for _, row := range diffRows {
				renderDiff(c.Key(row.ItemID), s, row, true, cb)
			}
			if len(diffRows) == 0 {
				for i := range files {
					renderFileDiff(c.Key(i), s, foldKey(it.ItemID, i), &files[i], true, p, nil)
				}
			}
			// An edit's input is the change its diff already shows.
			if len(files) == 0 && d.input != "" {
				title := "Input"
				if sum.kind == toolShell {
					title = "Command"
				}
				codeBlock(c.Key("input"), title, d.input, p)
			}
			for _, kid := range kids {
				if kid.Body.Kind != "diff" {
					ui.Column(c.Key(kid.ItemID)).FillWidth().Children(func() {
						renderItem(c, s, kid, -1, cb)
					})
				}
			}
			if out := body.Output; out != nil && out.Head != "" {
				title := "Output"
				if out.Truncated {
					title = fmt.Sprintf("Output · first %s of %s", byteSize(len(out.Head)), byteSize(out.ByteLength))
				}
				codeBlock(c.Key("output"), title, clip(out.Head), p)
			}
			loadWhole(c, s, it, cb)
		})
	})
}

// loadWhole reads a shortened row whole while its detail shows, and says so.
func loadWhole(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, cb Callbacks) {
	if !it.Shortened || cb.OnLoadRow == nil {
		return
	}
	p := cb.Palette
	w := s.f.work[it.ItemID]
	switch {
	case w.loading:
		ui.Row(c).Gap(6).Children(func() {
			uikit.Spinner(c, 11, p.TextMuted)
			ui.Text(c, "Loading the rest…").FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).SingleLine()
		})
	case w.loadErr != "":
		ui.Row(c).Gap(8).Children(func() {
			ui.Text(c, "Couldn't load the rest: "+w.loadErr).FontSize(theme.FontXS + 0.5).TextColor(p.Danger).
				Grow(1).MinWidth(0)
			if uikit.Button(c, "Retry", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				s.beginLoad(it, cb)
			}
		})
	case w.loadedRev != it.Revision:
		s.beginLoad(it, cb)
	}
}

func (s *SessionState) beginLoad(it *orcarpc.ChatItem, cb Callbacks) {
	rev := it.Revision
	s.setWork(it.ItemID, func(w *rowWork) { w.loading, w.loadedRev, w.loadErr = true, rev, "" })
	w := s.f.work[it.ItemID]
	w.loading, w.loadedRev, w.loadErr = true, rev, ""
	s.f.work[it.ItemID] = w
	cb.OnLoadRow(s.SessionID, it.ItemID)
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
func codeBlock(c *ui.Context, title, text string, p theme.Palette) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, title).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).SingleLine()
		ui.Scroll(c).FillWidth().MaxHeight(260).Radius(theme.RadiusSM).
			Background(p.FillQuaternary).Border(1, p.BorderSubtle).Children(func() {
			ui.Text(c, text).Font("monospace").FontSize(theme.FontSM).LineHeight(1.45).
				TextColor(p.TextSecondary).Padding(8, 10).Selectable()
		})
	})
}

// diffStat shows the lines a tool added and removed.
func diffStat(c *ui.Context, files []fileDiff, p theme.Palette) {
	added, removed := 0, 0
	for i := range files {
		added += files[i].added
		removed += files[i].removed
	}
	if added == 0 && removed == 0 {
		return
	}
	ui.Row(c).Gap(5).Shrink(0).Children(func() {
		ui.Text(c, "+"+strconv.Itoa(added)).FontSize(theme.FontXS + 0.5).FontFeatures("tnum").
			TextColor(p.Success).SingleLine()
		ui.Text(c, "−"+strconv.Itoa(removed)).FontSize(theme.FontXS + 0.5).FontFeatures("tnum").
			TextColor(p.Danger).SingleLine()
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
