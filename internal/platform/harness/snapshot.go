package harness

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	harnesspkg "github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/gitport"
	"github.com/dostark/exaix-go/internal/schemas"
)

// CheckpointGitOptions configures an optional gitport --git-dir checkpoint commit
// against the trusted portal .git directory (never running git inside /work).
type CheckpointGitOptions struct {
	Port        *gitport.Port
	ParentOID   l0.GitOID
	CommitDate  time.Time
	RunID       leaf.RunID
	RequestID   leaf.RequestID
	PlanDigest  leaf.Digest
	Step        int
	HandoverSeq int
}

// SnapshotRequest configures a .git-less worktree snapshot via os.Root + Lstat and l0.DiffTrees.
type SnapshotRequest struct {
	WorkDir       string
	ObjectFormat  l0.GitObjectFormat
	BaseManifest  l0.TreeManifest
	StepPlan      schemas.PlanStep
	IgnoreCheck   l0.IgnoreCheck
	GitCheckpoint *CheckpointGitOptions
}

// WorktreeSnapshot holds the candidate tree, diff changes, scope decision, and HandoverWorkspaceSnapshot.
type WorktreeSnapshot struct {
	Candidate     l0.TreeManifest
	Changes       []l0.TreeChange
	ScopeDecision l0.ScopeDecision
	Snapshot      schemas.HandoverWorkspaceSnapshot
}

// SnapshotWorktree walks workDir through os.Root + Lstat (never invoking git inside /work),
// computes l0.DiffTrees and l0.CheckStepScope, and optionally records a gitport --git-dir checkpoint.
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

	var checkpointSHA string
	if req.GitCheckpoint != nil && req.GitCheckpoint.Port != nil {
		filtered := l0.WithoutIgnored(candidate, decision.IgnoredDropped)
		sha, cpErr := writeGitCheckpoint(ctx, req.WorkDir, filtered, req.GitCheckpoint)
		if cpErr != nil {
			return WorktreeSnapshot{}, cpErr
		}
		checkpointSHA = string(sha)
	}

	return WorktreeSnapshot{
		Candidate:     candidate,
		Changes:       kept,
		ScopeDecision: decision,
		Snapshot:      harnesspkg.WorkspaceSnapshotFromChanges(kept, checkpointSHA),
	}, nil
}

func writeGitCheckpoint(
	ctx context.Context, workDir string, manifest l0.TreeManifest, opts *CheckpointGitOptions,
) (l0.GitOID, error) {
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return "", fmt.Errorf("open worktree root for checkpoint: %w", err)
	}
	defer func() { _ = root.Close() }()

	entries := make([]l0.GitTreeEntry, 0, len(manifest.Entries))
	for _, entry := range manifest.Entries {
		if entry.Kind == l0.TreeEntryKindDir {
			continue
		}
		oid, hashErr := hashCheckpointEntry(ctx, root, opts.Port, entry)
		if hashErr != nil {
			return "", hashErr
		}
		entries = append(entries, l0.GitTreeEntry{
			Path:   entry.Path,
			Kind:   entry.Kind,
			Mode:   entry.Mode,
			GitOID: oid,
		})
	}
	treeOID, err := opts.Port.WriteTree(ctx, entries)
	if err != nil {
		return "", fmt.Errorf("checkpoint write tree: %w", err)
	}
	msg := fmt.Sprintf(
		"handover checkpoint step %d v%d\n\n"+
			"Exaix-Run: %s\nExaix-Request: %s\nExaix-Plan: %s\n"+
			"Assisted-by: Exaix <exaix@localhost>\n",
		opts.Step, opts.HandoverSeq, opts.RunID, opts.RequestID, opts.PlanDigest,
	)
	commitDate := opts.CommitDate.UTC().Format(time.RFC3339)
	commitOID, err := opts.Port.CommitTree(ctx, broker.GitCommitInput{
		TreeOID:        treeOID,
		Parent:         opts.ParentOID,
		Message:        msg,
		AuthorName:     "Exaix",
		AuthorEmail:    "exaix@localhost",
		CommitterName:  "Exaix",
		CommitterEmail: "exaix@localhost",
		AuthorDate:     commitDate,
		CommitterDate:  commitDate,
	})
	if err != nil {
		return "", fmt.Errorf("checkpoint commit tree: %w", err)
	}
	return commitOID, nil
}

func hashCheckpointEntry(
	ctx context.Context, root *os.Root, port *gitport.Port, entry l0.TreeEntry,
) (l0.GitOID, error) {
	if entry.Kind == l0.TreeEntryKindSymlink {
		return port.HashBlob(ctx, int64(len(entry.Target)), strings.NewReader(entry.Target))
	}
	f, err := root.Open(entry.Path)
	if err != nil {
		return "", fmt.Errorf("open checkpoint entry %q: %w", entry.Path, err)
	}
	defer func() { _ = f.Close() }()
	return port.HashBlob(ctx, entry.Size, f)
}
