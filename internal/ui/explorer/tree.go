package explorer

import (
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// TreeState holds virtualized lazy directory contents for ui.Outline[string] with Generation memoization.
type TreeState struct {
	WorktreeID    string
	WorktreeLabel string
	WorktreePath  string
	Outline       ui.OutlineState[string]
	Selected      int
	LoadingRoot   bool
	LastError     string

	mu          sync.RWMutex
	roots       []string
	children    map[string][]string
	isDir       map[string]bool
	loadedDirs  map[string]bool
	loadingDirs map[string]bool
	gitMarks    map[string]string // relPath -> "M" | "A" | "D" | "?" | "U"

	NewItemModalOpen bool
	NewItemIsDir     bool
	NewItemPath      string
}

func NewTreeState() *TreeState {
	t := &TreeState{
		Selected:    -1,
		children:    make(map[string][]string),
		isDir:       make(map[string]bool),
		loadedDirs:  make(map[string]bool),
		loadingDirs: make(map[string]bool),
		gitMarks:    make(map[string]string),
	}
	t.Outline.Generation = 1
	t.Outline.List.Selected = &t.Selected
	return t
}

func (t *TreeState) CurrentWorktreeID() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.WorktreeID
}

// ResetForWorktree clears cached directory entries when switching to another project/worktree.
func (t *TreeState) ResetForWorktree(wtID, label, wtPath string) {
	t.mu.Lock()
	t.WorktreeID = wtID
	t.WorktreeLabel = label
	t.WorktreePath = wtPath
	t.Selected = -1
	t.roots = nil
	t.children = make(map[string][]string)
	t.isDir = make(map[string]bool)
	t.loadedDirs = make(map[string]bool)
	t.loadingDirs = make(map[string]bool)
	t.LoadingRoot = true
	t.LastError = ""
	t.Outline.Generation++
	t.mu.Unlock()
}

// SetEntries records the entries of dirPath ("." or "" for root) and bumps Outline.Generation.
func (t *TreeState) SetEntries(dirPath string, entries []orcarpc.DirEntry) {
	sorted := make([]orcarpc.DirEntry, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool {
		di, dj := sorted[i].Directory(), sorted[j].Directory()
		if di != dj {
			return di
		}
		return strings.ToLower(sorted[i].Name) < strings.ToLower(sorted[j].Name)
	})

	paths := make([]string, 0, len(sorted))
	t.mu.Lock()
	for _, e := range sorted {
		p := e.Path
		if p == "" {
			if dirPath == "" || dirPath == "." {
				p = e.Name
			} else {
				p = path.Join(dirPath, e.Name)
			}
		}
		paths = append(paths, p)
		t.isDir[p] = e.Directory()
	}
	if dirPath == "" || dirPath == "." {
		t.roots = paths
		t.loadedDirs[""] = true
		t.LoadingRoot = false
	} else {
		t.children[dirPath] = paths
		t.loadedDirs[dirPath] = true
		delete(t.loadingDirs, dirPath)
	}
	t.LastError = ""
	t.Outline.Generation++
	t.mu.Unlock()
}

func (t *TreeState) SetError(errMsg string) {
	t.mu.Lock()
	t.LoadingRoot = false
	t.LastError = errMsg
	t.mu.Unlock()
}

// SetGitStatus updates git status marks across files without collapsing open folders.
func (t *TreeState) SetGitStatus(entries []orcarpc.GitStatusEntry) {
	t.mu.Lock()
	t.gitMarks = make(map[string]string, len(entries))
	for _, e := range entries {
		t.gitMarks[e.Path] = e.ShortMark()
	}
	t.Outline.Generation++
	t.mu.Unlock()
}

func (t *TreeState) IsLoaded(dirPath string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.loadedDirs[dirPath]
}

type TreeCallbacks struct {
	Palette        theme.Palette
	OnLoadDir      func(worktreeID, dirPath string)
	OnRefresh      func(worktreeID string)
	OnOpenFile     func(worktreeID, filePath string)
	OnBrowseFolder func()
	OnCreateFile   func(worktreeID, relPath string)
	OnCreateDir    func(worktreeID, relPath string)
	OnDeletePath   func(worktreeID, relPath string)
}

func RenderTree(c *ui.Context, t *TreeState, cb TreeCallbacks) {
	p := cb.Palette
	t.mu.RLock()
	roots := append([]string(nil), t.roots...)
	loadingRoot := t.LoadingRoot
	lastErr := t.LastError
	wtID := t.WorktreeID
	wtLabel := t.WorktreeLabel
	wtPath := t.WorktreePath
	t.mu.RUnlock()

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		// Workspace header & quick toolbar
		ui.Row(c).FillWidth().Height(34).PaddingX(10).Gap(4).Background(p.BgPanel).Children(func() {
			title := wtLabel
			if title == "" && wtPath != "" {
				title = filepath.Base(wtPath)
			}
			if title == "" {
				title = "EXPLORER"
			}
			ui.Text(c, strings.ToUpper(title)).
				FontSize(11).FontWeight(700).TextColor(p.TextSecondary).SingleLine().FillWidth()

			if wtID != "" {
				if iconBtn(c, "+F", p) {
					t.NewItemIsDir = false
					t.NewItemPath = ""
					t.NewItemModalOpen = true
				}
				if iconBtn(c, "+D", p) {
					t.NewItemIsDir = true
					t.NewItemPath = ""
					t.NewItemModalOpen = true
				}
				if iconBtn(c, "↻", p) && cb.OnRefresh != nil {
					cb.OnRefresh(wtID)
				}
			}
		})
		theme.HDivider(c, p.BorderSubtle)

		if wtID == "" {
			// Empty state: direct native folder browser CTA
			ui.Column(c).Fill().Padding(16).Gap(10).Children(func() {
				ui.Text(c, "No folder open").FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
				ui.Text(c, "Open any local git repository or project directory to browse files, edit code, and inspect git diffs.").
					FontSize(11).TextColor(p.TextMuted)
				if ui.PrimaryButton(c, "Open Project Folder…").FillWidth().Clicked() && cb.OnBrowseFolder != nil {
					cb.OnBrowseFolder()
				}
			})
			return
		}

		if lastErr != "" {
			ui.Column(c).FillWidth().Padding(10).Gap(6).Background(p.DangerSoft).Children(func() {
				ui.Text(c, "Failed to read folder").FontSize(11).FontWeight(600).TextColor(p.Danger)
				ui.Text(c, lastErr).FontSize(10).TextColor(p.TextSecondary)
				if ui.Button(c, "Retry").Clicked() && cb.OnRefresh != nil {
					cb.OnRefresh(wtID)
				}
			})
		}

		if len(roots) == 0 {
			ui.Column(c).Fill().Padding(14).Gap(6).Children(func() {
				if loadingRoot {
					ui.Text(c, "Loading workspace files…").FontSize(12).TextColor(p.TextMuted)
				} else {
					ui.Text(c, "Folder is empty").FontSize(12).TextColor(p.TextMuted)
				}
			})
			return
		}

		t.Outline.Indent = 14
		t.Outline.List.SelectionColor = p.BgActive
		t.Outline.List.SelectionTextColor = p.TextPrimary
		ui.Outline[string](c, &t.Outline, roots,
			func(item string) []string {
				t.mu.Lock()
				isDir := t.isDir[item]
				kids := t.children[item]
				loaded := t.loadedDirs[item]
				loading := t.loadingDirs[item]
				if isDir && !loaded && !loading && t.Outline.Open.Has(item) {
					t.loadingDirs[item] = true
					t.mu.Unlock()
					if cb.OnLoadDir != nil {
						cb.OnLoadDir(wtID, item)
					}
					return kids
				}
				t.mu.Unlock()
				if !isDir {
					return nil
				}
				return kids
			},
			func(item string) {
				t.mu.RLock()
				isDir := t.isDir[item]
				mark := t.gitMarks[item]
				t.mu.RUnlock()

				row := ui.Row(c).FillWidth().PaddingX(6).PaddingY(4).Radius(5).Gap(6)
				if row.Hovered() {
					row.Background(p.BgHover)
				}
				row.Children(func() {
					badge, badgeCol := fileTypeGlyph(item, isDir, t.Outline.Open.Has(item), p)
					ui.Text(c, badge).FontSize(11).TextColor(badgeCol)
					nameCol := p.TextPrimary
					if mark != "" {
						nameCol = gitMarkColor(mark, p)
					} else if isDir {
						nameCol = p.TextPrimary
					}
					ui.Text(c, path.Base(item)).FontSize(12).TextColor(nameCol).SingleLine().FillWidth()
					if mark != "" {
						ui.Text(c, mark).FontSize(10).FontWeight(700).TextColor(gitMarkColor(mark, p))
					}
				})
				if row.Clicked() {
					if isDir {
						if t.Outline.Open.Has(item) {
							t.Outline.Open.Remove(item)
						} else {
							t.Outline.Open.Add(item)
							if !t.IsLoaded(item) && cb.OnLoadDir != nil {
								cb.OnLoadDir(wtID, item)
							}
						}
						t.Outline.Generation++
					} else if cb.OnOpenFile != nil {
						cb.OnOpenFile(wtID, item)
					}
				}
			},
		).Fill()
	})

	if t.NewItemModalOpen {
		ui.Modal(c, &t.NewItemModalOpen, func() {
			title := "New File"
			if t.NewItemIsDir {
				title = "New Folder"
			}
			ui.Column(c).Width(400).Padding(18).Gap(12).Background(p.BgPanel).Border(1, p.BorderStrong).Radius(10).Children(func() {
				ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
				ui.TextInput(c, &t.NewItemPath).Placeholder("relative/path/to/item").FillWidth()
				ui.Row(c).Gap(8).Children(func() {
					ui.Box(c).FillWidth()
					if ui.Button(c, "Cancel").Clicked() {
						t.NewItemModalOpen = false
					}
					if ui.PrimaryButton(c, "Create").Clicked() {
						rel := strings.TrimSpace(t.NewItemPath)
						if rel != "" {
							if t.NewItemIsDir && cb.OnCreateDir != nil {
								cb.OnCreateDir(wtID, rel)
							} else if !t.NewItemIsDir && cb.OnCreateFile != nil {
								cb.OnCreateFile(wtID, rel)
							}
						}
						t.NewItemModalOpen = false
					}
				})
			})
		})
	}
}

func iconBtn(c *ui.Context, label string, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(6).PaddingY(3).Radius(5)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() { ui.Text(c, label).FontSize(11).TextColor(p.TextSecondary) })
	return b.Clicked()
}

func fileTypeGlyph(relPath string, isDir, isOpen bool, p theme.Palette) (string, ui.Color) {
	if isDir {
		if isOpen {
			return "📂", p.Accent
		}
		return "📁", p.TextSecondary
	}
	switch strings.ToLower(path.Ext(relPath)) {
	case ".go":
		return "go", ui.Hex("#4fd1c5")
	case ".ts", ".tsx":
		return "ts", ui.Hex("#60a5fa")
	case ".js", ".mjs", ".cjs", ".jsx":
		return "js", ui.Hex("#facc15")
	case ".json", ".yaml", ".yml", ".toml":
		return "{}", ui.Hex("#c084fc")
	case ".md", ".txt":
		return "md", p.TextSecondary
	case ".sh", ".ps1":
		return "$_", ui.Hex("#34d399")
	default:
		return "·", p.TextMuted
	}
}

func gitMarkColor(mark string, p theme.Palette) ui.Color {
	switch mark {
	case "M":
		return p.Warning
	case "A", "?":
		return p.Success
	case "D", "U":
		return p.Danger
	default:
		return p.TextMuted
	}
}
