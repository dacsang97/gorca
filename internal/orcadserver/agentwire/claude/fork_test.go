package claude

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

func TestForkArgsCopyTheTranscriptThroughTheEntry(t *testing.T) {
	fork := &agentwire.Fork{SessionID: "src-1", ThroughMessageID: "entry-9"}
	want := []string{"--resume", "src-1", "--fork-session", "--resume-session-at", "entry-9"}
	if got := ForkArgs(agentwire.Options{Fork: fork}); !slices.Equal(got, want) {
		t.Fatalf("fork args %v", got)
	}
	args := New().Launch(agentwire.Options{Fork: fork}).Args
	if i := slices.Index(args, "--fork-session"); i < 0 || args[i-1] != "src-1" || args[i+2] != "entry-9" {
		t.Fatalf("launch %v", args)
	}
	// The chat's own conversation, or a fork without its entry, copies nothing.
	if got := ForkArgs(agentwire.Options{Fork: fork, ResumeID: "own"}); got != nil {
		t.Fatalf("resume with fork %v", got)
	}
	if got := ForkArgs(agentwire.Options{Fork: &agentwire.Fork{SessionID: "src-1"}}); got != nil {
		t.Fatalf("fork without entry %v", got)
	}
}
