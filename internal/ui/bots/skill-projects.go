package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// SkillProjectView is one registered project as bots.skillProjects.scan describes it for a bot:
// Status is local, remote or missing; ReviewStatus is approved, needsReview or unavailable.
type SkillProjectView struct {
	RepoID, Name, Status, ReviewStatus string
	Bound                              bool
}

// SkillProjectReview is the exact text the owner is asked to approve for one project.
type SkillProjectReview struct {
	RepoID, Name, Digest string
	Skills               []struct{ Name, Path, Body string }
	Skipped              []string
}

// SkillScan is what the host reports of a bot's project skill sources: the projects linked to it
// and every project registered on its computer.
type SkillScan struct {
	Projects  []SkillProjectView
	Available []SkillProjectView `json:"availableProjects"`
}

type skillScan struct {
	data    SkillScan
	loading bool
	loaded  bool
	err     error
	review  *skillReviewDialog
}

// ensureSkillScan reads the bot's project skill sources unless a read is already in hand.
func ensureSkillScan(prefs *botPreferences, b Bot, cb Callbacks, force bool) {
	if cb.LoadSkillScan == nil || prefs.scan != nil && !force {
		return
	}
	f := prefs.scan
	if f == nil {
		f = &skillScan{}
		prefs.scan = f
	}
	f.loading = true
	cb.LoadSkillScan(b, func(scan SkillScan, err error) {
		f.loading, f.err = false, err
		if err == nil {
			f.data, f.loaded = scan, true
		}
	})
}

func countLabel(n int, none string) string {
	if n == 0 {
		return none
	}
	return fmt.Sprint(n)
}

// topicsCountLabel counts memory topic files; blank until the folder has been read.
func topicsCountLabel(l *homeListing) string {
	if l == nil || l.loading || l.err != nil {
		return ""
	}
	if len(l.names) == 1 {
		return "1 topic file"
	}
	return fmt.Sprintf("%d topic files", len(l.names))
}

// skillsCountLabel counts the bot's own skills and its linked projects, each once read.
func skillsCountLabel(own *homeListing, scan *skillScan) string {
	var parts []string
	if own != nil && !own.loading && own.err == nil {
		parts = append(parts, fmt.Sprintf("%d own", len(own.names)))
	}
	if scan != nil && scan.loaded {
		if n := len(scan.data.Projects); n > 0 {
			parts = append(parts, fmt.Sprintf("%d from projects", n))
		}
	}
	return strings.Join(parts, " · ")
}

// boundProjectLabel names the bound project from the projects registered on this computer, says
// "Unavailable" when it is no longer one, and stays blank until they are known.
func boundProjectLabel(b Bot, scan *skillScan) string {
	if b.ProjectID == "" {
		return "None"
	}
	if scan == nil || !scan.loaded {
		return ""
	}
	for _, pr := range scan.data.Available {
		if pr.RepoID == b.ProjectID {
			return pr.Name
		}
	}
	return "Unavailable"
}

// renderBoundProject lists the projects registered on this computer. Picking one binds the bot
// to it; the host then clears the secrets the owner granted for the old project, so a bot with
// grants asks first. Nothing is written until a row is chosen (and confirmed).
func renderBoundProject(c *ui.Context, s *State, b Bot, cb Callbacks, note func(string)) {
	p, prefs := cb.Palette, &s.Panel.prefs
	note("The project this bot works in. Changing it clears the project secrets you granted to the bot.")
	ensureSkillScan(prefs, b, cb, false)
	scan := prefs.scan
	switch {
	case scan == nil:
		note("Projects are not available here.")
		return
	case scan.loading:
		note("Loading projects…")
		return
	case scan.err != nil:
		note(scan.err.Error())
		if action(c, "retry-projects", "Retry", p, false) {
			ensureSkillScan(prefs, b, cb, true)
		}
		return
	}
	if prefs.bindTo != "" {
		name := "no project"
		for _, pr := range scan.data.Available {
			if pr.RepoID == prefs.bindTo {
				name = pr.Name
			}
		}
		uikit.Alert(c, fmt.Sprintf("Change %s's project to %s? This clears its %s.", b.Name, name, grantsText(b.ProjectGrantCount)), p, uikit.AlertProps{Tone: uikit.ToneWarning})
		ui.Row(c).Gap(8).Children(func() {
			if action(c, "confirm-bind", "Change project", p, prefs.binding) && cb.OnBindProject != nil {
				prefs.binding = true
				cb.OnBindProject(b, prefs.bindTo)
				prefs.bindTo, prefs.binding = "", false
			}
			if action(c, "cancel-bind", "Cancel", p, prefs.binding) {
				prefs.bindTo = ""
			}
		})
		return
	}
	pick := func(id, name, detail string) {
		on := b.ProjectID == id
		uikit.SettingRow(c, name, detail, nil, p, func() {
			label := "Use"
			if on {
				label = "Bound"
			}
			if uikit.Button(c.Key("bind-"+id), label, p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost, Disabled: on || cb.OnBindProject == nil, Label: label + " " + name}).Clicked() && !on && cb.OnBindProject != nil {
				if b.ProjectGrantCount > 0 {
					prefs.bindTo = id
				} else {
					cb.OnBindProject(b, id)
				}
			}
		})
	}
	pick("", "None", "The bot works only in its own folder.")
	for _, pr := range scan.data.Available {
		pick(pr.RepoID, pr.Name, "")
	}
	if len(scan.data.Available) == 0 {
		note("No projects are registered on this computer yet. Add one from Projects in the sidebar.")
	}
	if b.ProjectID != "" && boundProjectLabel(b, scan) == "Unavailable" {
		note("The bound project is no longer registered on this computer.")
	}
	if b.ProjectGrantCount > 0 {
		note("Granted to this bot: " + grantsText(b.ProjectGrantCount) + ".")
	}
}

func grantsText(n int) string {
	if n == 1 {
		return "1 project secret grant"
	}
	return fmt.Sprintf("%d project secret grants", n)
}
