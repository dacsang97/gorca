package profile

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func setupBenchStore(tb testing.TB) *Store {
	tb.Helper()
	ctx := context.Background()
	srcRoot := tb.TempDir()
	candRoot := tb.TempDir()
	seed := []byte(`{"schemaVersion":1,"repos":[],"settings":{"theme":"dark"}}`)
	if err := os.WriteFile(filepath.Join(srcRoot, "orca-data.json"), seed, 0o600); err != nil {
		tb.Fatalf("write seed: %v", err)
	}
	if _, err := ImportFromOrcaSource(ctx, ImportOptions{
		SourceRoot:    srcRoot,
		CandidateRoot: candRoot,
	}); err != nil {
		tb.Fatalf("ImportFromOrcaSource: %v", err)
	}
	store, err := OpenManagedStore(ctx, candRoot)
	if err != nil {
		tb.Fatalf("OpenManagedStore: %v", err)
	}
	tb.Cleanup(func() { _ = store.Close() })
	return store
}

func TestManagedStoreConcurrentReadsAndWrites(t *testing.T) {
	ctx := context.Background()
	store := setupBenchStore(t)

	var wg sync.WaitGroup
	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				if _, err := store.ReadRawDomain(ctx, "settings"); err != nil {
					t.Errorf("ReadRawDomain: %v", err)
					return
				}
			}
		}()
	}

	for w := 0; w < 20; w++ {
		ws, err := store.MutateDomains(ctx, []string{"settings"}, func(_ map[string]json.RawMessage) (map[string]json.RawMessage, error) {
			return map[string]json.RawMessage{
				"settings": json.RawMessage(`{"theme":"dark","fontSize":14}`),
			}, nil
		})
		if err != nil {
			t.Fatalf("MutateDomains(%d): %v", w, err)
		}
		if ws.Revision <= 0 {
			t.Fatalf("expected positive revision, got %d", ws.Revision)
		}
	}
	wg.Wait()
}

func BenchmarkMutateDomainsPersistent(b *testing.B) {
	ctx := context.Background()
	store := setupBenchStore(b)
	payload := json.RawMessage(`{"activeWorktreeId":"wt-1","activeTabId":"tab-1"}`)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := store.MutateDomains(ctx, []string{"workspaceSession"}, func(_ map[string]json.RawMessage) (map[string]json.RawMessage, error) {
			return map[string]json.RawMessage{"workspaceSession": payload}, nil
		}); err != nil {
			b.Fatal(err)
		}
	}
}
