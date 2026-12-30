package gitport

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

// ErrBaseRefInvalid reports a malformed, oversized or option-like base ref.
var ErrBaseRefInvalid = errors.New("base_ref_invalid")

var (
	errGitOperation = errors.New("git_operation_failed")
	errInvalidPort  = errors.New("invalid_git_port")
)

const gitRefAbsentExitCode = 1

type gitRunner interface {
	Run(context.Context, oci.ProcessRequest) (oci.RawProcessOutput, error)
	RunStream(context.Context, oci.StreamRequest) (oci.RawProcessOutput, error)
}

// Port runs hardened read-only Git plumbing for one repository directory.
type Port struct {
	gitDir string
	runner gitRunner
}

// NewPort creates a port for the absolute repository Git directory and runner.
// The Git directory must be a real directory and not a symlink or other file.
func NewPort(gitDir string, runner *oci.ProcessRunner) (*Port, error) {
	if runner == nil || !validGitDir(gitDir) || !realGitDir(gitDir) {
		return nil, errInvalidPort
	}
	return &Port{gitDir: gitDir, runner: runner}, nil
}

func validGitDir(gitDir string) bool {
	return gitDir != "" && filepath.IsAbs(gitDir) && filepath.Clean(gitDir) == gitDir &&
		!strings.ContainsAny(gitDir, "\x00\r\n")
}

func realGitDir(gitDir string) bool {
	info, err := os.Lstat(gitDir)
	if err != nil {
		return false
	}
	return info.Mode().IsDir() && info.Mode()&os.ModeSymlink == 0
}

func errorsIsContext(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// ObjectFormat reads and validates the repository object format.
func (p *Port) ObjectFormat(ctx context.Context) (l0.GitObjectFormat, error) {
	if err := p.CheckConfig(ctx); err != nil {
		return "", err
	}
	raw, err := p.run(ctx, showObjectFormatArgs(p.gitDir))
	if err != nil {
		return "", err
	}
	if raw.ExitCode != 0 {
		return "", errGitOperation
	}
	switch format := l0.GitObjectFormat(strings.TrimSpace(raw.Stdout)); format {
	case l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256:
		return format, nil
	default:
		return "", errGitOperation
	}
}

// ListTree returns the recursive tree entries of commit in Git order.
func (p *Port) ListTree(ctx context.Context, commit l0.GitOID) ([]l0.GitTreeEntry, error) {
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return nil, err
	}
	if commitErr := validateCommitOID(format, commit); commitErr != nil {
		return nil, commitErr
	}
	parser := &treeStreamParser{format: format}
	streamReq := oci.StreamRequest{
		ProcessRequest: p.runArgs(listTreeArgs(p.gitDir, commit), maxTreeOutputBytes),
		OnStdout:       parser.consume,
	}
	raw, err := p.runner.RunStream(ctx, streamReq)
	if err != nil {
		if errorsIsContext(err) {
			return nil, err
		}
		return nil, errGitOperation
	}
	if raw.ExitCode != 0 {
		return nil, errGitOperation
	}
	return parser.finish()
}

func validateCommitOID(format l0.GitObjectFormat, commit l0.GitOID) error {
	if _, err := l0.ParseGitOID(format, string(commit)); err != nil {
		return errGitOperation
	}
	return nil
}

type treeStreamParser struct {
	format     l0.GitObjectFormat
	pending    []byte
	entries    []l0.GitTreeEntry
	totalBytes int64
}

func (p *treeStreamParser) consume(chunk []byte) error {
	p.totalBytes += int64(len(chunk))
	if p.totalBytes > maxTreeOutputBytes {
		return errGitOperation
	}
	for len(chunk) > 0 {
		end := bytes.IndexByte(chunk, 0)
		if end < 0 {
			if len(p.pending)+len(chunk) > maxTreeRecordBytes {
				return errGitOperation
			}
			p.pending = append(p.pending, chunk...)
			return nil
		}
		if len(p.pending)+end > maxTreeRecordBytes {
			return errGitOperation
		}
		record := make([]byte, 0, len(p.pending)+end)
		record = append(record, p.pending...)
		record = append(record, chunk[:end]...)
		p.pending = p.pending[:0]
		entry, err := parseTreeEntry(string(record), p.format)
		if err != nil {
			return err
		}
		if len(p.entries) >= maxTreeEntries {
			return errGitOperation
		}
		p.entries = append(p.entries, entry)
		chunk = chunk[end+1:]
	}
	return nil
}

func (p *treeStreamParser) finish() ([]l0.GitTreeEntry, error) {
	if len(p.pending) != 0 {
		return nil, errGitOperation
	}
	return p.entries, nil
}

func parseTreeEntry(record string, format l0.GitObjectFormat) (l0.GitTreeEntry, error) {
	meta, path, ok := strings.Cut(record, "\t")
	if !ok {
		return l0.GitTreeEntry{}, errGitOperation
	}
	fields := strings.Fields(meta)
	if len(fields) != gitTreeRecordFields {
		return l0.GitTreeEntry{}, errGitOperation
	}
	mode, err := strconv.ParseUint(fields[0], 8, 32)
	if err != nil {
		return l0.GitTreeEntry{}, errGitOperation
	}
	oid, err := l0.ParseGitOID(format, fields[2])
	if err != nil {
		return l0.GitTreeEntry{}, errGitOperation
	}
	kind, ok := treeEntryKind(fields[1], uint32(mode))
	if !ok {
		kind = l0.TreeEntryKind(fields[1])
	}
	return l0.GitTreeEntry{Path: path, Mode: uint32(mode), Kind: kind, GitOID: oid}, nil
}

func treeEntryKind(kind string, mode uint32) (l0.TreeEntryKind, bool) {
	switch {
	case kind == gitTreeKind && mode == gitModeDir:
		return l0.TreeEntryKindDir, true
	case kind == gitBlobKind && (mode == gitModeFile || mode == gitModeExecutable):
		return l0.TreeEntryKindFile, true
	case kind == gitBlobKind && mode == gitModeSymlink:
		return l0.TreeEntryKindSymlink, true
	default:
		return "", false
	}
}

// ResolveBase resolves baseRef to a commit in the repository object format.
func (p *Port) ResolveBase(ctx context.Context, baseRef string) (
	l0.GitObjectFormat, l0.GitOID, error,
) {
	if validateBaseRef(baseRef) != nil {
		return "", "", ErrBaseRefInvalid
	}
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return "", "", err
	}
	raw, err := p.run(ctx, resolveCommitArgs(p.gitDir, baseRef))
	if err != nil {
		return "", "", err
	}
	if raw.ExitCode != 0 {
		return "", "", errGitOperation
	}
	commit, err := parseNonZeroOID(format, strings.TrimSpace(raw.Stdout))
	if err != nil {
		return "", "", err
	}
	return format, commit, nil
}

func parseNonZeroOID(format l0.GitObjectFormat, raw string) (l0.GitOID, error) {
	oid, err := l0.ParseGitOID(format, raw)
	if err != nil || oid == l0.ZeroGitOID(format) {
		return "", errGitOperation
	}
	return oid, nil
}

func validateBaseRef(raw string) error {
	if raw == "" || len(raw) > MaxBaseRefBytes || strings.HasPrefix(raw, "-") ||
		strings.Contains(raw, "..") || strings.Contains(raw, "\\") || !utf8.ValidString(raw) {
		return ErrBaseRefInvalid
	}
	for _, r := range raw {
		if r <= ' ' || unicode.In(r, unicode.Cc, unicode.Cf) || r == '\u2028' || r == '\u2029' ||
			strings.ContainsRune("^~{}:?*[]", r) {
			return ErrBaseRefInvalid
		}
	}
	return nil
}

// ReadRef returns the OID of ref name, with found false when the ref is absent.
func (p *Port) ReadRef(ctx context.Context, name string) (l0.GitOID, bool, error) {
	if validateBaseRef(name) != nil {
		return "", false, ErrBaseRefInvalid
	}
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return "", false, err
	}
	raw, err := p.run(ctx, resolveRefArgs(p.gitDir, name))
	if err != nil {
		return "", false, err
	}
	if raw.ExitCode == gitRefAbsentExitCode && raw.Stdout == "" {
		return "", false, nil
	}
	if raw.ExitCode != 0 {
		return "", false, errGitOperation
	}
	oid, err := parseNonZeroOID(format, strings.TrimSpace(raw.Stdout))
	if err != nil {
		return "", false, err
	}
	return oid, true, nil
}

// IsAncestor reports whether ancestor is an ancestor of descendant in the repository commit graph.
func (p *Port) IsAncestor(ctx context.Context, ancestor, descendant l0.GitOID) (bool, error) {
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return false, err
	}
	if ancestorErr := validateCommitOID(format, ancestor); ancestorErr != nil {
		return false, ancestorErr
	}
	if descendantErr := validateCommitOID(format, descendant); descendantErr != nil {
		return false, descendantErr
	}
	if ancestor == l0.ZeroGitOID(format) || descendant == l0.ZeroGitOID(format) {
		return false, errGitOperation
	}
	raw, err := p.run(ctx, isAncestorArgs(p.gitDir, ancestor, descendant))
	if err != nil {
		return false, err
	}
	switch raw.ExitCode {
	case 0:
		return true, nil
	case gitRefAbsentExitCode:
		return false, nil
	default:
		return false, errGitOperation
	}
}

// TreeOIDOfCommit returns the tree OID of commit.
func (p *Port) TreeOIDOfCommit(ctx context.Context, commit l0.GitOID) (l0.GitOID, error) {
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return "", err
	}
	if commitErr := validateCommitOID(format, commit); commitErr != nil {
		return "", commitErr
	}
	raw, err := p.run(ctx, resolveTreeArgs(p.gitDir, commit))
	if err != nil {
		return "", err
	}
	if raw.ExitCode != 0 {
		return "", errGitOperation
	}
	treeOID, err := parseNonZeroOID(format, strings.TrimSpace(raw.Stdout))
	if err != nil {
		return "", err
	}
	return treeOID, nil
}
