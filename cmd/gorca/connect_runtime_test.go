package main

import (
	"context"
	"errors"
	"testing"

	"github.com/dacsang97/gorca/internal/orcad"
)

func TestLocalStartupWaitsForIncumbentAcrossProbeTimeout(t *testing.T) {
	want := &orcad.RuntimeInfo{Metadata: &orcad.RuntimeMetadata{RuntimeID: "incumbent"}}
	calls := 0
	got, err := startLocalRuntime(t.Context(), func(context.Context) (*orcad.RuntimeInfo, error) {
		calls++
		if calls == 1 {
			return nil, errors.Join(orcad.ErrInstanceLockHeld, context.DeadlineExceeded)
		}
		return want, nil
	})
	if err != nil || got != want || calls != 2 {
		t.Fatalf("local startup did not recover after incumbent became ready: got=%v err=%v attempts=%d", got, err, calls)
	}
}

func TestLocalStartupDoesNotRetryConfigurationExit(t *testing.T) {
	want := &orcad.ConfigurationError{ExitCode: 78, Stderr: "invalid bind address"}
	calls := 0
	_, err := startLocalRuntime(t.Context(), func(context.Context) (*orcad.RuntimeInfo, error) {
		calls++
		return nil, want
	})
	if !errors.Is(err, want) || calls != 1 {
		t.Fatalf("configuration failure was hidden or retried: err=%v attempts=%d", err, calls)
	}
}

func TestLocalStartupCancellationStopsWaitingForIncumbent(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	_, err := startLocalRuntime(ctx, func(context.Context) (*orcad.RuntimeInfo, error) {
		calls++
		cancel()
		return nil, errors.Join(orcad.ErrInstanceLockHeld, context.Canceled)
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("canceled startup kept retrying incumbent: err=%v attempts=%d", err, calls)
	}
}
