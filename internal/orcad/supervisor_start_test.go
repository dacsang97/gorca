package orcad

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
)

func TestConcurrentSupervisorStartWaitsForProfileRuntime(t *testing.T) {
	profile, bundle := t.TempDir(), t.TempDir()
	name := "gorcad"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binary := filepath.Join(bundle, name)
	manifest, err := json.Marshal(NativeOrcadManifest{
		SchemaVersion: 1,
		Target:        runtime.GOOS + "-" + runtime.GOARCH,
		Files:         map[string]string{name: copySelfBinaryForBundleTest(t, binary)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, NativeManifestFileName), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	started, ok := ProcessStartTimeMS(pid)
	if !ok {
		t.Fatal("could not read fixture process start time")
	}
	const runtimeID = "ready-while-start-is-pending"
	meta, err := json.Marshal(RuntimeMetadata{PID: pid, StartedAt: started, RuntimeID: runtimeID})
	if err != nil {
		t.Fatal(err)
	}

	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}, 1), make(chan struct{})
		finishProvisioning := sync.OnceFunc(func() { close(release) })
		defer finishProvisioning()
		provisionErr := errors.New("provision interrupted by an incumbent becoming ready")
		sup := NewSupervisor(SupervisorOptions{
			UserDataDir: profile,
			GoCompanion: binary,
			Probe:       func(context.Context, *RuntimeMetadata) error { return nil },
			ResolveHelpers: func(context.Context) (NativeOrcadBundle, error) {
				select {
				case entered <- struct{}{}:
				default:
				}
				<-release
				return NativeOrcadBundle{}, provisionErr
			},
		})
		first := make(chan error, 1)
		go func() {
			_, err := sup.Start(t.Context())
			first <- err
		}()
		synctest.Wait()
		select {
		case <-entered:
		case err := <-first:
			t.Fatalf("first Start did not reach provisioning: %v", err)
		default:
			t.Fatal("first Start did not reach provisioning")
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		canceled := make(chan error, 1)
		go func() {
			_, err := sup.Start(ctx)
			canceled <- err
		}()
		synctest.Wait()
		select {
		case <-entered:
			t.Fatal("overlapping Start started provisioning before the first attempt finished")
		default:
		}
		cancel()
		if err := <-canceled; !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting Start returned %v, want context.Canceled", err)
		}

		if err := os.WriteFile(filepath.Join(profile, ".gorca-go-orcad"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(RuntimeMetadataPath(profile), meta, 0o600); err != nil {
			t.Fatal(err)
		}
		// The first attempt still owns startup; the next caller should re-probe
		// after it releases the slot, even if that attempt failed.
		attached := make(chan struct{})
		go func() {
			defer close(attached)
			info, err := sup.Start(t.Context())
			if err != nil || info == nil || info.Metadata.RuntimeID != runtimeID {
				t.Errorf("reattach to newly ready runtime: got %+v, %v", info, err)
			}
		}()
		finishProvisioning()
		if err := <-first; !errors.Is(err, provisionErr) {
			t.Fatalf("first Start returned %v, want provisioning error", err)
		}
		<-attached
	})
}
