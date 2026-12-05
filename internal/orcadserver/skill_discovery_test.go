package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

func TestSkillDiscoveryReturnsRendererInventory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, ".agents", "skills", "installed-test")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "SKILL.md"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &runtimeServer{}
	for _, name := range []string{"installed-test", "unknown-skill"} {
		out, rpcErr := s.dispatch(context.Background(), nil, localrpc.Request{
			Method: "skills.discover",
			Params: mustJSON(map[string][]string{"names": {name}, "sourceKinds": {"home"}}),
		})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		var result struct {
			Skills []struct {
				Name, SourceKind, DirectoryPath string
				Installed                       bool
				Providers                       []string
			}
			Sources []struct {
				SourceKind, SkippedReason string
				Exists                    bool
			}
		}
		if err := json.Unmarshal(mustJSON(out), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Sources) != 2 || !result.Sources[0].Exists || result.Sources[0].SourceKind != "home" || result.Sources[1].SkippedReason != "missing" {
			t.Fatalf("renderer cannot evaluate scan completeness: %+v", result.Sources)
		}
		if name == "unknown-skill" {
			if result.Skills == nil || len(result.Skills) != 0 {
				t.Fatalf("unmatched filter must return an empty array, got %+v", result.Skills)
			}
			continue
		}
		if len(result.Skills) != 1 {
			t.Fatalf("expected one installed skill, got %+v", result.Skills)
		}
		skill := result.Skills[0]
		if skill.Name != name || !skill.Installed || skill.SourceKind != "home" || skill.DirectoryPath != path || len(skill.Providers) != 1 || skill.Providers[0] != "agent-skills" {
			t.Fatalf("renderer cannot match installed skill: %+v", skill)
		}
	}
}

func TestBundledSkillRPCsRejectInsteadOfReturningInvalidPlans(t *testing.T) {
	s := &runtimeServer{}
	for _, method := range []string{"skills.planBundledOrca", "skills.executeBundledOrca", "skills.autoUpdateBundledOrca"} {
		_, rpcErr := s.dispatch(context.Background(), nil, localrpc.Request{Method: method})
		if rpcErr == nil || rpcErr.Code != "unsupported" {
			t.Fatalf("%s: expected unsupported, got %v", method, rpcErr)
		}
	}
}
