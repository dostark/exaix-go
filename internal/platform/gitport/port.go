package gitport

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

// ErrBaseRefInvalid reports a malformed, oversized or option-like base ref.
var ErrBaseRefInvalid = errors.New("base_ref_invalid")

var (
	errGitOperation = errors.New("git_operation_failed")
	errInvalidPort  = errors.New("invalid_git_port")
)

type gitRunner interface {
	Run(context.Context, l1.ProcessRequest) (l1.RawProcessOutput, error)
	RunStream(context.Context, hostexec.StreamRequest) (l1.RawProcessOutput, error)
}

// Port runs hardened read-only Git plumbing for one repository directory.
type Port struct {
	gitDir string
	runner gitRunner
}

// NewPort creates a port for the absolute repository Git directory and runner.
func NewPort(gitDir string, runner *hostexec.Runner) (*Port, error) {
	if runner == nil || !validGitDir(gitDir) {
		return nil, errInvalidPort
	}
	return &Port{gitDir: gitDir, runner: runner}, nil
}

func validGitDir(gitDir string) bool {
	return gitDir != "" && filepath.IsAbs(gitDir) && filepath.Clean(gitDir) == gitDir &&
		!strings.ContainsAny(gitDir, "\x00\r\n")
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
	raw, err := p.run(ctx, listTreeArgs(p.gitDir, commit))
	if err != nil {
		return nil, err
	}
	if raw.ExitCode != 0 {
		return nil, errGitOperation
	}
	return parseTreeEntries(raw.Stdout, format)
}

func validateCommitOID(format l0.GitObjectFormat, commit l0.GitOID) error {
	if _, err := l0.ParseGitOID(format, string(commit)); err != nil {
		return errGitOperation
	}
	return nil
}

func parseTreeEntries(output string, format l0.GitObjectFormat) ([]l0.GitTreeEntry, error) {
	if output == "" {
		return nil, nil
	}
	if !strings.HasSuffix(output, "\x00") {
		return nil, errGitOperation
	}
	records := strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")
	entries := make([]l0.GitTreeEntry, 0, len(records))
	for _, record := range records {
		entry, err := parseTreeEntry(record, format)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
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
	if raw.ExitCode != 0 {
		return "", false, nil
	}
	oid, err := parseNonZeroOID(format, strings.TrimSpace(raw.Stdout))
	if err != nil {
		return "", false, err
	}
	return oid, true, nil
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
