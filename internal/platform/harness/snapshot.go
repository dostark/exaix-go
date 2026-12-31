package harness

import (
	"context"
	"fmt"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	harnesspkg "github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/schemas"
)

// SnapshotRequest configures a .git-less worktree snapshot via os.Root + Lstat and l0.DiffTrees.
type SnapshotRequest struct {
	WorkDir      string
	ObjectFormat l0.GitObjectFormat
	BaseManifest l0.TreeManifest
	StepPlan     schemas.PlanStep
	IgnoreCheck  l0.IgnoreCheck
}

// WorktreeSnapshot holds the candidate tree, diff changes, scope decision, and HandoverWorkspaceSnapshot.
type WorktreeSnapshot struct {
	Candidate     l0.TreeManifest
	Changes       []l0.TreeChange
	ScopeDecision l0.ScopeDecision
	Snapshot      schemas.HandoverWorkspaceSnapshot
}

// SnapshotWorktree walks workDir through os.Root + Lstat (never invoking git inside /work)
// and computes l0.DiffTrees and l0.CheckStepScope.
func SnapshotWorktree(ctx context.Context, req SnapshotRequest) (WorktreeSnapshot, error) {
	if strings.TrimSpace(req.WorkDir) == "" {
		return WorktreeSnapshot{}, fmt.Errorf("%w: work_dir is required", ErrInvalidDriverRequest)
	}
	format := req.ObjectFormat
	if format == "" {
		format = l0.GitObjectFormatSHA1
	}

	candidate, err := walkWorkDir(ctx, req.WorkDir, format)
	if err != nil {
		return WorktreeSnapshot{}, fmt.Errorf("walk candidate worktree: %w", err)
	}
	changes, err := l0.DiffTrees(req.BaseManifest, candidate)
	if err != nil {
		return WorktreeSnapshot{}, fmt.Errorf("diff worktree: %w", err)
	}
	ignoreCheck := req.IgnoreCheck
	if ignoreCheck == nil {
		ignoreCheck = func(_ context.Context, _ []l0.TreeEntry, _ []l0.IgnoreQuery) (map[string]struct{}, error) {
			return map[string]struct{}{}, nil
		}
	}
	kept, dropped, err := l0.FilterIgnoredNew(ctx, req.BaseManifest, candidate, changes, ignoreCheck)
	if err != nil {
		return WorktreeSnapshot{}, fmt.Errorf("filter ignored worktree changes: %w", err)
	}
	scope, err := l0.StepScopeOf(req.StepPlan)
	if err != nil {
		return WorktreeSnapshot{}, fmt.Errorf("step scope: %w", err)
	}
	decision := l0.CheckStepScope(scope, kept).WithIgnored(scope, dropped)

	return WorktreeSnapshot{
		Candidate:     candidate,
		Changes:       kept,
		ScopeDecision: decision,
		Snapshot:      harnesspkg.WorkspaceSnapshotFromChanges(kept, ""),
	}, nil
}
