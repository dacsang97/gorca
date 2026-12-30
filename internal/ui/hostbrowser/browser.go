// Package hostbrowser is the dialog that picks a folder on a host, for the hosts whose folders
// the system's own chooser cannot show.
package hostbrowser

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/egoist/mygo/ui"
)

type Folder struct {
	Name, Path string
	Repo       bool // holds a Git repository
}

// Listing is the folders in a folder of the host.
type Listing struct {
	Path      string
	Folders   []Folder
	Truncated bool // the host left some out
}

// Request says what to browse.
type Request struct {
	Host  string // its name
	Start string // the folder shown first, "" for the home folder
	// List reads a folder, "" for the home folder, and calls done on the UI thread.
	List     func(path string, done func(Listing, error))
	OnSelect func(path string)
	OnClose  func()
}

// Browser keeps the dialog. Make it with New; it is used on the UI thread only.
type Browser struct {
	open   *ui.Signal[bool]
	query  *ui.Signal[string]
	cursor *ui.Signal[int] // the row the keys are on, -1 for none

	rev   rx.Rev // Of the fields below
	req   Request
	base  Listing // the folder navigated to
	typed Listing // the folder of the path in the field, while there is one
	asked string  // that folder, as last asked for
	home  string
	// entering is set while the whole path in the field is being opened, and after that failed.
	entering bool
	loading  bool
	problem  string
	gen      int
	known    map[string]Listing
}

func New() *Browser {
	return &Browser{open: ui.NewSignal(false), query: ui.NewSignal(""), cursor: ui.NewSignal(0)}
}

// Open shows the dialog, starting over.
func (b *Browser) Open(req Request) {
	b.Close()
	b.req = req
	b.base, b.typed, b.asked, b.home, b.problem = Listing{}, Listing{}, "", "", ""
	b.known = map[string]Listing{}
	b.open.Set(true)
	b.start()
}

// start opens the first folder: the one asked for, or home where that names none.
func (b *Browser) start() {
	switch start := b.req.Start; {
	case strings.HasPrefix(start, "~"):
		b.resolved(start, b.navigate)
	case isAbs(start):
		b.navigate(start)
	default:
		b.navigate("")
	}
}

// Close hides the dialog. What it still waits for is dropped.
func (b *Browser) Close() {
	b.gen++
	b.open.Set(false)
}

// read gives then the listing of path, unless something else was asked for meanwhile.
func (b *Browser) read(path string, then func(Listing)) {
	b.gen++
	gen := b.gen
	b.problem = ""
	if have, ok := b.known[path]; ok {
		b.loading = false
		then(have)
		b.rev.Touch()
		return
	}
	b.loading = true
	b.rev.Touch()
	b.req.List(path, func(l Listing, err error) {
		if b.gen != gen {
			return
		}
		b.loading = false
		if err != nil {
			b.problem = problemText(err)
		} else {
			b.known[path], b.known[l.Path] = l, l
			if path == "" {
				b.home = l.Path
			}
			then(l)
		}
		b.rev.Touch()
	})
}

// withHome runs then once the home folder is known.
func (b *Browser) withHome(then func()) {
	if b.home != "" {
		then()
		return
	}
	b.read("", func(Listing) { then() })
}

// navigate opens a folder and empties the field.
func (b *Browser) navigate(path string) {
	b.query.Set("")
	b.asked, b.typed, b.entering = "", Listing{}, false
	b.cursor.Set(0)
	b.read(path, func(l Listing) {
		b.base = l
		b.cursor.Set(0)
	})
}

// edited follows the field: a path shows the folder it names, anything else filters.
func (b *Browser) edited() {
	dir, rest, isPath := splitTyped(b.query.Peek(), isWindows(b.base.Path))
	if isPath && rest == "" {
		b.cursor.Set(-1) // Enter opens the folder typed.
	} else {
		b.cursor.Set(0)
	}
	if !isPath {
		if b.asked != "" {
			b.gen++
			b.asked, b.typed, b.entering, b.loading, b.problem = "", Listing{}, false, false, ""
			b.rev.Touch()
			if b.base.Path == "" { // The path was typed before the first folder came.
				b.read("", func(l Listing) { b.base = l })
			}
		}
		return
	}
	if dir == b.asked && !b.entering {
		return
	}
	b.asked, b.entering = dir, false
	b.resolved(dir, func(path string) {
		b.read(path, func(l Listing) { b.typed = l })
	})
}

func (b *Browser) resolved(typed string, then func(path string)) {
	base := b.base.Path
	if isAbs(typed) || base != "" && !strings.HasPrefix(typed, "~") {
		then(resolve(typed, base, ""))
		return
	}
	b.withHome(func() {
		if base == "" {
			base = b.home
		}
		then(resolve(typed, base, b.home))
	})
}

// shown is the folder whose rows are on screen.
func (b *Browser) shown() Listing {
	b.rev.Track()
	if b.asked != "" {
		return b.typed
	}
	return b.base
}

// rows are the folders on screen that match what is typed, best matches first.
func (b *Browser) rows() []Folder {
	all := b.shown().Folders
	b.rev.Track()
	if b.asked != "" && (b.loading || b.problem != "") {
		return nil
	}
	_, filter, _ := splitTyped(b.query.Get(), isWindows(b.base.Path))
	exact := filter
	filter = strings.ToLower(filter)
	if filter == "" {
		return slices.Clone(all)
	}
	var is, starts, holds []Folder
	for _, f := range all {
		switch name := strings.ToLower(f.Name); {
		case f.Name == exact:
			is = append(is, f)
		case strings.HasPrefix(name, filter):
			starts = append(starts, f)
		case strings.Contains(name, filter):
			holds = append(holds, f)
		}
	}
	return slices.Concat(is, starts, holds)
}

// chosen is the folder Select takes, "" while there is none: a path typed halfway names none yet.
func (b *Browser) chosen() string {
	b.rev.Track()
	_, rest, isPath := splitTyped(b.query.Get(), isWindows(b.base.Path))
	at := b.shown()
	if b.loading || b.problem != "" && b.asked != "" || isPath && rest != "" || listsDrives(at) {
		return ""
	}
	return at.Path
}

func listsDrives(l Listing) bool {
	return l.Path == "/" && len(l.Folders) > 0 && isDrive(l.Folders[0].Path)
}

// enter opens the row the keys are on, or else the path typed.
func (b *Browser) enter() {
	rows, at := ui.Untrack(b.rows), b.cursor.Peek()
	_, rest, isPath := splitTyped(b.query.Peek(), isWindows(b.base.Path))
	// The host may have left out the very folder typed.
	unlisted := isPath && at == 0 && len(rows) > 0 && rows[0].Name != rest && ui.Untrack(b.shown).Truncated
	if at >= 0 && at < len(rows) && !unlisted && (b.asked != "" || !b.loading) {
		b.navigate(rows[at].Path)
		return
	}
	if !isPath {
		return
	}
	b.entering = true
	// The path stays in the field until it opens, to be corrected if it does not.
	b.resolved(strings.TrimSpace(b.query.Peek()), func(path string) {
		b.read(path, func(l Listing) {
			b.query.Set("")
			b.cursor.Set(0)
			b.asked, b.typed, b.entering, b.base = "", Listing{}, false, l
		})
	})
}

func (b *Browser) up() {
	if at := ui.Untrack(b.shown).Path; at != "" && at != "/" {
		b.navigate(parent(at))
	}
}

func (b *Browser) pick() {
	path := ui.Untrack(b.chosen)
	if path == "" || !b.open.Peek() {
		return
	}
	b.Close()
	if b.req.OnSelect != nil {
		b.req.OnSelect(path)
	}
}

// problemText words the codes a host answers with.
func problemText(err error) string {
	text := err.Error()
	switch {
	case strings.Contains(text, "file_not_found"):
		return "This folder does not exist."
	case strings.Contains(text, "permission_denied"):
		return "You do not have permission to open this folder."
	case strings.Contains(text, "Unable to read workspace path"):
		return "This is not a folder that can be opened."
	}
	return text
}
