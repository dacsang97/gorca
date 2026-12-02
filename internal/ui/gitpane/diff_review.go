package gitpane

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// DiffReviewState drives Split / Unified Diff Review directly from Orca's GitDiffTextResult
// (`OriginalContent` -> DiffState.Old, `ModifiedContent` -> DiffState.New) with editable New side,
// per-hunk Accept/Revert, and persistent inline review comments synced via worktree.set.
type DiffReviewState struct {
	WorktreeID string
	HostKind   string
	FilePath   string
	Staged     bool

	IsBinary              bool
	TooLarge              bool
	TooLargeForConnection bool
	SizeBytes             int64
	Notice                string

	Diff     editor.DiffState
	Comments []ReviewComment

	DraftOpen  bool
	DraftSide  editor.DiffSide
	DraftLine  int
	DraftInput string
}

func NewDiffReviewState(worktreeID, hostKind, filePath string, staged bool, res *orcarpc.GitDiffResult, comments []ReviewComment) *DiffReviewState {
	st := &DiffReviewState{
		WorktreeID: worktreeID,
		HostKind:   hostKind,
		FilePath:   filePath,
		Staged:     staged,
		Comments:   append([]ReviewComment(nil), comments...),
	}
	st.ApplyDiffResult(res)
	return st
}

func (d *DiffReviewState) ApplyDiffResult(res *orcarpc.GitDiffResult) {
	if res == nil {
		d.Notice = "No diff loaded"
		return
	}
	if res.Kind == "binary" || res.TooLarge || res.TooLargeForConnection || res.OriginalIsBinary || res.ModifiedIsBinary {
		d.IsBinary = true
		d.TooLarge = res.TooLarge
		d.TooLargeForConnection = res.TooLargeForConnection
		d.SizeBytes = res.SizeBytes
		return
	}
	d.IsBinary = false
	oldBuf := editor.NewBuffer(res.OriginalContent)
	newBuf := editor.NewBuffer(res.ModifiedContent)
	if lang := editor.LanguageFor(d.FilePath); lang != nil {
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}
	layout := d.Diff.Layout
	if layout != editor.DiffUnified {
		layout = editor.DiffSplit
	}
	d.Diff = editor.DiffState{
		Old:         oldBuf,
		New:         newBuf,
		Layout:      layout,
		Editable:    !d.Staged,
		HunkActions: !d.Staged,
		OnGutterButton: func(lr editor.DiffLineRange) {
			d.DraftOpen = true
			d.DraftSide = lr.Side
			d.DraftLine = lr.Start
			d.DraftInput = ""
		},
	}
	d.syncAnnotations()
}

func (d *DiffReviewState) syncAnnotations() {
	fileComments := CommentsForFile(d.Comments, d.FilePath)
	anns := make([]editor.DiffAnnotation, 0, len(fileComments))
	for _, rc := range fileComments {
		line := max(rc.LineNumber-1, 0)
		anns = append(anns, editor.DiffAnnotation{
			Side:   editor.DiffNew,
			Line:   line,
			Height: 54,
			Key:    rc.ID,
		})
	}
	d.Diff.Annotations = anns
}

type DiffCallbacks struct {
	Palette        theme.Palette
	OnSaveNewSide  func(worktreeID, filePath, newContent string)
	OnSaveComments func(worktreeID string, allComments []ReviewComment)
	OnStageFile    func(worktreeID, filePath string)
}

func RenderDiffReview(c *ui.Context, d *DiffReviewState, cb DiffCallbacks) {
	p := cb.Palette
	if d == nil {
		ui.Column(c).Fill().Padding(16).Background(p.BgPanel).Children(func() {
			ui.Text(c, "Select a changed file to inspect diff").FontSize(13).TextColor(p.TextMuted)
		})
		return
	}

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		// Toolbar: Split/Unified toggle, Save edited New side, Stage
		ui.Row(c).FillWidth().Height(32).PaddingX(10).Gap(8).Background(p.BgSurface).Border(1, p.Border).Children(func() {
			ui.Text(c, d.FilePath).FontSize(12).FontWeight(600).TextColor(p.TextPrimary).SingleLine().FillWidth()
			if d.HostKind == "ssh" {
				ui.Text(c, "SSH (file/commit diff)").FontSize(10).TextColor(p.Accent)
			}
			if ui.Button(c, "Split").Clicked() {
				d.Diff.Layout = editor.DiffSplit
			}
			if ui.Button(c, "Unified").Clicked() {
				d.Diff.Layout = editor.DiffUnified
			}
			if d.Diff.Editable && d.Diff.New != nil {
				if ui.Button(c, "Save New").Clicked() && cb.OnSaveNewSide != nil {
					cb.OnSaveNewSide(d.WorktreeID, d.FilePath, d.Diff.New.String())
				}
			}
			if !d.Staged && cb.OnStageFile != nil {
				if ui.PrimaryButton(c, "Stage").Clicked() {
					cb.OnStageFile(d.WorktreeID, d.FilePath)
				}
			}
		})

		if d.IsBinary {
			msg := fmt.Sprintf("Binary or oversized diff (%d bytes).", d.SizeBytes)
			if d.TooLargeForConnection {
				msg = "Diff exceeded WebSocket remoteDiffContentBudget; open locally or inspect via git."
			}
			ui.Column(c).Fill().Padding(20).Gap(8).Children(func() {
				ui.Text(c, msg).FontSize(13).TextColor(p.TextSecondary)
			})
			return
		}

		// Map annotation keys to comment bodies for inline RenderAnnotation cards.
		commentByID := make(map[string]ReviewComment, len(d.Comments))
		for _, rc := range d.Comments {
			commentByID[rc.ID] = rc
		}
		d.Diff.RenderAnnotation = func(c *ui.Context, a editor.DiffAnnotation) {
			id, _ := a.Key.(string)
			rc, ok := commentByID[id]
			if !ok {
				return
			}
			ui.Row(c).FillWidth().Padding(8).Radius(6).Background(p.BgSurfaceAlt).Border(1, p.Accent).Gap(8).Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					ui.Text(c, fmt.Sprintf("Comment (L%d)", rc.LineNumber)).FontSize(10).FontWeight(600).TextColor(p.Accent)
					ui.Text(c, rc.Body).FontSize(12).TextColor(p.TextPrimary).SingleLine()
				})
				if ui.Button(c, "Delete").Clicked() {
					next := make([]ReviewComment, 0, len(d.Comments))
					for _, x := range d.Comments {
						if x.ID != rc.ID {
							next = append(next, x)
						}
					}
					d.Comments = next
					d.syncAnnotations()
					if cb.OnSaveComments != nil {
						cb.OnSaveComments(d.WorktreeID, d.Comments)
					}
				}
			})
		}

		editor.DiffView(c, &d.Diff).Fill()
	})

	// Inline comment creation modal triggered by gutter `+` button
	if d.DraftOpen {
		ui.Modal(c, &d.DraftOpen, func() {
			ui.Column(c).Width(420).Padding(16).Gap(10).Background(p.BgPanel).Border(1, p.BorderStrong).Radius(8).Children(func() {
				ui.Text(c, fmt.Sprintf("Add Review Comment at %s:%d", d.FilePath, d.DraftLine+1)).
					FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
				ui.TextInput(c, &d.DraftInput).Placeholder("Leave a review note for agents / CLI / Mobile...").FillWidth()
				ui.Row(c).Gap(8).Children(func() {
					if ui.Button(c, "Cancel").Clicked() {
						d.DraftOpen = false
					}
					if ui.PrimaryButton(c, "Save Comment").Clicked() {
						body := strings.TrimSpace(d.DraftInput)
						if body != "" {
							scope := "unstaged"
							if d.Staged {
								scope = "staged"
							}
							d.Comments = append(d.Comments, NewReviewComment(d.WorktreeID, d.FilePath, scope, d.DraftLine, body))
							d.syncAnnotations()
							if cb.OnSaveComments != nil {
								cb.OnSaveComments(d.WorktreeID, d.Comments)
							}
						}
						d.DraftOpen = false
					}
				})
			})
		})
	}
}
