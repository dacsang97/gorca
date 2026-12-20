package orcadserver

// Skills: bots.skillProjects.scan reads a bot's own skills (skills/<name>/SKILL.md in its home)
// and the skills of linked project folders, without changing anything on disk. The same
// skill validation a bot's chat uses decides which own skills load and which are reported as
// skipped so Settings can explain why a skill did not load.

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

type botSkillInfo struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Folder      string   `json:"folder,omitempty"`
	LoadedBy    []string `json:"loadedBy,omitempty"`
}

type botSkillProjectView struct {
	RepoID       string         `json:"repoId"`
	Name         string         `json:"name"`
	Status       string         `json:"status"` // local | remote | missing
	SkillsDir    *string        `json:"skillsDir"`
	Skills       []botSkillInfo `json:"skills"`
	ReviewStatus string         `json:"reviewStatus,omitempty"`
	// Bound marks the project the bot is bound to; its skills still load only once reviewed.
	Bound bool `json:"bound,omitempty"`
}

type botOwnSkillsView struct {
	SkillsDir string         `json:"skillsDir"`
	Skills    []botSkillInfo `json:"skills"`
	AgentOnly []botSkillInfo `json:"agentOnly"`
	Skipped   []string       `json:"skipped"`
}

type botSkillScanParams struct {
	BotID        string   `json:"botId"`
	RepoIDs      []string `json:"repoIds"`
	ReviewRepoID string   `json:"reviewRepoId"`
}

// botSkillMeta reads the plain name and description of a SKILL.md front matter.
func botSkillMeta(raw []byte) (name, desc string, ok bool) {
	text := strings.TrimPrefix(string(raw), "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return "", "", false
	}
	rest := text[len("---\n"):]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		if !strings.HasSuffix(rest, "\n---") {
			return "", "", false
		}
		end = len(rest) - len("\n---")
	}
	front := rest[:end]
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(front), &doc); err != nil || doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return "", "", false
	}
	mapping := doc.Content[0]
	if mapping.Kind != yaml.MappingNode || len(mapping.Content) == 0 {
		return "", "", false
	}
	fields := map[string]string{}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		k, v := mapping.Content[i], mapping.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Style != 0 || k.Tag != "!!str" || v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
			return "", "", false
		}
		if k.Value != "name" && k.Value != "description" {
			return "", "", false
		}
		if _, dup := fields[k.Value]; dup {
			return "", "", false
		}
		fields[k.Value] = v.Value
	}
	name = strings.Join(strings.Fields(fields["name"]), " ")
	desc = strings.Join(strings.Fields(fields["description"]), " ")
	if name == "" || desc == "" {
		return "", "", false
	}
	return name, desc, true
}

// scanBotOwnSkills reads skills/ in the bot's home without copying or writing anything.
func scanBotOwnSkills(botsRoot, home, botID string) (botOwnSkillsView, []string) {
	out := botOwnSkillsView{Skills: []botSkillInfo{}, AgentOnly: []botSkillInfo{}, Skipped: []string{}}
	r, err := openBotHomeRoot(botsRoot, home)
	if err != nil {
		return out, nil
	}
	defer r.Close()
	out.SkillsDir = filepath.Join(home, "skills")
	var entries []fs.DirEntry
	if f, err := r.Open("skills"); err == nil {
		entries, _ = f.ReadDir(-1)
		_ = f.Close()
	}
	names := make([]string, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() && ent.Type()&os.ModeSymlink == 0 {
			names = append(names, ent.Name())
		}
	}
	sort.Strings(names)
	var total int64
	for _, folder := range names {
		label := botSkillLabel(folder)
		if !botSkillNameOK(folder) || len(out.Skills) >= botSkillsMax {
			out.Skipped = append(out.Skipped, label)
			continue
		}
		raw, err := readRootFile(r, filepath.Join("skills", folder, "SKILL.md"), 256<<10)
		if err != nil {
			out.Skipped = append(out.Skipped, label)
			continue
		}
		cleaned, ok := cleanSkillFile(raw)
		if !ok {
			out.Skipped = append(out.Skipped, label)
			continue
		}
		name, desc, ok := botSkillMeta(cleaned)
		if !ok {
			out.Skipped = append(out.Skipped, label)
			continue
		}
		files := readSkillFiles(r, filepath.Join("skills", folder))
		files["SKILL.md"] = cleaned
		var size int64
		for _, data := range files {
			size += int64(len(data))
		}
		if total+size > botSkillsMaxBytes {
			out.Skipped = append(out.Skipped, label+" (over 10 MB of skills)")
			continue
		}
		total += size
		out.Skills = append(out.Skills, botSkillInfo{Name: name, Description: desc, Folder: folder})
	}
	sort.SliceStable(out.Skills, func(i, j int) bool { return strings.ToLower(out.Skills[i].Name) < strings.ToLower(out.Skills[j].Name) })
	for _, agent := range []struct{ dir, label string }{{".claude", "claude"}, {".agents", "agents"}} {
		base := filepath.Join(agent.dir, "skills")
		parent, err := r.Lstat(agent.dir)
		if err != nil || !parent.IsDir() || parent.Mode()&os.ModeSymlink != 0 {
			continue
		}
		st, err := r.Lstat(base)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		f, err := r.Open(base)
		if err != nil {
			continue
		}
		entries, _ := f.ReadDir(-1)
		_ = f.Close()
		store, _ := openBotSkillStore(botsRoot, botID, agent.dir, false)
		for _, entry := range entries {
			dir := filepath.Join(base, entry.Name())
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if store != nil {
				if skill, err := openSkillDir(r, dir, false); err == nil {
					hashes, _ := botSkillOwnership(store, skill, entry.Name())
					managed := hashes != nil && botSkillMatches(skill, hashes, botSkillAnchor)
					skill.Close()
					if managed {
						continue
					}
				}
			}
			raw, err := readRootFile(r, filepath.Join(dir, "SKILL.md"), 256<<10)
			if err != nil {
				continue
			}
			var meta struct {
				Name        string `yaml:"name"`
				Description string `yaml:"description"`
			}
			text := strings.TrimPrefix(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\ufeff")
			if !strings.HasPrefix(text, "---\n") {
				continue
			}
			front := text[4:]
			end := strings.Index(front, "\n---")
			if end < 0 || yaml.Unmarshal([]byte(front[:end]), &meta) != nil || strings.TrimSpace(meta.Name) == "" || strings.TrimSpace(meta.Description) == "" {
				continue
			}
			out.AgentOnly = append(out.AgentOnly, botSkillInfo{Name: meta.Name, Description: meta.Description, Folder: filepath.Join(home, dir), LoadedBy: []string{agent.label}})
		}
		if store != nil {
			store.Close()
		}
	}
	return out, out.Skipped
}

// botsSkillProjectsScan answers bots.skillProjects.scan: the linked projects' skills, and the
// bot's own skills when botId names one. Reads only; never creates or changes folders.
func (s *runtimeServer) botsSkillProjectsScan(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botSkillScanParams
	_ = json.Unmarshal(raw, &p)
	var b botRecord
	if strings.TrimSpace(p.BotID) != "" {
		bots, err := s.normalizedBots(ctx)
		if err != nil {
			return nil, err
		}
		_, b = findBot(bots, strings.TrimSpace(p.BotID))
		if b == nil {
			return nil, botErr("not_found", "Bot not found")
		}
	}
	repos := s.catalog.currentRepos()
	root, _ := s.botsRoot()
	if p.ReviewRepoID != "" {
		if _, err := s.itemOwnerCall(ctx, raw); err != nil {
			return nil, err
		}
		repo, ok := namedBotSkillRepo(repos, p.ReviewRepoID)
		if b == nil || !ok {
			return nil, botErr("not_found", "Select a bot and a registered project to review")
		}
		review, err := readBotSkillProject(ctx, repo, root)
		if err != nil {
			return nil, err
		}
		return map[string]any{"review": review}, nil
	}
	repoIDs := p.RepoIDs
	if len(repoIDs) == 0 && b != nil {
		if list, ok := b["skillProjects"].([]any); ok {
			for _, v := range list {
				if id, ok := v.(string); ok && strings.TrimSpace(id) != "" {
					repoIDs = append(repoIDs, id)
				}
			}
		}
	}
	approvals := map[string]any{}
	if b != nil {
		approvals, _ = b["skillProjectApprovals"].(map[string]any)
	}
	projects := make([]botSkillProjectView, 0, len(repoIDs))
	for _, id := range repoIDs {
		view := botSkillProjectView{RepoID: id, Name: id, Status: "missing", Skills: []botSkillInfo{}}
		for _, repo := range repos {
			if repo.ID != id {
				continue
			}
			view.Name = repo.Label()
			if view.Name == "" {
				view.Name = id
			}
			if h := strings.TrimSpace(repo.ExecutionHostID); h != "" && h != "local" {
				view.Status = "remote"
				break
			}
			view.Status = "local"
			review, err := readBotSkillProject(ctx, repo, root)
			switch {
			case err != nil:
				view.ReviewStatus = "unavailable"
			case review.Digest == "" || review.Digest != approvals[id]:
				view.ReviewStatus = "needsReview"
			default:
				view.ReviewStatus = "approved"
			}
			for _, doc := range review.Skills {
				view.Skills = append(view.Skills, botSkillInfo{Name: doc.Name, Folder: doc.Path})
			}
			break
		}
		projects = append(projects, view)
	}
	out := map[string]any{"projects": projects}
	if b != nil {
		available := make([]botSkillProjectView, 0, len(repos))
		for _, repo := range repos {
			if localBotSkillRepo(repo) {
				available = append(available, botSkillProjectView{RepoID: repo.ID, Name: repo.Label(), Status: "local", Bound: botString(b, "projectId") == repo.ID})
			}
		}
		sort.SliceStable(available, func(i, j int) bool {
			if available[i].Bound != available[j].Bound {
				return available[i].Bound
			}
			return available[i].Name < available[j].Name
		})
		out["availableProjects"] = available
		ws := s.catalog.currentStore().Workspace()
		if home, ok := botHomeFromWorkspace(ws, b, root); ok {
			own, _ := scanBotOwnSkills(root, home, botString(b, "id"))
			out["own"] = own
		} else {
			out["own"] = botOwnSkillsView{Skills: []botSkillInfo{}, AgentOnly: []botSkillInfo{}, Skipped: []string{}}
		}
	}
	return out, nil
}
