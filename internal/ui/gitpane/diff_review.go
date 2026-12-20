package gitpane

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

	Diff           editor.DiffState
	Comments       []ReviewComment
	commentByID    map[string]ReviewComment
	modifiedHasBOM bool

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
	original, _ := strings.CutPrefix(res.OriginalContent, "\ufeff")
	modified, hasBOM := strings.CutPrefix(res.ModifiedContent, "\ufeff")
	d.modifiedHasBOM = hasBOM
	oldBuf := editor.NewBuffer(original)
	newBuf := editor.NewBuffer(modified)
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
	byID := make(map[string]ReviewComment, len(d.Comments))
	for _, rc := range d.Comments {
		byID[rc.ID] = rc
	}
	d.commentByID = byID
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
		ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
			uikit.EmptyState(c, icons.Diff, "No diff selected", "Select a changed file in Source Control to inspect its diff.", "", p, nil)
		})
		return
	}

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		uikit.Toolbar(c, p, func() {
			ui.Icon(c, icons.FileSVG(d.FilePath, p.IsDark)).TextColor(p.TextMuted).Size(15, 15).Shrink(0)
			ui.Text(c, d.FilePath).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).
				TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
			if d.Staged {
				uikit.Tag(c, "Staged", p, uikit.TagProps{Tone: uikit.ToneSuccess})
			}
			if d.HostKind == "ssh" {
				uikit.Tag(c, "SSH", p, uikit.TagProps{Tone: uikit.ToneAccent})
			}
			segIdx := 0
			if d.Diff.Layout == editor.DiffUnified {
				segIdx = 1
			}
			uikit.Segmented(c, &segIdx, []string{"Split", "Unified"}, p, uikit.SegmentedProps{Size: theme.SizeSM})
			if segIdx == 1 {
				d.Diff.Layout = editor.DiffUnified
			} else {
				d.Diff.Layout = editor.DiffSplit
			}
			if d.Diff.Editable && d.Diff.New != nil {
				if uikit.Button(c, "Save New", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
				}).Clicked() && cb.OnSaveNewSide != nil {
					content := d.Diff.New.String()
					if d.modifiedHasBOM && content != "" {
						content = "\ufeff" + content
					}
					cb.OnSaveNewSide(d.WorktreeID, d.FilePath, content)
				}
			}
			if !d.Staged && cb.OnStageFile != nil {
				if uikit.Button(c, "Stage", p, uikit.ButtonProps{
					Variant: uikit.BtnPrimary,
					Size:    theme.SizeSM,
					Icon:    icons.Plus,
				}).Clicked() {
					cb.OnStageFile(d.WorktreeID, d.FilePath)
				}
			}
		})

		if d.IsBinary {
			msg := fmt.Sprintf("Binary or oversized diff (%d bytes).", d.SizeBytes)
			if d.TooLargeForConnection {
				msg = "Diff exceeded the remote connection budget. Open locally or inspect via git."
			}
			ui.Box(c).Fill().Children(func() {
				uikit.EmptyState(c, icons.Diff, d.FilePath, msg, "", p, nil)
			})
			return
		}

		if d.commentByID == nil && len(d.Comments) > 0 {
			d.syncAnnotations()
		}
		d.Diff.RenderAnnotation = func(c *ui.Context, a editor.DiffAnnotation) {
			id, _ := a.Key.(string)
			rc, ok := d.commentByID[id]
			if !ok {
				return
			}
			ui.Row(c).FillWidth().Padding(8, 10).Radius(theme.RadiusMD).
				Background(theme.Mix(p.BgPanel, p.Info, 0.06)).Border(1, p.InfoBorder).
				Gap(8).AlignItems(ui.Center).Children(func() {
				uikit.Tag(c, fmt.Sprintf("L%d", rc.LineNumber), p, uikit.TagProps{
					Tone:    uikit.ToneInfo,
					Tabular: true,
				})
				ui.Text(c, rc.Body).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
				if uikit.Button(c, "Delete", p, uikit.ButtonProps{
					Variant: uikit.BtnDanger,
					Size:    theme.SizeSM,
					Icon:    icons.Trash,
				}).Clicked() {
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

	if d.DraftOpen {
		trimmed := strings.TrimSpace(d.DraftInput)
		var saveNow bool
		if uikit.Modal(c, &d.DraftOpen, p, uikit.ModalProps{
			Title:      fmt.Sprintf("Add Review Comment · %s:%d", d.FilePath, d.DraftLine+1),
			Width:      440,
			OkText:     "Save Comment",
			OkDisabled: trimmed == "",
		}, func() {
			uikit.Field(c, "Review note", "Shared across agents, CLI, and mobile sessions.", "", p, func() {
				inp := uikit.Input(c, &d.DraftInput, p, uikit.InputProps{
					Placeholder: "Leave a review note…",
					Label:       "Review comment",
					Clearable:   true,
				})
				if inp.Submitted() && strings.TrimSpace(d.DraftInput) != "" {
					saveNow = true
				}
			})
		}) {
			saveNow = true
		}
		if saveNow {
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
	}
}
