package daemon

import (
	"context"
	"errors"
	"io"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
)

const treeModeSymlink = 0o120000

// ErrInvalidWorkspaceTreeEntry reports a candidate tree entry outside the workspace contract.
var ErrInvalidWorkspaceTreeEntry = errors.New("invalid_workspace_tree_entry")

// WorkspaceTreeContent opens candidate entries through the retained attempt workspace and proof.
type WorkspaceTreeContent struct {
	Workspace AttemptWorkspace
	Proof     attempt.RemovalProof
}

// Open validates the entry and returns a reader clamped to the walked entry size.
func (c WorkspaceTreeContent) Open(ctx context.Context, entry l0.TreeEntry) (io.ReadCloser, error) {
	if c.Workspace == nil || !c.Proof.Valid() {
		return nil, attempt.ErrRemovalUnverified
	}
	if !validWorkspaceContentEntry(entry) {
		return nil, ErrInvalidWorkspaceTreeEntry
	}
	execWS, ok := c.Workspace.(ExecutionWorkspace)
	if !ok {
		return nil, ErrInvalidWorkspaceTreeEntry
	}
	reader, err := execWS.OpenTreeFile(ctx, c.Proof, entry)
	if err != nil {
		return nil, err
	}
	return &clampedTreeReader{reader: reader, remaining: entry.Size}, nil
}

func validWorkspaceContentEntry(entry l0.TreeEntry) bool {
	if entry.Size < 0 {
		return false
	}
	canonical, ok := l0.CanonicalWorkPath(entry.Path)
	if !ok || canonical != entry.Path {
		return false
	}
	switch entry.Kind {
	case l0.TreeEntryKindFile:
		return entry.Mode == 0o100644 || entry.Mode == 0o100755
	case l0.TreeEntryKindSymlink:
		return entry.Mode == treeModeSymlink
	default:
		return false
	}
}

type clampedTreeReader struct {
	reader    io.ReadCloser
	remaining int64
}

func (r *clampedTreeReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.reader.Read(p)
	r.remaining -= int64(n)
	return n, err
}

func (r *clampedTreeReader) Close() error { return r.reader.Close() }
