package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	// MaxDriftNoticeEntries bounds the changed paths in one drift notice.
	MaxDriftNoticeEntries = 64
	// MaxDriftNoticeBytes bounds the encoded size of one drift notice.
	MaxDriftNoticeBytes = 4096

	maxDriftLineCount = 1 << 30
)

// ErrInvalidDriftNotice reports a drift notice outside its bounded names-and-counts form.
var ErrInvalidDriftNotice = errors.New("invalid drift notice")

// DriftNoticeEntry names one changed repository path and its line counts.
type DriftNoticeEntry struct {
	Path      string `json:"path"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// DriftNotice is the bounded untrusted drift summary injected into Planner Turn 1.
type DriftNotice struct {
	Entries   []DriftNoticeEntry `json:"entries"`
	Additions int                `json:"additions"`
	Deletions int                `json:"deletions"`
}

// EvaluateDriftNotice validates and bounds one drift notice. It refuses invalid paths,
// negative or oversized counts, duplicates, more entries than MaxDriftNoticeEntries and
// an encoded notice over MaxDriftNoticeBytes.
func EvaluateDriftNotice(entries []DriftNoticeEntry) (DriftNotice, error) {
	if len(entries) > MaxDriftNoticeEntries {
		return DriftNotice{}, driftNoticeError("too many entries %d", len(entries))
	}
	sorted := slices.Clone(entries)
	slices.SortFunc(sorted, compareDriftEntry)
	notice := DriftNotice{Entries: make([]DriftNoticeEntry, 0, len(sorted))}
	for _, entry := range sorted {
		duplicate := len(notice.Entries) > 0 && notice.Entries[len(notice.Entries)-1].Path == entry.Path
		if err := validateDriftEntry(entry, duplicate); err != nil {
			return DriftNotice{}, err
		}
		notice.Entries = append(notice.Entries, entry)
		notice.Additions += entry.Additions
		notice.Deletions += entry.Deletions
	}
	raw, err := json.Marshal(notice)
	if err != nil || len(raw) > MaxDriftNoticeBytes {
		return DriftNotice{}, driftNoticeError("encoded notice exceeds %d bytes", MaxDriftNoticeBytes)
	}
	return notice, nil
}

func compareDriftEntry(a, b DriftNoticeEntry) int {
	switch {
	case a.Path < b.Path:
		return -1
	case a.Path > b.Path:
		return 1
	default:
		return 0
	}
}

func validateDriftEntry(entry DriftNoticeEntry, duplicate bool) error {
	if strings.ContainsRune(entry.Path, ':') {
		return driftNoticeError("invalid path")
	}
	if _, ok := CanonicalWorkPath(entry.Path); !ok {
		return driftNoticeError("invalid path")
	}
	if duplicate {
		return driftNoticeError("duplicate path")
	}
	if !validDriftCount(entry.Additions) || !validDriftCount(entry.Deletions) {
		return driftNoticeError("invalid line counts")
	}
	return nil
}

func validDriftCount(n int) bool {
	return n >= 0 && n <= maxDriftLineCount
}

func driftNoticeError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidDriftNotice, fmt.Sprintf(format, args...))
}
