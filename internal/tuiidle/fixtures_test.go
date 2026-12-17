package tuiidle

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	orcaFixtureRevision  = "37c811a2175df2c19589a8086fbd7bb2012c929b"
	orcaFixtureDirectory = "src/main/runtime/__fixtures__"
)

// TestOrcaFixtureParity evaluates original Orca captures in both V8 and the
// embedded pure-Go runtime. ORCA_REF_DIR supplies Git objects and installed
// xterm dependencies; the checked-out files need not be at the pinned revision.
func TestOrcaFixtureParity(t *testing.T) {
	ref := os.Getenv("ORCA_REF_DIR")
	if ref == "" {
		t.Skip("set ORCA_REF_DIR to the Orca checkout with installed Node dependencies")
	}
	ref, err := filepath.Abs(ref)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixtures := extractOrcaFixtures(t, ctx, ref)
	cmd := exec.CommandContext(ctx, "node", filepath.Join("..", "..", "scripts", "tuiidle-fixture-oracle.cjs"), ref, fixtures)
	cmd.Stdin = strings.NewReader(upstream)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		t.Fatalf("replay upstream fixtures: %v\n%s", err, stderr.String())
	}
	var corpus struct {
		Captures               int
		ANSI                   int
		MetadataWithoutCapture int
		Cases                  []struct {
			Name       string
			Input      Input
			Inspection Inspection
			Verdict    Verdict
			Now        int64
		}
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatalf("decode Node fixture oracle: %v", err)
	}
	if corpus.Captures < 76 || len(corpus.Cases) <= 4*corpus.Captures {
		t.Fatalf("incomplete pinned corpus: %d recordings, %d final and timed observations", corpus.Captures, len(corpus.Cases))
	}
	t.Logf("%d captures (%d .ansi), %d metadata-only records, %d observations",
		corpus.Captures, corpus.ANSI, corpus.MetadataWithoutCapture, len(corpus.Cases))
	kinds := map[string]bool{}
	for _, fixture := range corpus.Cases {
		kinds[fixture.Verdict.Kind] = true
		t.Run(fixture.Name, func(t *testing.T) {
			inspected, err := Inspect(fixture.Input)
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if !reflect.DeepEqual(inspected, fixture.Inspection) {
				got, _ := json.Marshal(inspected)
				want, _ := json.Marshal(fixture.Inspection)
				t.Errorf("Inspect: Go %s; Node %s", got, want)
			}
			before := time.Now().UnixMilli()
			verdict, err := Evaluate(fixture.Input)
			after := time.Now().UnixMilli()
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			want := fixture.Verdict
			if want.RecheckAt != 0 && verdict.RecheckAt != 0 {
				// The evaluators run in different processes with different wall-clock
				// timestamps. Compare the scheduled delay relative to the call.
				delay := want.RecheckAt - fixture.Now
				if verdict.RecheckAt < before+delay-2 || verdict.RecheckAt > after+delay+2 {
					t.Errorf("Evaluate: Node scheduled a %dms recheck; Go scheduled at %d (call %d..%d)", delay, verdict.RecheckAt, before, after)
				}
				verdict.RecheckAt = want.RecheckAt
			}
			if verdict != want {
				t.Errorf("Evaluate: Go %+v; Node %+v", verdict, want)
			}
		})
	}
	for _, kind := range []string{"blocked", "pending", "ready-strong", "ready-weak"} {
		if !kinds[kind] {
			t.Errorf("fixture replay did not exercise %s", kind)
		}
	}
}

func extractOrcaFixtures(t *testing.T, ctx context.Context, ref string) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.CommandContext(ctx, "git", "-c", "gc.auto=0", "-C", ref, "archive", "--format=tar", orcaFixtureRevision, orcaFixtureDirectory)
	data, err := cmd.Output()
	if err != nil {
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			t.Fatalf("archive pinned fixtures: %v\n%s", err, failure.Stderr)
		}
		t.Fatalf("archive pinned fixtures: %v", err)
	}
	reader := tar.NewReader(bytes.NewReader(data))
	for {
		entry, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return dir
		}
		if err != nil {
			t.Fatalf("read fixture archive: %v", err)
		}
		name, ok := strings.CutPrefix(entry.Name, orcaFixtureDirectory+"/")
		if !ok || entry.Typeflag != tar.TypeReg {
			continue
		}
		name = filepath.FromSlash(name)
		if !filepath.IsLocal(name) {
			t.Fatalf("invalid fixture path %q", entry.Name)
		}
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(f, reader)
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
	}
}
