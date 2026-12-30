package bots

import (
	"bytes"
	"fmt"
	"image/png"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/botbundle"
	"github.com/egoist/mygo/ui"
)

// BundleDraft is the dialog that shows a bot being exported, or an exported one about to be made
// here: what is in it, and what the owner leaves out.
type BundleDraft struct {
	Bot      Bot    // the bot being exported; zero for an import
	Import   bool   // the zip is being taken in
	FileName string // the zip it came from
	Where    string // the computer an import makes the bot on
	Machine  string // that computer's id
	Working  bool   // it is being saved or made
	Problem  string

	open  *OpenBundle // nil while an export is being gathered
	omit  botbundle.Omit
	batch bool   // a BatchDraft holds it, and is what saves or makes the bot
	page  string // "" is the overview
	entry string // the file or automation read on top of page
}

// OpenBundle is a bundle read and checked.
type OpenBundle struct {
	botbundle.Bundle
	flags   []botbundle.Flag
	picture *ui.Bitmap
}

const maxBundlePicture = 2048

// ReadBundle opens a zip. It takes a while for a large one, so it does not belong in a view.
func ReadBundle(zip []byte) (*OpenBundle, error) {
	b, err := botbundle.Read(zip)
	if err != nil {
		return nil, err
	}
	out := &OpenBundle{Bundle: b, flags: botbundle.Check(b)}
	if data := b.Files[botbundle.AvatarName]; data != nil {
		// The size is known before the picture is made, so a small file can't fill the memory.
		if c, err := png.DecodeConfig(bytes.NewReader(data)); err == nil && c.Width <= maxBundlePicture && c.Height <= maxBundlePicture {
			out.picture, _ = ui.DecodeBitmapScaled(data, 128)
		}
	}
	return out, nil
}

// Opened gives the dialog what it shows.
func (d *BundleDraft) Opened(b *OpenBundle) { d.open = b }

// Chosen is the bundle without what the owner left out.
func (d *BundleDraft) Chosen() botbundle.Bundle { return d.open.Without(d.omit) }

func (d *BundleDraft) name() string {
	if d.open != nil {
		return d.open.Bot.Name
	}
	return d.Bot.Name
}

func (d *BundleDraft) face() face {
	if d.open == nil {
		return faceOf(d.Bot)
	}
	b := d.open.Bot
	return face{b.Avatar, b.AvatarColor, b.AvatarOutfit, b.Agent, b.Name}
}

// purpose is the first words of the soul that are not a heading.
func (d *BundleDraft) purpose() string {
	if d.open == nil {
		return ""
	}
	for line := range strings.Lines(string(d.open.Files[botbundle.SoulName])) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			if r := []rune(line); len(r) > 300 {
				line = string(r[:300]) + "…"
			}
			return line
		}
	}
	return "No purpose yet"
}

// skillOf is the skill a file belongs to, "" for none.
func skillOf(file string) string {
	rest, ok := strings.CutPrefix(file, "skills/")
	if !ok {
		return ""
	}
	skill, _, _ := strings.Cut(rest, "/")
	return skill
}

// flags are the reasons to look at what is still in the bundle.
func (d *BundleDraft) flags() []botbundle.Flag {
	if d.open == nil {
		return nil
	}
	var out []botbundle.Flag
	for _, f := range d.open.flags {
		if d.omit.Memory[f.Where] || d.omit.Skills[skillOf(f.Where)] {
			continue
		}
		named, kept := false, false
		for i, a := range d.open.Automations {
			if a.Name == f.Where {
				named, kept = true, kept || !d.omit.Automations[i]
			}
		}
		if named && !kept {
			continue
		}
		out = append(out, f)
	}
	return out
}

func flagText(f botbundle.Flag) string {
	if f.Line == 0 {
		return f.What
	}
	return fmt.Sprintf("%s on line %d", f.What, f.Line)
}

// bundleItem is a part the owner can leave out.
type bundleItem struct {
	key, title, detail string
	entry              string // what opens to be read; "" for nothing
	notes              []string
}

const (
	bundleSoul        = "Soul"
	bundleSkills      = "Skills"
	bundleAutomations = "Automations"
	bundleTools       = "Tools"
	bundleMemory      = "Memory"
	bundleLeftOut     = "Not included"
	bundleSafety      = "Safety check"
)

// items are the parts of a page.
func (d *BundleDraft) items(page string) []bundleItem {
	b := d.open
	if b == nil {
		return nil
	}
	notes := func(where func(string) bool) []string {
		var out []string
		for _, f := range b.flags {
			if where(f.Where) {
				out = append(out, flagText(f))
			}
		}
		return out
	}
	var out []bundleItem
	switch page {
	case bundleSkills:
		for _, skill := range b.Skills() {
			out = append(out, bundleItem{
				key: skill.Name, title: skill.Name, detail: plural(len(skill.Files), "file"), entry: skill.Name,
				notes: notes(func(where string) bool { return skillOf(where) == skill.Name }),
			})
		}
	case bundleAutomations:
		for i, a := range b.Automations {
			key := fmt.Sprint(i)
			out = append(out, bundleItem{
				key: key, title: a.Name, detail: strings.Join(strings.Fields(a.Prompt), " "), entry: key,
				notes: notes(func(where string) bool { return where == a.Name }),
			})
		}
	case bundleTools:
		for _, t := range b.Tools {
			item := bundleItem{key: t.Name, title: t.Name, detail: "Contacts " + t.URL}
			if t.URL == "" {
				item.detail = "Runs " + strings.Join(t.Command, " ")
				if d.Import {
					item.notes = append(item.notes, "Waits for your approval before it runs")
				}
			}
			if len(t.EnvNames) > 0 {
				item.notes = append(item.notes, "Needs "+strings.Join(t.EnvNames, ", ")+", which are not in the file")
			}
			out = append(out, item)
		}
	case bundleMemory:
		for _, name := range b.Memory() {
			out = append(out, bundleItem{
				key: name, title: strings.TrimPrefix(name, "memory/"), detail: plural(botbundle.Lines(b.Files[name]), "line"), entry: name,
				notes: notes(func(where string) bool { return where == name }),
			})
		}
	}
	return out
}

func plural(n int, noun string) string {
	return fmt.Sprintf("%d %s%s", n, noun, choose(n == 1, "", "s"))
}

func (d *BundleDraft) left(page string, i int, key string) bool {
	switch page {
	case bundleSkills:
		return d.omit.Skills[key]
	case bundleTools:
		return d.omit.Tools[key]
	case bundleMemory:
		return d.omit.Memory[key]
	}
	return d.omit.Automations[i]
}

func (d *BundleDraft) leave(page string, i int, key string, out bool) {
	switch page {
	case bundleSkills:
		setFlag(&d.omit.Skills, key, out)
	case bundleTools:
		setFlag(&d.omit.Tools, key, out)
	case bundleMemory:
		setFlag(&d.omit.Memory, key, out)
	case bundleAutomations:
		if d.omit.Automations == nil {
			d.omit.Automations = map[int]bool{}
		}
		d.omit.Automations[i] = out
	}
}

// kept counts a page's parts that go along, of all it has.
func (d *BundleDraft) kept(page string) (kept, all int) {
	items := d.items(page)
	for i, item := range items {
		if !d.left(page, i, item.key) {
			kept++
		}
	}
	return kept, len(items)
}

// summary is what the overview says of a page: the parts by name, or how many of them go along.
func (d *BundleDraft) summary(page string) string {
	kept, all := d.kept(page)
	switch {
	case all == 0:
		return "None"
	case page == bundleMemory || kept < all:
		return fmt.Sprintf("%d of %d", kept, all)
	}
	var names []string
	for _, item := range d.items(page) {
		names = append(names, item.title)
	}
	return strings.Join(names, ", ")
}

const nothingFound = "Nothing found"

// safety sums up the check: secrets are worse than the rest.
func (d *BundleDraft) safety() (text string, secret bool) {
	flags := d.flags()
	if len(flags) == 0 {
		return nothingFound, false
	}
	return plural(len(flags), "warning"), slices.ContainsFunc(flags, func(f botbundle.Flag) bool { return f.What == "Possible secret" })
}
