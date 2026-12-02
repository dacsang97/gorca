package gitpane

import (
	"fmt"
	"sync/atomic"
	"time"
)

// ReviewComment matches Orca's exact DiffCommentSchema in
// ref/orca/src/shared/file-review/diff-comment-schema.ts:25-44 so comments saved
// via worktree.set are 100% interoperable with agents, orca-cli, and Orca Mobile App.
type ReviewComment struct {
	ID         string `json:"id"`
	WorktreeID string `json:"worktreeId"`
	FilePath   string `json:"filePath"`
	Source     string `json:"source,omitempty"` // "diff" | "markdown"
	LineNumber int    `json:"lineNumber"`       // 1-based (0 = whole-file note)
	Body       string `json:"body"`
	CreatedAt  int64  `json:"createdAt"`
	Scope      string `json:"scope,omitempty"` // "unstaged" | "staged" | "branch"
	Side       string `json:"side"`            // "modified"
}

var commentSeq atomic.Uint64

func NewReviewComment(worktreeID, filePath, scope string, zeroBasedLine int, body string) ReviewComment {
	if scope == "" {
		scope = "unstaged"
	}
	return ReviewComment{
		ID:         fmt.Sprintf("gorca-c-%d-%d", time.Now().UnixMilli(), commentSeq.Add(1)),
		WorktreeID: worktreeID,
		FilePath:   filePath,
		Source:     "diff",
		LineNumber: zeroBasedLine + 1,
		Body:       body,
		CreatedAt:  time.Now().UnixMilli(),
		Scope:      scope,
		Side:       "modified",
	}
}

func CommentsForFile(all []ReviewComment, filePath string) []ReviewComment {
	var out []ReviewComment
	for _, c := range all {
		if c.FilePath == filePath {
			out = append(out, c)
		}
	}
	return out
}
