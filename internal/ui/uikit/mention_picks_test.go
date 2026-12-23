package uikit

import "testing"

// draftOf writes "@Ada" picked at rune 3 of "hỏi @Ada nhé".
func draftOf() *MentionPicks {
	d := &MentionPicks{}
	d.Add("hỏi @Ada ", MentionPick{Start: 4, End: 8, ID: "a1", Name: "Ada"}, 9)
	d.Sync("hỏi @Ada nhé", 12)
	return d
}

func wire(d *MentionPicks) string { return LinkMentions(d.text, d.picks) }

func TestPicksFollowTheDraftsEdits(t *testing.T) {
	const link = "[Bot: Ada](bot:a1)"
	for name, edit := range map[string]struct {
		text  string
		caret int
		want  string
	}{
		"before":             {"xin hỏi @Ada nhé", 4, "xin hỏi " + link + " nhé"},
		"after":              {"hỏi @Ada nhé!", 13, "hỏi " + link + " nhé!"},
		"inside":             {"hỏi @Aa nhé", 6, "hỏi @Aa nhé"},
		"removed":            {"hỏi nhé", 4, "hỏi nhé"},
		"run into":           {"hỏi @Adax nhé", 9, "hỏi @Adax nhé"},
		"punctuated":         {"hỏi @Ada, nhé", 9, "hỏi " + link + ", nhé"},
		"same name in front": {"hỏi @Ada @Ada nhé", 9, "hỏi @Ada " + link + " nhé"},
		"same name behind":   {"hỏi @Ada @Ada nhé", 13, "hỏi " + link + " @Ada nhé"},
	} {
		d := draftOf()
		d.Sync(edit.text, edit.caret)
		if got := wire(d); got != edit.want {
			t.Errorf("%s: %q, want %q", name, got, edit.want)
		}
	}

	d := draftOf()
	d.Sync("hỏi @Adax nhé", 9)
	d.Sync("hỏi @Ada nhé", 8)
	if got := wire(d); got != "hỏi "+link+" nhé" {
		t.Errorf("a name run into and freed again: %q", got)
	}

	// An undo or a paste brings a removed pick back; typing the same draft again does not.
	d = draftOf()
	d.Sync("", 0)
	d.Sync("hỏi @Ada nhé", 12)
	if got := wire(d); got != "hỏi "+link+" nhé" {
		t.Errorf("undo of a cleared draft: %q", got)
	}
	d.Sync("", 0)
	for i, text := 1, []rune("hỏi @Ada nhé"); i <= len(text); i++ {
		d.Sync(string(text[:i]), i)
	}
	if got := wire(d); got != "hỏi @Ada nhé" {
		t.Errorf("a draft typed again by hand: %q", got)
	}
	d = draftOf()
	d.Sync("hỏi @da nhé", 5)
	d.undoing = true
	d.Sync("hỏi @Ada nhé", 6)
	if got := wire(d); got != "hỏi "+link+" nhé" {
		t.Errorf("undo of one letter: %q", got)
	}
}
