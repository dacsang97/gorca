package orcadserver

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// OrcaAutomationImportSkip names one Orca automation that was not imported and why.
type OrcaAutomationImportSkip struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// OrcaAutomationImportResult summarizes `gorca.automations.importFromOrca`.
type OrcaAutomationImportResult struct {
	SourceRoot     string                     `json:"sourceRoot"`
	Found          int                        `json:"found"`
	Imported       int                        `json:"imported"`
	AlreadyPresent int                        `json:"alreadyPresent"`
	Skipped        []OrcaAutomationImportSkip `json:"skipped"`
}

// orcaImportTarget is the local project an imported automation is rebound to.
type orcaImportTarget struct {
	sourceID string
	targetID string
	path     string
	isFolder bool
}

// importFromOrca copies the scheduled automations of the active Orca profile into this profile.
// Orca projects are matched to GOrca projects by path, so the user must have added the same
// project to GOrca first. Imported automations start paused: Orca may still be running the
// originals, and enabling one in GOrca recomputes its next run from now.
func (svc *AutomationService) importFromOrca(ctx context.Context) (any, *orcarpc.RPCError) {
	store := svc.s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("runtime_error", "Profile store is read-only until migration completes.")
	}
	src, err := profile.ReadOrcaAutomationSource(ctx, svc.s.root)
	if err != nil {
		if errors.Is(err, profile.ErrNoOrcaAutomationSource) {
			return nil, rpcError("not_found", "No Orca data was found on this computer.")
		}
		return nil, rpcError("runtime_error", "Could not read Orca automations: "+err.Error())
	}
	sourceAutos, _ := decodeAutomationsDomain(src.Automations)
	result := OrcaAutomationImportResult{
		SourceRoot: src.SourceRoot,
		Found:      len(sourceAutos),
		Skipped:    []OrcaAutomationImportSkip{},
	}
	if len(sourceAutos) == 0 {
		return result, nil
	}

	localRepos := svc.s.catalog.currentRepos()
	localFolders := svc.s.catalog.currentWorkspace().FolderWorkspaces
	nowMS := time.Now().UnixMilli()

	svc.mu.Lock()
	defer svc.mu.Unlock()

	var imported []Automation
	activeProf := store.ActiveProfileID()
	mErr := mutateAutomationsInStore(ctx, store, activeProf, true, false, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		// Reset per attempt: the store may retry this mutation.
		imported = nil
		result.Imported, result.AlreadyPresent = 0, 0
		result.Skipped = []OrcaAutomationImportSkip{}

		existingIDs := make(map[string]bool, len(autos))
		existingKeys := make(map[string]bool, len(autos))
		for _, a := range autos {
			existingIDs[a.ID] = true
			if a.CreationKey != "" {
				existingKeys[a.CreationKey] = true
			}
		}
		for _, orig := range sourceAutos {
			a := orig.Clone()
			name := firstNonempty(strings.TrimSpace(a.Name), "Automation")
			if existingIDs[a.ID] || (a.CreationKey != "" && existingKeys[a.CreationKey]) {
				result.AlreadyPresent++
				continue
			}
			if reason := unsupportedOrcaAutomationReason(a); reason != "" {
				result.Skipped = append(result.Skipped, OrcaAutomationImportSkip{Name: name, Reason: reason})
				continue
			}
			target, reason := resolveOrcaImportTarget(a, src, localRepos, localFolders)
			if reason != "" {
				result.Skipped = append(result.Skipped, OrcaAutomationImportSkip{Name: name, Reason: reason})
				continue
			}
			rebindImportedAutomation(&a, target)
			a.ExecutionTargetType = "local"
			a.ExecutionTargetID = "local"
			a.ExecutionTargetGeneration = nil
			a.SchedulerOwner = "remote_host_service"
			a.Enabled = false
			a.UpdatedAt = nowMS
			if a.ID == "" {
				a.ID = newAutomationUUID()
			}
			normalizeLoadedAutomation(&a)
			if IsRunnableAutomationSchedule(a.RRule, a.DTStart) {
				if next, nErr := NextAutomationOccurrenceAfter(a.RRule, a.DTStart, nowMS, a.Timezone); nErr == nil {
					a.NextRunAt = next
				}
			}
			existingIDs[a.ID] = true
			if a.CreationKey != "" {
				existingKeys[a.CreationKey] = true
			}
			imported = append(imported, a)
			autos = append(autos, a)
		}
		result.Imported = len(imported)
		return autos, runs, len(imported) > 0, false, nil
	})
	if mErr != nil {
		return nil, rpcError("runtime_error", mErr.Error())
	}
	for _, a := range imported {
		svc.s.emitAutomationsChanged(toChangeSelector(svc.projectItemSelector(ctx, a)), "mutation")
	}
	return result, nil
}

func unsupportedOrcaAutomationReason(a Automation) string {
	if rawJSONPresent(a.Bot) || (rawJSONPresent(a.On) && string(bytes.TrimSpace(a.On)) != "[]") || rawJSONPresent(a.Once) {
		return "Bot, event-triggered, and one-shot automations are not supported in GOrca."
	}
	if a.ExecutionTargetType != "" && a.ExecutionTargetType != "local" {
		return "It runs on a remote host; only automations on this computer can be imported."
	}
	return ""
}

func rawJSONPresent(raw []byte) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && string(t) != "null"
}

// resolveOrcaImportTarget finds the GOrca project or folder that has the same path as the Orca
// project the automation runs in. A non-empty reason means the automation cannot be imported.
func resolveOrcaImportTarget(a Automation, src *profile.OrcaAutomationSource, localRepos []orcarpc.RepoInfo, localFolders []profile.FolderWorkspace) (orcaImportTarget, string) {
	if a.WorkspaceID != nil && strings.HasPrefix(*a.WorkspaceID, "folder:") {
		return resolveOrcaFolderTarget(strings.TrimPrefix(*a.WorkspaceID, "folder:"), src, localFolders)
	}
	repoID := a.RunRepoID()
	if repoID == "" && a.WorkspaceID != nil {
		if rid, _, _, ok := workspace.SplitWorktreeID(*a.WorkspaceID); ok {
			repoID = rid
		}
	}
	if strings.HasPrefix(repoID, "folder:") {
		return resolveOrcaFolderTarget(strings.TrimPrefix(repoID, "folder:"), src, localFolders)
	}
	if repoID == "" {
		return orcaImportTarget{}, "Its project no longer exists in Orca."
	}
	for _, r := range src.Repos {
		if r.ID != repoID {
			continue
		}
		if r.ConnectionID != nil && *r.ConnectionID != "" {
			return orcaImportTarget{}, "Its project is on a remote host in Orca."
		}
		for _, lr := range localRepos {
			if lr.ConnectionID == "" && sameLocalPath(lr.Path, r.Path) {
				return orcaImportTarget{sourceID: repoID, targetID: lr.ID, path: lr.Path}, ""
			}
		}
		return orcaImportTarget{}, "Add project " + filepath.Base(r.Path) + " to GOrca first."
	}
	for _, f := range src.FolderWorkspaces {
		if f.ID == repoID {
			return resolveOrcaFolderTarget(f.ID, src, localFolders)
		}
	}
	return orcaImportTarget{}, "Its project no longer exists in Orca."
}

func resolveOrcaFolderTarget(folderID string, src *profile.OrcaAutomationSource, localFolders []profile.FolderWorkspace) (orcaImportTarget, string) {
	for _, f := range src.FolderWorkspaces {
		if f.ID != folderID {
			continue
		}
		if f.ConnectionID != nil && *f.ConnectionID != "" {
			return orcaImportTarget{}, "Its folder is on a remote host in Orca."
		}
		for _, lf := range localFolders {
			if (lf.ConnectionID == nil || *lf.ConnectionID == "") && sameLocalPath(lf.FolderPath, f.FolderPath) {
				return orcaImportTarget{sourceID: folderID, targetID: lf.ID, path: lf.FolderPath, isFolder: true}, ""
			}
		}
		return orcaImportTarget{}, "Add folder " + filepath.Base(f.FolderPath) + " to GOrca first."
	}
	return orcaImportTarget{}, "Its folder no longer exists in Orca."
}

// rebindImportedAutomation rewrites every Orca project reference to the matched GOrca project.
func rebindImportedAutomation(a *Automation, t orcaImportTarget) {
	if t.isFolder {
		ref := "folder:" + t.targetID
		a.WorkspaceID = &ref
		a.WorkspaceMode = "existing"
		if a.ProjectID == t.sourceID || a.ProjectID == "folder:"+t.sourceID {
			a.ProjectID = ref
		}
		if a.RunContext != nil {
			rc := *a.RunContext
			if rc.RepoID == t.sourceID || rc.RepoID == "folder:"+t.sourceID {
				rc.RepoID = ref
			}
			if rc.ProjectID == t.sourceID || rc.ProjectID == "folder:"+t.sourceID {
				rc.ProjectID = ref
			}
			rc.HostID = "local"
			rc.ProjectHostSetupID = ""
			rc.Path = t.path
			a.RunContext = &rc
		}
		return
	}
	a.ProjectID = t.targetID
	if a.WorkspaceID != nil && *a.WorkspaceID != "" {
		if _, wtPath, suffix, ok := workspace.SplitWorktreeID(*a.WorkspaceID); ok {
			id := t.targetID + "::" + wtPath + suffix
			a.WorkspaceID = &id
		}
	}
	if a.RunContext != nil {
		rc := *a.RunContext
		rc.RepoID = t.targetID
		rc.ProjectID = t.targetID
		rc.HostID = "local"
		rc.ProjectHostSetupID = "setup:local:" + t.targetID
		rc.Path = t.path
		a.RunContext = &rc
	}
}

func sameLocalPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}
