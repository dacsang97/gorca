package orcarpc

// TerminalCursorContext is the rendered live-grid evidence consumed by Orca's
// composer rules. Wrapped fields describe whether each row continues its previous row.
type TerminalCursorContext struct {
	Rows                      []string `json:"rows"`
	TypedRows                 []string `json:"typedRows"`
	PromptGlyphBoldRows       []bool   `json:"promptGlyphBoldRows"`
	RowsWrapped               []bool   `json:"rowsWrapped"`
	RowsBelow                 []string `json:"rowsBelow"`
	TypedRowsBelow            []string `json:"typedRowsBelow"`
	RowsBelowWrapped          []bool   `json:"rowsBelowWrapped"`
	RowsBelowCustomForeground []bool   `json:"rowsBelowCustomForeground"`
	BeforeCursor              string   `json:"beforeCursor"`
	AfterCursor               string   `json:"afterCursor"`
	RawAfterCursor            string   `json:"rawAfterCursor"`
	CursorHidden              bool     `json:"cursorHidden"`
	CursorViewportRow         int      `json:"cursorViewportRow"`
	ActiveBuffer              string   `json:"activeBuffer,omitempty"`
	CursorInverse             bool     `json:"cursorInverse,omitempty"`
}
