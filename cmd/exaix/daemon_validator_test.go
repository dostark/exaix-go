package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

var (
	_ daemon.ValidationTreeFactory = daemonValidationTrees{}
	_ daemon.ValidationTree        = (*daemonValidationTree)(nil)
	_ daemon.FinalizationBroker    = (*broker.Broker)(nil)
	_ daemon.EffectReceiptReader   = (*journalstore.Store)(nil)
)

func validationTestEntry(t *testing.T, path, body string) l0.TreeEntry {
	t.Helper()
	raw := []byte(body)
	oid, err := l0.BlobOID(l0.GitObjectFormatSHA1, raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return l0.TreeEntry{
		Path: path, Kind: l0.TreeEntryKindFile, Mode: 0o100644, Size: int64(len(raw)),
		GitOID: oid, SHA256: leaf.Digest(hex.EncodeToString(sum[:])),
	}
}

func writeValidationEntry(
	t *testing.T, sink interface {
		WriteEntry(context.Context, l0.TreeEntry, func(func([]byte) error) error) error
	},
	entry l0.TreeEntry, body string,
) {
	t.Helper()
	if err := sink.WriteEntry(t.Context(), entry, func(emit func([]byte) error) error {
		return emit([]byte(body))
	}); err != nil {
		t.Fatalf("WriteEntry(%s): %v", entry.Path, err)
	}
}

func TestDaemonValidationTreeAssemblesRestoresAndReleases(t *testing.T) {
	tree, err := (daemonValidationTrees{}).PrepareValidationTree(t.Context(), "validation-1")
	if err != nil {
		t.Fatalf("PrepareValidationTree: %v", err)
	}
	released := false
	defer func() {
		if !released {
			_ = tree.Release()
		}
	}()
	if tree.WorkRoot() != tree.WorkDir() || tree.DepsRoot() != tree.DepsDir() ||
		tree.WorkDir() == tree.DepsDir() {
		t.Fatalf("tree paths work=%q/%q deps=%q/%q",
			tree.WorkRoot(), tree.WorkDir(), tree.DepsRoot(), tree.DepsDir())
	}
	if info, statErr := os.Stat(tree.WorkDir()); statErr != nil || !info.IsDir() {
		t.Fatalf("work dir stat = %v, %v", info, statErr)
	}
	candidateEntry := validationTestEntry(t, "pkg/a_test.go", "candidate test")
	writeValidationEntry(t, tree.CandidateSink(), candidateEntry, "candidate test")
	writeValidationEntry(t, tree.BaseSink(), candidateEntry, "base test")
	raw, err := os.ReadFile(filepath.Join(tree.WorkDir(), "pkg", "a_test.go"))
	if err != nil || string(raw) != "base test" {
		t.Fatalf("restored base test = %q, %v; want base test", raw, err)
	}
	workDir := tree.WorkDir()
	rootDir := filepath.Dir(workDir)
	if err := tree.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	released = true
	if _, statErr := os.Stat(rootDir); !os.IsNotExist(statErr) {
		t.Fatalf("validation root remains after release: %v", statErr)
	}
	if slices.Contains([]string{tree.WorkDir(), tree.DepsDir()}, rootDir) {
		t.Fatalf("validation root equals work or deps dir: %q", rootDir)
	}
}
