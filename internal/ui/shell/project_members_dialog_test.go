package shell

import (
	"fmt"
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestProjectMembersDialogPickerSearchesLargeScansAndSelectsRepos(t *testing.T) {
	repos := make([]orcarpc.RepoInfo, 100)
	for i := range repos {
		repos[i] = orcarpc.RepoInfo{
			ID:          fmt.Sprintf("repo-%03d", i),
			DisplayName: fmt.Sprintf("Project %03d", i),
			Path:        fmt.Sprintf("/repos/project-%03d", i),
		}
	}
	repos = append(repos, orcarpc.RepoInfo{
		ID: "grouped", DisplayName: "Already grouped", Path: "/repos/grouped", ProjectGroupID: "another-parent",
	})
	d := &projectMembersDialog{
		open:     true,
		mode:     "initial",
		parent:   state.Project{Name: "Parent", Path: "/repos/parent"},
		repos:    repos,
		selected: map[string]bool{},
	}
	tester := projectMembersDialogTester(d, nil)
	tester.Frame()
	if !tester.HasText("Choose Git repositories under Parent") {
		t.Fatalf("initial picker did not explain selection and skip: %v", tester.Texts())
	}
	grouped, ok := tester.AccessByRole(ui.RoleCheckBox, "Already grouped — /repos/grouped")
	if !ok || !grouped.Disabled {
		t.Fatalf("repository already in a project group should be disabled: %+v, found=%v", grouped, ok)
	}
	if err := tester.Click("Search repositories by name or path"); err != nil {
		t.Fatal(err)
	}
	tester.Type("Project 099")
	tester.Frame()
	choiceName := "Project 099 — /repos/project-099"
	choice, ok := tester.AccessByRole(ui.RoleCheckBox, choiceName)
	if !ok || choice.Disabled {
		t.Fatalf("search did not expose the matching repository: %+v, found=%v", choice, ok)
	}
	if tester.HasText("Project 000") {
		t.Fatal("search left unrelated repositories visible")
	}
	if err := tester.Click(choiceName); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !d.selected["/repos/project-099"] {
		t.Fatal("selected repository path was not recorded")
	}
}

func TestProjectMembersDialogManageReordersDetachesAndAdds(t *testing.T) {
	d := &projectMembersDialog{
		open:   true,
		mode:   "manage",
		parent: state.Project{ID: "parent", Name: "Parent"},
		members: []state.Project{
			{ID: "child-a", Name: "Child A", Path: "/repos/a"},
			{ID: "child-b", Name: "Child B", Path: "/repos/b"},
		},
		repos: []orcarpc.RepoInfo{
			{ID: "child-c", DisplayName: "Child C", Path: "/repos/c"},
			{ID: "grouped", DisplayName: "Grouped", Path: "/repos/grouped", ProjectGroupID: "other"},
		},
		selected: map[string]bool{},
		detached: map[string]bool{},
	}
	tester := projectMembersDialogTester(d, nil)
	tester.Frame()
	if err := tester.Click("Move Child B up"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if got := []string{d.members[0].ID, d.members[1].ID}; !slices.Equal(got, []string{"child-b", "child-a"}) {
		t.Fatalf("move up did not reorder members: %v", got)
	}
	if err := tester.Click("Mark Child B for removal"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !d.detached["child-b"] || !tester.HasText("Pending detach") {
		t.Fatal("detach should be pending while the member remains visible")
	}
	params, err := d.changes()
	if err != nil || !slices.Equal(params.DetachIDs, []string{"child-b"}) || !slices.Equal(params.Order, []string{"child-a"}) {
		t.Fatalf("pending detach/order were not retained: %+v, %v", params, err)
	}
	if err := tester.Click("Keep Child B in this project"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if d.detached["child-b"] {
		t.Fatal("undo did not restore the member")
	}
	choice := "Child C — /repos/c"
	if err := tester.Click(choice); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !d.selected["/repos/c"] {
		t.Fatal("available repository was not selected for addition")
	}
	if _, ok := tester.AccessByRole(ui.RoleCheckBox, "Grouped — /repos/grouped"); ok {
		t.Fatal("repository in another project group appeared as available")
	}
}

func TestProjectMembersDialogFormRequirementsAndDetachCopy(t *testing.T) {
	create := &projectMembersDialog{open: true, mode: "create", parent: state.Project{Name: "Parent", Path: "/repos/parent"}}
	tester := projectMembersDialogTester(create, nil)
	tester.Frame()
	if !tester.HasText("Create a workspace folder inside Parent") {
		t.Fatalf("create mode missing parent context: %v", tester.Texts())
	}
	if action, ok := tester.Access("Create"); !ok || !action.Disabled {
		t.Fatalf("create should require a folder name: %+v, found=%v", action, ok)
	}
	typeIntoProjectMembersField(t, tester, "Folder name", "child")
	if create.name != "child" {
		t.Fatalf("folder name input did not update: %q", create.name)
	}
	if action, ok := tester.Access("Create"); !ok || action.Disabled {
		t.Fatalf("a folder name should enable create: %+v, found=%v", action, ok)
	}

	clone := &projectMembersDialog{open: true, mode: "clone", parent: state.Project{Name: "Parent", Path: "/repos/parent"}}
	tester = projectMembersDialogTester(clone, nil)
	tester.Frame()
	if action, ok := tester.Access("Clone"); !ok || !action.Disabled {
		t.Fatalf("clone should require a URL and folder name: %+v, found=%v", action, ok)
	}
	typeIntoProjectMembersField(t, tester, "Repository URL", "https://example.test/repository.git")
	if clone.url != "https://example.test/repository.git" {
		t.Fatalf("repository URL input did not update: %q", clone.url)
	}
	if action, ok := tester.Access("Clone"); !ok || !action.Disabled {
		t.Fatal("clone should still require the destination folder name")
	}
	typeIntoProjectMembersField(t, tester, "Folder name", "repository")
	if clone.name != "repository" {
		t.Fatalf("clone folder name input did not update: %q", clone.name)
	}
	if action, ok := tester.Access("Clone"); !ok || action.Disabled {
		t.Fatalf("valid clone fields should enable clone: %+v, found=%v", action, ok)
	}

	detach := &projectMembersDialog{open: true, mode: "detach", parent: state.Project{Name: "Child", Path: "/repos/parent/child"}}
	tester = projectMembersDialogTester(detach, nil)
	tester.Frame()
	if !tester.HasText("This removes the workspace from its parent project. Its files stay on disk.") {
		t.Fatalf("detach confirmation should state that files remain on disk: %v", tester.Texts())
	}
}

func TestProjectMembersDialogBrowseRescanAndCancel(t *testing.T) {
	d := &projectMembersDialog{
		open:      true,
		mode:      "add",
		parent:    state.Project{Name: "Parent", Path: "/repos/parent"},
		canBrowse: true,
		selected:  map[string]bool{},
	}
	var browses, rescans, submits int
	tester := ui.NewTester(func(c *ui.Context) {
		d.render(c, theme.Light, func() { submits++ }, func() { browses++ }, func() { rescans++ })
	}, 720, 560)
	tester.Frame()
	if err := tester.Click("Rescan"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Browse…"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if browses != 1 || rescans != 1 {
		t.Fatalf("browse/rescan callbacks were not called once: browse=%d rescan=%d", browses, rescans)
	}
	if err := tester.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if d.open || submits != 0 {
		t.Fatalf("cancel should close without submitting: open=%v submits=%d", d.open, submits)
	}
}

func projectMembersDialogTester(d *projectMembersDialog, submit func()) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		d.render(c, theme.Light, submit, func() {}, func() {})
	}, 720, 560)
}

func typeIntoProjectMembersField(t *testing.T, tester *ui.Tester, label, value string) {
	t.Helper()
	field, ok := tester.AccessByRole(ui.RoleTextField, label)
	if !ok || field.Bounds.W <= 0 || field.Bounds.H <= 0 {
		t.Fatalf("text field %q is missing or offscreen: %+v, found=%v", label, field, ok)
	}
	tester.ClickAt(field.Bounds.X+field.Bounds.W/2, field.Bounds.Y+field.Bounds.H/2)
	tester.Type(value)
	tester.Frame()
}
