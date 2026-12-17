package ptyhost

import (
	"strings"
	"testing"
)

func TestVTReadinessCursorProjectsLiveCells(t *testing.T) {
	v := newVTState(24, 6, "/tmp")
	v.feedWithMeta([]byte("\x1b[?1049h\x1b[?25l\x1b[1m❯\x1b[0m a\x1b[2mplaceholder\x1b[0m\r\n\x1b[31mfoot\x1b[0m\x1b[1;4H\x1b[7ma\x1b[0m\x1b[1;4H"))
	projection := v.snapshotWithCursor(0, true, 3)
	ctx := projection.VisibleProjection.Cursor
	if ctx == nil || !ctx.CursorHidden || !ctx.CursorInverse || ctx.ActiveBuffer != "alternate" {
		t.Fatalf("did not project the hidden painted caret: %+v", ctx)
	}
	if ctx.CursorViewportRow != 0 || !ctx.PromptGlyphBoldRows[0] || ctx.BeforeCursor != "❯ a" || ctx.AfterCursor != "a" {
		t.Fatalf("unexpected cursor position/styling: %+v", ctx)
	}
	if !strings.Contains(ctx.RawAfterCursor, "laceholder") || strings.Contains(ctx.TypedRows[0], "laceholder") || !ctx.RowsBelowCustomForeground[0] {
		t.Fatalf("did not separate painted hints from typed text or retain footer color: %+v", ctx)
	}
	if projection.OutputAtMS == 0 || projection.SnapshotANSI != "" {
		t.Fatal("readiness should have a native output clock without serializing ANSI replay")
	}
	v.feedWithMeta([]byte("\x1b[?25h"))
	if got := v.snapshotWithCursor(0, true, 3).VisibleProjection.Cursor; got.CursorHidden || got.ActiveBuffer != "" || got.CursorInverse {
		t.Fatalf("visible cursor retained hidden-caret evidence: %+v", got)
	}
}

func TestVTReadinessCommandPaintFencesOldTitle(t *testing.T) {
	v := newVTState(40, 6, "")
	v.feedWithMeta([]byte("\x1b]2;π - previous\a\x1b]133;A\a"))
	v.feedWithMeta([]byte("\x1b]133;C\a\x1b[?25l"))
	started := v.snapshotWithCursor(0, true, 3)
	if started.CommandPainted == nil || *started.CommandPainted || started.CommandAtMS < started.TitleAtMS {
		t.Fatalf("old title or non-paint control bytes advanced command readiness: %+v", started)
	}
	v.feedWithMeta([]byte("\x1b]2;π - current\anew composer"))
	painted := v.snapshotWithCursor(0, true, 3)
	if painted.CommandPainted == nil || !*painted.CommandPainted || painted.TitleAtMS < painted.CommandAtMS {
		t.Fatalf("current visible output did not advance readiness evidence: %+v", painted)
	}
}

func TestVTReadinessCursorMarksContinuationRows(t *testing.T) {
	v := newVTState(4, 5, "")
	v.feedWithMeta([]byte("abcde"))
	ctx := v.snapshotWithCursor(0, true, 3).VisibleProjection.Cursor
	if ctx == nil || ctx.CursorViewportRow != 1 || len(ctx.RowsWrapped) != 2 || ctx.RowsWrapped[0] || !ctx.RowsWrapped[1] {
		t.Fatalf("wrap did not follow the continuation row: %+v", ctx)
	}
}
