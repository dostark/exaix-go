package harness_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform"
	platformharness "github.com/dostark/exaix-go/internal/platform/harness"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestSnapshotWorktreeGitlessDiffAndScope(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, "src"), 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "src", "keep.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatalf("write keep.txt: %v", err)
	}

	root, err := os.OpenRoot(workDir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	base, err := platform.WalkWorkTree(t.Context(), root, l0.GitObjectFormatSHA1)
	_ = root.Close()
	if err != nil {
		t.Fatalf("WalkWorkTree base: %v", err)
	}

	// Simulate partial harness edits in a .git-less worktree.
	if writeErr := os.WriteFile(filepath.Join(workDir, "src", "keep.txt"), []byte("v2\n"), 0o600); writeErr != nil {
		t.Fatalf("modify keep.txt: %v", writeErr)
	}
	if writeErr := os.WriteFile(filepath.Join(workDir, "src", "added.txt"), []byte("new\n"), 0o600); writeErr != nil {
		t.Fatalf("write added.txt: %v", writeErr)
	}

	stepPlan := schemas.PlanStep{
		Step:        1,
		Title:       "Edit allowed files",
		Description: "Modify keep.txt and create added.txt",
		Actions: schemas.Set([]schemas.PlanAction{
			{
				Tool: "write_file",
				Params: map[string]schemas.Value{
					"path":    {Kind: schemas.KindString, Text: "src/keep.txt"},
					"content": {Kind: schemas.KindString, Text: "v2\n"},
				},
			},
			{
				Tool: "write_file",
				Params: map[string]schemas.Value{
					"path":    {Kind: schemas.KindString, Text: "src/added.txt"},
					"content": {Kind: schemas.KindString, Text: "new\n"},
				},
			},
		}),
	}

	snap, err := platformharness.SnapshotWorktree(t.Context(), platformharness.SnapshotRequest{
		WorkDir:      workDir,
		ObjectFormat: l0.GitObjectFormatSHA1,
		BaseManifest: base,
		StepPlan:     stepPlan,
	})
	if err != nil {
		t.Fatalf("SnapshotWorktree: %v", err)
	}
	if len(snap.ScopeDecision.Outside) != 0 {
		t.Fatalf("Outside = %+v, want empty", snap.ScopeDecision.Outside)
	}
	wantDirty := []string{"src/added.txt", "src/keep.txt"}
	if !slices.Equal(snap.Snapshot.DirtyFiles, wantDirty) {
		t.Fatalf("DirtyFiles = %v, want %v", snap.Snapshot.DirtyFiles, wantDirty)
	}
	if !strings.Contains(snap.Snapshot.DiffStat, "2 files changed") {
		t.Fatalf("DiffStat = %q, want 2 files changed", snap.Snapshot.DiffStat)
	}

	// Adding an out-of-scope file must be detected via Lstat + l0.CheckStepScope without git in /work.
	if writeErr := os.WriteFile(filepath.Join(workDir, "outside.txt"), []byte("nope\n"), 0o600); writeErr != nil {
		t.Fatalf("write outside.txt: %v", writeErr)
	}
	outSnap, err := platformharness.SnapshotWorktree(t.Context(), platformharness.SnapshotRequest{
		WorkDir:      workDir,
		ObjectFormat: l0.GitObjectFormatSHA1,
		BaseManifest: base,
		StepPlan:     stepPlan,
	})
	if err != nil {
		t.Fatalf("SnapshotWorktree out-of-scope: %v", err)
	}
	if len(outSnap.ScopeDecision.Outside) != 1 || outSnap.ScopeDecision.Outside[0].Path != "outside.txt" {
		t.Fatalf("Outside = %+v, want [outside.txt]", outSnap.ScopeDecision.Outside)
	}
}
