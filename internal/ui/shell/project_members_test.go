package shell

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

func TestMembershipChangeUsesSelectedPathsAndOrderedDirectMembers(t *testing.T) {
	projects := []state.Project{
		{ID: "p", Name: "naops", Kind: "folder"},
		{ID: "second", ProjectGroupID: "p", ProjectGroupOrder: 2},
		{ID: "external"},
		{ID: "other", ProjectGroupID: "second"},
		{ID: "first", ProjectGroupID: "p", ProjectGroupOrder: 1},
		{ID: "third", ProjectGroupID: "p", ProjectGroupOrder: 3},
	}
	members := projectMembers(projects, "p")
	if len(members) != 3 || members[0].ID != "first" || members[1].ID != "second" || projects[1].ID != "second" {
		t.Fatalf("wrong members: %+v", members)
	}
	members[2], members[0] = members[0], members[2]
	d := newProjectMembersDialog("manage", projects[0])
	d.members, d.detached = members, map[string]bool{"second": true}
	d.repos = []orcarpc.RepoInfo{{Path: "/p/gorca", ProjectGroupID: "p"}, {Path: "/p/natouch"}, {Path: "/p/nakube"}, {Path: "/p/another", ProjectGroupID: "other"}}
	d.selected = map[string]bool{"/p/gorca": true, "/p/natouch": true, "/p/another": true, "/p/no-longer-here": true}
	d.path.Set("/p/natouch")
	params, err := d.changes()
	if err != nil || params.ParentID != "p" || !slices.Equal(params.Paths, []string{"/p/natouch"}) || !slices.Equal(params.Order, []string{"third", "first"}) || !slices.Equal(params.DetachIDs, []string{"second"}) {
		t.Fatalf("wrong edit %+v %v", params, err)
	}
	d = newProjectMembersDialog("detach", projects[1])
	params, err = d.changes()
	if err != nil || params.ParentID != "p" || !slices.Equal(params.DetachIDs, []string{"second"}) {
		t.Fatalf("wrong parent for detached child %+v %v", params, err)
	}
}

func TestMembershipChangeCreateAndClone(t *testing.T) {
	d := newProjectMembersDialog("create", state.Project{ID: "parent"})
	d.initGit.Set(true)
	for _, name := range []string{"", "..", "/outside", "../outside", `..\elsewhere`} {
		d.name.Set(name)
		if _, err := d.changes(); err == nil {
			t.Fatalf("accepted invalid child %q", name)
		}
	}
	d.name.Set(" New folder ")
	create, err := d.changes()
	if err != nil || create.CreateName != "New folder" || !create.InitGit || create.ParentID != "parent" {
		t.Fatalf("bad folder change %+v %v", create, err)
	}
	d.mode = "clone"
	if _, err := d.changes(); err == nil {
		t.Fatal("missing clone URL created a folder")
	}
	d.url.Set("https://example.invalid/org/repo.git")
	clone, err := d.changes()
	if err != nil || clone.InitGit || clone.CloneURL != d.url.Peek() || clone.CreateName != create.CreateName {
		t.Fatalf("bad clone change %+v %v", clone, err)
	}
}

func TestProjectDiscoveryOnlyBadgesNewReposOnCurrentHost(t *testing.T) {
	a := NewApp(state.NewStore(nil), nil, "")
	a.client = &orcarpc.Client{}
	before := []orcarpc.RepoInfo{{Path: "/p/gorca", ProjectGroupID: "p"}, {Path: "/p/ignored"}}
	a.applyDiscovery("p", before)
	if a.projectBadges()["p"] != 0 {
		t.Fatal("initial scan should not nag about ignored repos")
	}
	detached := slices.Clone(before)
	detached[0].ProjectGroupID = ""
	a.applyDiscovery("p", detached)
	if a.projectBadges()["p"] != 0 {
		t.Fatal("detaching an existing repository flagged a new clone")
	}
	after := append(before, orcarpc.RepoInfo{Path: "/p/new"})
	a.applyDiscovery("p", after)
	if a.projectBadges()["p"] != 1 {
		t.Fatalf("wrong badge %+v", a.projectBadges())
	}
	a.acknowledgeRepositories("p", after)
	a.applyDiscovery("p", after)
	if a.projectBadges()["p"] != 0 {
		t.Fatal("acknowledged discovery returned")
	}
	a.applyDiscovery("p", before)
	a.applyDiscovery("p", after)
	if a.projectBadges()["p"] != 1 {
		t.Fatal("new clone not detected after removal")
	}
	a.client = &orcarpc.Client{}
	if len(a.projectBadges()) != 0 {
		t.Fatal("another host inherited a badge")
	}
}

func TestDiscoverProjectReposSkipsOverlappingPass(t *testing.T) {
	a := NewApp(state.NewStore(nil), nil, "")
	a.discoveryRunning.Store(true)
	defer a.discoveryRunning.Store(false)
	// Must return immediately without touching Client or panicking when a pass is already in flight.
	a.discoverProjectRepos(t.Context())
}
