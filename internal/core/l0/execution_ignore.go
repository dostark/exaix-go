package l0

import (
	"context"
	"errors"
	"fmt"
	pathpkg "path"
	"slices"
	"unicode/utf8"
)

const gitIgnoreFileName = ".gitignore"

// IgnoreQuery names one new path to test against the tracked base .gitignore files.
type IgnoreQuery struct {
	Path  string
	IsDir bool
}

// IgnoreCheck returns the queried paths that Git ignores under the tracked base .gitignore files.
// The files argument holds those files with their content, in manifest order.
type IgnoreCheck func(ctx context.Context, files []TreeEntry, queries []IgnoreQuery) (map[string]struct{}, error)

// FilterIgnoredNew removes new paths ignored by the tracked base .gitignore files.
// It fails closed on malformed manifests, tracked .gitignore content or a failed check.
func FilterIgnoredNew(
	ctx context.Context, base, after TreeManifest, changes []TreeChange, check IgnoreCheck,
) (kept []TreeChange, dropped []string, err error) {
	if check == nil {
		return nil, nil, errors.New("ignore check is missing")
	}
	if err = validateTreeManifest(base); err != nil {
		return nil, nil, fmt.Errorf("base ignore rules: %w", err)
	}
	if err = validateTreeManifest(after); err != nil {
		return nil, nil, fmt.Errorf("after tree: %w", err)
	}
	files, err := baseIgnoreFiles(base)
	if err != nil {
		return nil, nil, fmt.Errorf("base ignore rules: %w", err)
	}
	var ignored map[string]struct{}
	if queries := untrackedCreateQueries(base, after, changes); len(queries) > 0 && len(files) > 0 {
		if ignored, err = check(ctx, files, queries); err != nil {
			return nil, nil, fmt.Errorf("ignore check: %w", err)
		}
	}
	kept = make([]TreeChange, 0, len(changes))
	for _, change := range changes {
		if _, drop := ignored[change.Path]; drop && change.Op == TreeChangeCreate {
			dropped = append(dropped, change.Path)
			continue
		}
		kept = append(kept, change)
	}
	slices.Sort(dropped)
	return kept, dropped, nil
}

// WithoutIgnored returns a copy of after without the dropped paths of FilterIgnoredNew.
// A commit is built from this manifest, so its tree holds no path that the scope check did not judge.
func WithoutIgnored(after TreeManifest, dropped []string) TreeManifest {
	ignored := make(map[string]struct{}, len(dropped))
	for _, path := range dropped {
		ignored[path] = struct{}{}
	}
	entries := make([]TreeEntry, 0, len(after.Entries))
	for _, entry := range after.Entries {
		if _, drop := ignored[entry.Path]; !drop {
			entries = append(entries, entry)
		}
	}
	return TreeManifest{ObjectFormat: after.ObjectFormat, Entries: entries}
}

// untrackedCreateQueries lists the created paths that the base tree does not track.
func untrackedCreateQueries(base, after TreeManifest, changes []TreeChange) []IgnoreQuery {
	tracked := make(map[string]struct{}, len(base.Entries))
	for _, entry := range base.Entries {
		tracked[entry.Path] = struct{}{}
	}
	afterEntries := make(map[string]TreeEntry, len(after.Entries))
	for _, entry := range after.Entries {
		afterEntries[entry.Path] = entry
	}
	var queries []IgnoreQuery
	for _, change := range changes {
		if _, isTracked := tracked[change.Path]; change.Op != TreeChangeCreate || isTracked {
			continue
		}
		entry, ok := afterEntries[change.Path]
		queries = append(queries, IgnoreQuery{Path: change.Path, IsDir: ok && entry.Kind == TreeEntryKindDir})
	}
	return queries
}

func baseIgnoreFiles(base TreeManifest) ([]TreeEntry, error) {
	var files []TreeEntry
	for _, entry := range base.Entries {
		if entry.Kind != TreeEntryKindFile || pathpkg.Base(entry.Path) != gitIgnoreFileName {
			continue
		}
		if !utf8.Valid(entry.Content) {
			return nil, errors.New("gitignore content is not valid UTF-8")
		}
		files = append(files, entry)
	}
	return files, nil
}
