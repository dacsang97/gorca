package sidebar

import (
	"cmp"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type resourceMetric struct {
	memory uint64
	cpu    float64
	hasCPU bool
}

func (m *resourceMetric) add(other resourceMetric) {
	m.memory += other.memory
	m.cpu += other.cpu
	m.hasCPU = m.hasCPU || other.hasCPU
}

func makeResourceMetric(memory uint64, cpu *float64) resourceMetric {
	m := resourceMetric{memory: memory}
	if cpu != nil {
		m.cpu, m.hasCPU = *cpu, true
	}
	return m
}

type resourceGroup struct {
	key, title, provider string
	metric               resourceMetric
	children             []*resourceGroup
	pty                  *orcarpc.ResourcePTY
	surface              *ResourceSurface
	isGroup              bool
	ptyCount             int
}

type resourceSort uint8

const (
	resourceSortMem resourceSort = iota
	resourceSortCPU
	resourceSortName
)

type resourceTree struct {
	projects          []*resourceGroup
	app               resourceGroup
	agents, terminals uint64
	orphans           int
	collapsed         map[string]bool
	order             resourceSort
	inverted          bool
}

func (t *resourceTree) replace(data ResourceSnapshot) {
	t.projects = nil
	t.app = resourceGroup{key: "app", title: "GOrca", isGroup: true}
	t.agents, t.terminals, t.orphans = 0, 0, 0
	for i, process := range data.Processes {
		m := makeResourceMetric(process.RSSKiB, process.CPUPercent)
		t.app.metric.add(m)
		t.app.children = append(t.app.children, &resourceGroup{key: "process:" + strconv.Itoa(i), title: process.Title, metric: m})
	}
	if len(data.Processes) == 0 && data.DaemonRSSKiB > 0 {
		t.app.metric.memory = data.DaemonRSSKiB
		t.app.children = append(t.app.children, &resourceGroup{key: "process:orcad", title: "Orcad", metric: t.app.metric})
	}
	projects := make(map[string]*resourceGroup)
	spaces := make(map[string]*resourceGroup)
	add := func(id string, item *resourceGroup) {
		p := data.Projects[id]
		if p.ProjectName == "" {
			p.ProjectID, p.ProjectName = "unknown", "Other workspaces"
			if id == "" {
				p.ProjectID, p.ProjectName = "standalone", "Other terminals"
				if item.surface != nil && item.surface.Kind == "chat" {
					p.ProjectID, p.ProjectName = "bots", "Bots"
				}
			}
		} else if p.ProjectID == "" {
			p.ProjectID = p.ProjectName
		}
		project := projects[p.ProjectID]
		if project == nil {
			project = &resourceGroup{key: "project:" + p.ProjectID, title: p.ProjectName, isGroup: true}
			projects[p.ProjectID] = project
			t.projects = append(t.projects, project)
		}
		project.metric.add(item.metric)
		project.ptyCount += item.ptyCount
		if id == "" {
			project.children = append(project.children, item)
			return
		}
		space := spaces[id]
		if space == nil {
			name := p.WorktreeName
			if name == "" {
				if _, path, _, ok := workspace.SplitWorktreeID(id); ok {
					name = filepath.Base(path)
				} else {
					name = id
				}
			}
			space = &resourceGroup{key: "space:" + id, title: name, isGroup: true}
			spaces[id] = space
			project.children = append(project.children, space)
		}
		space.metric.add(item.metric)
		space.ptyCount += item.ptyCount
		space.children = append(space.children, item)
	}
	for i := range data.PTYs {
		row := &data.PTYs[i]
		if row.Agent != "" {
			t.agents += row.RSSKiB
		} else {
			t.terminals += row.RSSKiB
		}
		if row.Orphan {
			t.orphans++
		}
		add(row.WorktreeID, &resourceGroup{
			key: "pty:" + row.ID, title: resourceTitle(*row), provider: row.Agent,
			metric: makeResourceMetric(row.RSSKiB, row.CPUPercent), pty: row, ptyCount: 1,
		})
	}
	for i := range data.Surfaces {
		row := &data.Surfaces[i]
		add(row.WorktreeID, &resourceGroup{
			key:   "tab:" + row.WorktreeID + ":" + row.PaneID + ":" + row.TabID,
			title: row.Title, provider: row.Provider, surface: row,
		})
	}
	t.sort()
	if len(t.collapsed) != 0 {
		live := make(map[string]bool)
		var visit func(*resourceGroup)
		visit = func(group *resourceGroup) {
			if !group.isGroup {
				return
			}
			live[group.key] = true
			for _, child := range group.children {
				visit(child)
			}
		}
		for _, group := range t.projects {
			visit(group)
		}
		for key := range t.collapsed {
			if key != t.app.key && !live[strings.TrimPrefix(key, "pty-group:")] {
				delete(t.collapsed, key)
			}
		}
	}
}

func (t *resourceTree) toggle(key string) {
	if t.collapsed == nil {
		t.collapsed = make(map[string]bool)
	}
	if t.collapsed[key] {
		delete(t.collapsed, key)
	} else {
		t.collapsed[key] = true
	}
}

func (t *resourceTree) changeSort(order resourceSort) {
	if t.order == order {
		t.inverted = !t.inverted
	} else {
		t.order, t.inverted = order, false
	}
	t.sort()
}

func (t *resourceTree) sort() {
	var sortChildren func([]*resourceGroup)
	sortChildren = func(groups []*resourceGroup) {
		slices.SortStableFunc(groups, func(a, b *resourceGroup) int {
			var order int
			switch t.order {
			case resourceSortMem:
				order = cmp.Compare(b.metric.memory, a.metric.memory)
			case resourceSortCPU:
				if a.metric.hasCPU != b.metric.hasCPU {
					if a.metric.hasCPU {
						return -1
					}
					return 1
				}
				order = cmp.Compare(b.metric.cpu, a.metric.cpu)
			case resourceSortName:
				order = cmp.Compare(a.title, b.title)
			}
			if order != 0 {
				if t.inverted {
					return -order
				}
				return order
			}
			if byName := cmp.Compare(a.title, b.title); byName != 0 {
				return byName
			}
			return cmp.Compare(a.key, b.key)
		})
		for _, group := range groups {
			sortChildren(group.children)
		}
	}
	sortChildren(t.projects)
	// The app is always a separate section after project-owned processes.
}
