package l0

import (
	"slices"
	"strings"
	"testing"
)

// markerTree builds a manifest from file paths. A path with a trailing slash is a directory entry.
func markerTree(t *testing.T, paths ...string) TreeManifest {
	t.Helper()
	entries := make([]TreeEntry, 0, len(paths))
	for _, path := range paths {
		if dir, isDir := strings.CutSuffix(path, "/"); isDir {
			entries = append(entries, testDirEntry(dir))
			continue
		}
		entries = append(entries, testFileEntry(t, GitObjectFormatSHA1, path, 0o100644, "x"))
	}
	return testManifest(GitObjectFormatSHA1, entries...)
}

func TestBareMarkerRule(t *testing.T) {
	t.Parallel()
	t.Run("base", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			paths  []string
			refuse bool
		}{
			{paths: nil},
			{paths: []string{"src/a.txt"}},
			{paths: []string{"config/app.yml"}},
			{paths: []string{"HEAD", "objects/x"}},
			{paths: []string{"HEAD", "refs/heads/main"}},
			{paths: []string{"objects/x", "refs/heads/main"}},
			{paths: []string{"HEAD", "config", "objects/x"}},
			{paths: []string{"sub/HEAD", "sub/objects/x", "sub/refs/x"}},
			{paths: []string{"HEAD", "objects/x", "refs/heads/main"}, refuse: true},
			{paths: []string{"HEAD", "config", "objects/", "refs/"}, refuse: true},
			{paths: []string{"HEAD"}},
			{paths: []string{"commondir"}},
			{paths: []string{"commondir", "config", "objects/x", "refs/heads/main"}},
			{paths: []string{"sub/HEAD", "sub/commondir"}},
			{paths: []string{"HEAD", "commondir"}, refuse: true},
			{paths: []string{"HEAD", "commondir/"}, refuse: true},
		} {
			if err := CheckBaseMarkers(markerTree(t, tc.paths...)); (err != nil) != tc.refuse {
				t.Errorf("CheckBaseMarkers(%v) = %v, want refusal %t", tc.paths, err, tc.refuse)
			}
		}
	})
	t.Run("candidate", func(t *testing.T) {
		t.Parallel()
		configBase := []string{"config/app.yml"}
		for name, tc := range map[string]struct {
			base, candidate []string
			refuse          bool
		}{
			"changed marker":           {base: configBase, candidate: []string{"config/app.yml"}},
			"new file inside a marker": {base: configBase, candidate: []string{"config/app.yml", "config/new.yml"}},
			"removed marker":           {base: configBase, candidate: []string{"src/a.txt"}},
			"directory becomes a file": {base: configBase, candidate: []string{"config"}},
			"nested marker names":      {candidate: []string{"sub/HEAD", "sub/objects/x", "sub/refs/x"}},
			"case variant of a marker": {candidate: []string{"Config/app.yml", "head"}},
			"new config":               {candidate: []string{"config"}, refuse: true},
			"new HEAD":                 {candidate: []string{"HEAD"}, refuse: true},
			"new objects":              {candidate: []string{"objects/pack/x"}, refuse: true},
			"new empty refs directory": {candidate: []string{"refs/"}, refuse: true},
			"third marker of a full set": {
				base: []string{"HEAD", "objects/x"}, candidate: []string{"HEAD", "objects/x", "refs/x"}, refuse: true,
			},
			"new commondir": {candidate: []string{"commondir"}, refuse: true},
			"new commondir beside HEAD": {
				base: []string{"HEAD"}, candidate: []string{"HEAD", "commondir"}, refuse: true,
			},
			"new HEAD beside commondir": {
				base: []string{"commondir"}, candidate: []string{"HEAD", "commondir"}, refuse: true,
			},
			"changed commondir":            {base: []string{"commondir"}, candidate: []string{"commondir"}},
			"swap of one marker for other": {base: configBase, candidate: []string{"objects/x"}, refuse: true},
		} {
			err := CheckCandidateMarkers(markerTree(t, tc.base...), markerTree(t, tc.candidate...))
			if (err != nil) != tc.refuse {
				t.Errorf("%s: CheckCandidateMarkers = %v, want refusal %t", name, err, tc.refuse)
			}
		}
	})
	t.Run("symlink marker", func(t *testing.T) {
		t.Parallel()
		link := testSymlinkEntry(t, GitObjectFormatSHA1, "HEAD", "src/a.txt")
		candidate := markerTree(t, "src/a.txt")
		candidate.Entries = slices.Insert(candidate.Entries, 0, link)
		if err := CheckCandidateMarkers(markerTree(t, "src/a.txt"), candidate); err == nil {
			t.Error("CheckCandidateMarkers accepted a new symlink with a marker name")
		}
	})
}
