// Package linediff writes and reads unified diffs of text, for showing what
// an agent changed in a file.
package linediff

import (
	"fmt"
	"strings"
)

// Op is what a diff line does to the old text.
type Op byte

const (
	Keep Op = ' '
	Add  Op = '+'
	Del  Op = '-'
)

// Line is one line of a diff hunk.
type Line struct {
	Op   Op
	Text string
	// NoNewline marks the last line of a text that does not end with a
	// line break.
	NoNewline bool
}

// noNewlineNote is the line diff(1) writes after such a line.
const noNewlineNote = `\ No newline at end of file`

// unterminated tags, while two texts are compared, a last line that has no
// line break after it, so it differs from the same line with one.
const unterminated = "\x00"

func mkLine(op Op, text string) Line {
	if trimmed, cut := strings.CutSuffix(text, unterminated); cut {
		return Line{Op: op, Text: trimmed, NoNewline: true}
	}
	return Line{Op: op, Text: text}
}

// Hunk is a run of changes with the unchanged lines around it. OldStart and
// NewStart are 1-based.
type Hunk struct {
	OldStart, OldLines int
	NewStart, NewLines int
	Lines              []Line
}

const (
	contextLines = 3
	// maxMatrixCells bounds the table an exact diff needs. Larger middles
	// are shown as a whole replacement, which stays correct and bounded.
	maxMatrixCells = 1 << 20
)

// Unified diffs oldText against newText as a unified patch of path. Texts
// that are equal give an empty patch.
func Unified(path, oldText, newText string) string {
	hunks := Hunks(oldText, newText)
	if len(hunks) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", path, path)
	for _, h := range hunks {
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		for _, line := range h.Lines {
			b.WriteByte(byte(line.Op))
			b.WriteString(line.Text)
			b.WriteByte('\n')
			if line.NoNewline {
				b.WriteString(noNewlineNote + "\n")
			}
		}
	}
	return b.String()
}

// Hunks diffs oldText against newText line by line.
func Hunks(oldText, newText string) []Hunk {
	a, b := splitLines(oldText), splitLines(newText)
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	if prefix == len(a) && prefix == len(b) {
		return nil
	}
	edits := make([]Line, 0, len(a)+len(b))
	for _, line := range a[:prefix] {
		edits = append(edits, mkLine(Keep, line))
	}
	edits = append(edits, diffMiddle(a[prefix:len(a)-suffix], b[prefix:len(b)-suffix])...)
	for _, line := range a[len(a)-suffix:] {
		edits = append(edits, mkLine(Keep, line))
	}
	return group(edits)
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	if terminated, ok := strings.CutSuffix(text, "\n"); ok {
		return strings.Split(terminated, "\n")
	}
	lines := strings.Split(text, "\n")
	lines[len(lines)-1] += unterminated
	return lines
}

// diffMiddle is the shortest edit between a and b by their longest common
// subsequence.
func diffMiddle(a, b []string) []Line {
	out := make([]Line, 0, len(a)+len(b))
	if len(a) == 0 || len(b) == 0 || len(a)*len(b) > maxMatrixCells {
		for _, line := range a {
			out = append(out, mkLine(Del, line))
		}
		for _, line := range b {
			out = append(out, mkLine(Add, line))
		}
		return out
	}
	width := len(b) + 1
	lcs := make([]int32, (len(a)+1)*width)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			switch {
			case a[i] == b[j]:
				lcs[i*width+j] = lcs[(i+1)*width+j+1] + 1
			case lcs[(i+1)*width+j] >= lcs[i*width+j+1]:
				lcs[i*width+j] = lcs[(i+1)*width+j]
			default:
				lcs[i*width+j] = lcs[i*width+j+1]
			}
		}
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, mkLine(Keep, a[i]))
			i++
			j++
		case lcs[(i+1)*width+j] >= lcs[i*width+j+1]:
			out = append(out, mkLine(Del, a[i]))
			i++
		default:
			out = append(out, mkLine(Add, b[j]))
			j++
		}
	}
	for ; i < len(a); i++ {
		out = append(out, mkLine(Del, a[i]))
	}
	for ; j < len(b); j++ {
		out = append(out, mkLine(Add, b[j]))
	}
	return out
}

// group cuts the edit script into hunks, each change keeping contextLines
// unchanged lines on both sides; changes whose context would meet share a hunk.
func group(edits []Line) []Hunk {
	n := len(edits)
	// oldAt and newAt are the line numbers each edit starts at.
	oldAt, newAt := make([]int, n+1), make([]int, n+1)
	oldAt[0], newAt[0] = 1, 1
	for i, edit := range edits {
		oldAt[i+1], newAt[i+1] = oldAt[i], newAt[i]
		if edit.Op != Add {
			oldAt[i+1]++
		}
		if edit.Op != Del {
			newAt[i+1]++
		}
	}
	var hunks []Hunk
	lastEnd := 0
	for i := 0; i < n; {
		if edits[i].Op == Keep {
			i++
			continue
		}
		start := max(i-contextLines, lastEnd)
		end := i
		for end < n {
			if edits[end].Op != Keep {
				end++
				continue
			}
			run := end
			for run < n && edits[run].Op == Keep {
				run++
			}
			if run == n || run-end > 2*contextLines {
				end = min(end+contextLines, n)
				break
			}
			end = run
		}
		h := Hunk{
			OldStart: oldAt[start], OldLines: oldAt[end] - oldAt[start],
			NewStart: newAt[start], NewLines: newAt[end] - newAt[start],
			Lines: edits[start:end],
		}
		// A side with no lines names the line before it, as diff(1) does.
		if h.OldLines == 0 {
			h.OldStart--
		}
		if h.NewLines == 0 {
			h.NewStart--
		}
		hunks = append(hunks, h)
		lastEnd, i = end, end
	}
	return hunks
}

// Parse reads the hunks of a unified patch. Lines outside a hunk (file
// headers, `diff --git`) are skipped.
func Parse(patch string) []Hunk {
	var hunks []Hunk
	var cur *Hunk
	for _, raw := range strings.Split(strings.TrimSuffix(patch, "\n"), "\n") {
		if strings.HasPrefix(raw, "@@") {
			if cur != nil {
				hunks = append(hunks, *cur)
			}
			cur = &Hunk{}
			_, _ = fmt.Sscanf(raw, "@@ -%d,%d +%d,%d", &cur.OldStart, &cur.OldLines, &cur.NewStart, &cur.NewLines)
			if cur.OldStart == 0 && cur.NewStart == 0 {
				// A one-line side omits its count.
				_, _ = fmt.Sscanf(raw, "@@ -%d +%d", &cur.OldStart, &cur.NewStart)
			}
			continue
		}
		if cur == nil || raw == "" && len(cur.Lines) == 0 {
			continue
		}
		switch {
		case strings.HasPrefix(raw, "+"):
			cur.Lines = append(cur.Lines, Line{Op: Add, Text: raw[1:]})
		case strings.HasPrefix(raw, "-"):
			cur.Lines = append(cur.Lines, Line{Op: Del, Text: raw[1:]})
		case strings.HasPrefix(raw, " "):
			cur.Lines = append(cur.Lines, Line{Op: Keep, Text: raw[1:]})
		case raw == "":
			cur.Lines = append(cur.Lines, Line{Op: Keep})
		case strings.HasPrefix(raw, `\`) && len(cur.Lines) > 0:
			cur.Lines[len(cur.Lines)-1].NoNewline = true
		}
	}
	if cur != nil {
		hunks = append(hunks, *cur)
	}
	return hunks
}

// Stat counts the lines a patch adds and removes.
func Stat(hunks []Hunk) (added, removed int) {
	for _, h := range hunks {
		for _, line := range h.Lines {
			switch line.Op {
			case Add:
				added++
			case Del:
				removed++
			}
		}
	}
	return added, removed
}
