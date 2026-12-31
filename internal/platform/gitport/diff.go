package gitport

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

// ErrDiffSummaryInvalid reports a diff summary over a bound or outside the names-and-counts form.
var ErrDiffSummaryInvalid = errors.New("diff_summary_invalid")

const (
	maxDiffSummaryOutputBytes = 64 << 10
	maxDiffRecordBytes        = maxDiffSummaryOutputBytes
	maxDiffLineCount          = 1 << 30
	diffBinaryCountText       = "-"
	diffRecordFields          = 3
)

// DiffSummary returns the bounded repository-relative path names and line counts between two commits.
// It reads only numstat names and counts and refuses a result over the entry, byte, path or count bounds.
func (p *Port) DiffSummary(
	ctx context.Context, baseA, baseB l0.GitOID,
) ([]l0.DriftNoticeEntry, error) {
	if p == nil || p.runner == nil || p.gitDir == "" {
		return nil, errGitOperation
	}
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return nil, err
	}
	if oidErr := validateDiffSummaryOIDs(format, baseA, baseB); oidErr != nil {
		return nil, oidErr
	}
	raw, err := p.readDiffSummary(ctx, baseA, baseB)
	if err != nil {
		return nil, err
	}
	return parseDiffSummary(raw)
}

func validateDiffSummaryOIDs(format l0.GitObjectFormat, oids ...l0.GitOID) error {
	zero := l0.ZeroGitOID(format)
	for _, oid := range oids {
		if oid == zero {
			return ErrDiffSummaryInvalid
		}
		if _, err := l0.ParseGitOID(format, string(oid)); err != nil {
			return ErrDiffSummaryInvalid
		}
	}
	return nil
}

func (p *Port) readDiffSummary(ctx context.Context, baseA, baseB l0.GitOID) ([]byte, error) {
	var raw []byte
	streamReq := oci.StreamRequest{
		ProcessRequest: p.runArgs(diffSummaryArgs(p.gitDir, baseA, baseB), maxDiffSummaryOutputBytes),
		OnStdout: func(chunk []byte) error {
			if len(raw)+len(chunk) > maxDiffSummaryOutputBytes {
				return ErrDiffSummaryInvalid
			}
			raw = append(raw, chunk...)
			return nil
		},
	}
	result, err := p.runner.RunStream(ctx, streamReq)
	if err != nil {
		if errorsIsContext(err) {
			return nil, err
		}
		if errors.Is(err, oci.ErrStreamOutputLimit) || errors.Is(err, ErrDiffSummaryInvalid) {
			return nil, ErrDiffSummaryInvalid
		}
		return nil, errGitOperation
	}
	if result.ExitCode != 0 {
		return nil, errGitOperation
	}
	return raw, nil
}

func parseDiffSummary(raw []byte) ([]l0.DriftNoticeEntry, error) {
	if len(raw) == 0 {
		return []l0.DriftNoticeEntry{}, nil
	}
	if raw[len(raw)-1] != 0 {
		return nil, ErrDiffSummaryInvalid
	}
	records := bytes.Split(raw[:len(raw)-1], []byte{0})
	if len(records) > l0.MaxDriftNoticeEntries {
		return nil, ErrDiffSummaryInvalid
	}
	entries := make([]l0.DriftNoticeEntry, 0, len(records))
	for _, record := range records {
		if len(record) == 0 || len(record) > maxDiffRecordBytes {
			return nil, ErrDiffSummaryInvalid
		}
		entry, err := parseDiffRecord(record)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	notice, err := l0.EvaluateDriftNotice(entries)
	if err != nil {
		return nil, ErrDiffSummaryInvalid
	}
	return notice.Entries, nil
}

func parseDiffRecord(record []byte) (l0.DriftNoticeEntry, error) {
	additionsRaw, rest, first := bytes.Cut(record, []byte{'\t'})
	deletionsRaw, pathRaw, second := bytes.Cut(rest, []byte{'\t'})
	if !first || !second || len(pathRaw) == 0 || bytes.ContainsAny(pathRaw, "\t\x00") ||
		!utf8.Valid(pathRaw) {
		return l0.DriftNoticeEntry{}, ErrDiffSummaryInvalid
	}
	additions, err := parseDiffCount(string(additionsRaw))
	if err != nil {
		return l0.DriftNoticeEntry{}, err
	}
	deletions, err := parseDiffCount(string(deletionsRaw))
	if err != nil {
		return l0.DriftNoticeEntry{}, err
	}
	path, ok := l0.CanonicalWorkPath(string(pathRaw))
	if !ok {
		return l0.DriftNoticeEntry{}, ErrDiffSummaryInvalid
	}
	return l0.DriftNoticeEntry{Path: path, Additions: additions, Deletions: deletions}, nil
}

func parseDiffCount(raw string) (int, error) {
	if raw == diffBinaryCountText {
		return 0, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 || value > maxDiffLineCount {
		return 0, ErrDiffSummaryInvalid
	}
	return value, nil
}
