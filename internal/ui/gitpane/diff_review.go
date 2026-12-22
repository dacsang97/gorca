package gitpane

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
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

	// loads counts the diffs applied: the view makes its editors anew for each.
	loads *ui.Signal[int]

	DraftOpen  *ui.Signal[bool]
	DraftSide  editor.DiffSide
	DraftLine  int // Set before DraftOpen
	DraftInput *ui.Signal[string]
}

func NewDiffReviewState(worktreeID, hostKind, filePath string, staged bool, res *orcarpc.GitDiffResult, comments []ReviewComment) *DiffReviewState {
	st := &DiffReviewState{
		WorktreeID: worktreeID,
		HostKind:   hostKind,
		FilePath:   filePath,
		Staged:     staged,
		Comments:   append([]ReviewComment(nil), comments...),
		loads:      ui.NewSignal(0),
		DraftOpen:  ui.NewSignal(false),
		DraftInput: ui.NewSignal(""),
	}
	st.ApplyDiffResult(res)
	return st
}

// ApplyDiffResult shows res in place of the diff loaded before. It runs on the UI thread once the view is up.
func (d *DiffReviewState) ApplyDiffResult(res *orcarpc.GitDiffResult) {
	defer func() { d.loads.Set(d.loads.Peek() + 1) }()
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
			d.DraftSide = lr.Side
			d.DraftLine = lr.Start
			d.DraftInput.Set("")
			d.DraftOpen.Set(true)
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

// setComments replaces the comments, of every file, and saves them.
func (d *DiffReviewState) setComments(all []ReviewComment, cb DiffCallbacks) {
	d.Comments = all
	d.syncAnnotations()
	d.Diff.Refresh()
	if cb.OnSaveComments != nil {
		cb.OnSaveComments(d.WorktreeID, d.Comments)
	}
}

type DiffCallbacks struct {
	Palette        theme.Palette
	OnSaveNewSide  func(worktreeID, filePath, newContent string)
	OnSaveComments func(worktreeID string, allComments []ReviewComment)
	OnStageFile    func(worktreeID, filePath string)
}

// RenderDiffReview shows d for as long as it is the tab's diff: a diff of
// another file is another state, which the caller shows in this one's place.
func RenderDiffReview(d *DiffReviewState, cb DiffCallbacks) {
	p := cb.Palette
	if d == nil {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgPanel)).Children(func() {
			uikit.EmptyState(icons.Diff, "No diff selected", "Select a changed file in Source Control to inspect its diff.", "", p, nil)
		})
		return
	}
	ui.DynamicOn(d.loads.Get, func(int) {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgPanel)).Children(func() {
			uikit.Toolbar(p, func() { d.renderToolbar(cb) })
			if d.IsBinary {
				msg := fmt.Sprintf("Binary or oversized diff (%d bytes).", d.SizeBytes)
				if d.TooLargeForConnection {
					msg = "Diff exceeded the remote connection budget. Open locally or inspect via git."
				}
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					uikit.EmptyState(icons.Diff, d.FilePath, msg, "", p, nil)
				})
				return
			}
			d.Diff.RenderAnnotation = func(a editor.DiffAnnotation) { d.renderComment(a, cb) }
			editor.DiffView(&d.Diff).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	})
	d.renderDraft(cb)
}

func (d *DiffReviewState) renderToolbar(cb DiffCallbacks) {
	p := cb.Palette
	ui.Icon(icons.FileSVG(d.FilePath, false)).Style(s.TextColor(p.TextMuted), s.Width(15), s.Height(15), s.NoShrink(true))
	ui.Text(d.FilePath).Style(s.FontSize(theme.FontSM+0.5), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.Ellipsis("…"))
	if d.Staged {
		uikit.Tag("Staged", p, uikit.TagProps{Tone: uikit.ToneSuccess})
	}
	if d.HostKind == "ssh" {
		uikit.Tag("SSH", p, uikit.TagProps{Tone: uikit.ToneAccent})
	}
	layouts := []editor.DiffLayout{editor.DiffSplit, editor.DiffUnified}
	chosen := ui.NewSignal(max(slices.Index(layouts, d.Diff.Layout), 0))
	uikit.Segmented(chosen, []string{"Split", "Unified"}, p, uikit.SegmentedProps{Size: theme.SizeSM, OnChange: func(i int) {
		d.Diff.Layout = layouts[i]
		d.Diff.Refresh()
	}})
	if d.Diff.Editable && d.Diff.New != nil {
		uikit.Button("Save New", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(func() {
			if cb.OnSaveNewSide == nil {
				return
			}
			content := d.Diff.New.String()
			if d.modifiedHasBOM && content != "" {
				content = "\ufeff" + content
			}
			cb.OnSaveNewSide(d.WorktreeID, d.FilePath, content)
		})
	}
	if !d.Staged && cb.OnStageFile != nil {
		uikit.Button("Stage", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Icon: icons.Plus}).OnClick(func() {
			cb.OnStageFile(d.WorktreeID, d.FilePath)
		})
	}
}

func (d *DiffReviewState) renderComment(a editor.DiffAnnotation, cb DiffCallbacks) {
	p := cb.Palette
	id, _ := a.Key.(string)
	rc, ok := d.commentByID[id]
	if !ok {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(theme.RadiusMD), s.Background(theme.Mix(p.BgPanel, p.Info, 0.06)), s.BorderWidth(1), s.BorderColor(p.InfoBorder), s.Gap(8), s.Align(s.Center)).Children(func() {
		uikit.Tag(fmt.Sprintf("L%d", rc.LineNumber), p, uikit.TagProps{Tone: uikit.ToneInfo, Tabular: true})
		ui.Text(rc.Body).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.Ellipsis("…"))
		uikit.Button("Delete", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM, Icon: icons.Trash}).OnClick(func() {
			d.setComments(slices.DeleteFunc(slices.Clone(d.Comments), func(x ReviewComment) bool { return x.ID == id }), cb)
		})
	})
}

func (d *DiffReviewState) renderDraft(cb DiffCallbacks) {
	p := cb.Palette
	empty := func() bool { return strings.TrimSpace(d.DraftInput.Get()) == "" }
	save := func() {
		body := strings.TrimSpace(d.DraftInput.Peek())
		if body == "" {
			return
		}
		scope := "unstaged"
		if d.Staged {
			scope = "staged"
		}
		d.setComments(append(slices.Clone(d.Comments), NewReviewComment(d.WorktreeID, d.FilePath, scope, d.DraftLine, body)), cb)
		d.DraftOpen.Set(false)
	}
	uikit.Modal(d.DraftOpen, p, uikit.ModalProps{
		TitleFunc: func() string {
			d.DraftOpen.Get()
			return fmt.Sprintf("Add Review Comment · %s:%d", d.FilePath, d.DraftLine+1)
		},
		Width:      440,
		OkText:     "Save Comment",
		OkDisabled: empty,
		OnOk:       save,
	}, func() {
		uikit.Field("Review note", "Shared across agents, CLI, and mobile sessions.", nil, p, func() {
			uikit.Input(d.DraftInput, p, uikit.InputProps{
				Placeholder: "Leave a review note…",
				Label:       "Review comment",
				Clearable:   true,
			}).OnSubmit(save)
		})
	})
}
