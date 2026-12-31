package broker

import (
	"context"
	"errors"
	"io"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

// RecordExportRefused is the warning log record of a refused base export.
const RecordExportRefused = "portal.git.export_refused"

// PortalRef names one opaque active portal generation and repository binding.
type PortalRef struct {
	Alias        string
	Generation   uint64
	RepositoryID leaf.ResourceID
}

// PortalGitResolver returns the Git port bound to an active portal reference.
type PortalGitResolver interface {
	Git(ref PortalRef) (PortalGit, error)
}

// PortalGit is the read-only Git plumbing contract over one repository.
//
//nolint:interfacebloat // PortalGit groups the portal Git plumbing operations.
type PortalGit interface {
	ObjectFormat(ctx context.Context, ref PortalRef) (l0.GitObjectFormat, error)
	CheckConfig(ctx context.Context, ref PortalRef) error
	ResolveBase(ctx context.Context, ref PortalRef, baseRef string) (l0.GitObjectFormat, l0.GitOID, error)
	ListTree(ctx context.Context, ref PortalRef, commit l0.GitOID) ([]l0.GitTreeEntry, error)
	// ReadBlobs visits the blobs of oids in request order through one Git process.
	ReadBlobs(ctx context.Context, ref PortalRef, oids []l0.GitOID, visit BlobVisitor) error
	ReadRef(ctx context.Context, ref PortalRef, name string) (l0.GitOID, bool, error)
	TreeOIDOfCommit(ctx context.Context, ref PortalRef, commit l0.GitOID) (l0.GitOID, error)
	IsAncestor(ctx context.Context, ref PortalRef, ancestor, descendant l0.GitOID) (bool, error)
	// DiffSummary returns bounded repository-relative path names and line counts between two commits.
	DiffSummary(ctx context.Context, ref PortalRef, baseA, baseB l0.GitOID) ([]l0.DriftNoticeEntry, error)
	HashBlob(ctx context.Context, ref PortalRef, size int64, r io.Reader) (l0.GitOID, error)
	WriteTree(ctx context.Context, ref PortalRef, entries []l0.GitTreeEntry) (l0.GitOID, error)
	CommitTree(ctx context.Context, ref PortalRef, req GitCommitInput) (l0.GitOID, error)
	UpdateRef(ctx context.Context, ref PortalRef, name string, newOID, oldOID l0.GitOID) error
}

// TreeContent opens one candidate tree entry for blob hashing.
type TreeContent interface {
	Open(ctx context.Context, entry l0.TreeEntry) (io.ReadCloser, error)
}

// BaseTreeSink receives every exported tree entry and its streamed bytes.
type BaseTreeSink interface {
	WriteEntry(ctx context.Context, entry l0.TreeEntry, content func(func([]byte) error) error) error
}

// BlobVisitor receives the size of the blob at index of the request and must read its content once.
// The content function verifies the blob object ID after the last chunk and returns an error on a mismatch.
type BlobVisitor func(index int, size int64, content func(func([]byte) error) error) error

// Export refusal reasons.
var (
	// ErrUnsupportedTreeEntry reports an entry outside the exported tree contract.
	ErrUnsupportedTreeEntry = errors.New("unsupported_tree_entry")
	// ErrTreeEntryLimit reports too many entries or over-cap .gitignore content.
	ErrTreeEntryLimit = errors.New("tree_entry_limit")
	// ErrTreeBytesExceeded reports total tree bytes over the cap.
	ErrTreeBytesExceeded = errors.New("tree_bytes_exceeded")
	// ErrExportFailed reports a Git, sink or malformed tree export failure.
	ErrExportFailed = errors.New("export_failed")
	// ErrPortalGitNotActive reports a portal reference without an active generation binding.
	ErrPortalGitNotActive = errors.New("portal_git_not_active")
)
