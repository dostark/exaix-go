package gitport

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestOldGitRefused(t *testing.T) {
	t.Parallel()
	floors := []struct {
		minor int
		floor int
	}{
		{43, 7},
		{44, 4},
		{45, 4},
		{46, 4},
		{47, 3},
		{48, 2},
		{49, 1},
		{50, 1},
	}
	for _, tc := range floors {
		t.Run(fmt.Sprintf("minor_%d", tc.minor), func(t *testing.T) {
			t.Parallel()
			checkVersionFloor(t, tc.minor, tc.floor)
		})
	}
	t.Run("major below two refuses", func(t *testing.T) {
		t.Parallel()
		requireVersionCheck(t, "git version 1.99.0", false)
	})
}

func checkVersionFloor(t *testing.T, minor, floor int) {
	t.Helper()
	if floor > 0 {
		requireVersionCheck(t, fmt.Sprintf("git version 2.%d.%d\n", minor, floor-1), false)
	}
	requireVersionCheck(t, fmt.Sprintf("git version 2.%d.%d\n", minor, floor), true)
}

func TestGitVersionFloorParsesKeptReleases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw     string
		accept  bool
		wantErr bool
	}{
		{"git version 2.43.6\n", false, false},
		{"git version 2.43.7\n", true, false},
		{"git version 2.43.8\n", true, false},
		{"git version 2.44.0\n", false, false},
		{"git version 2.44.4\n", true, false},
		{"git version 2.50.0\n", false, false},
		{"git version 2.50.1\n", true, false},
		{"git version 2.51.0\n", true, false},
		{"git version 3.0.0\n", true, false},
		{"git version 1.99.0\n", false, false},
		{"git version 2.42.9\n", false, false},
		{"git version 2.099.0\n", false, true},
		{"", false, true},
		{"git version\n", false, true},
		{"git version 2.43\n", false, true},
		{"git version 2.43.x\n", false, true},
		{"git version 2.43.7.1\n", false, true},
		{"git version 2.43.7 extra\n", false, true},
		{"git version -2.43.7\n", false, true},
		{"version 2.43.7\n", false, true},
		{"git version 2.43.7\nsecond line\n", false, true},
	}
	for _, tc := range cases {
		t.Run(strings.TrimSpace(tc.raw), func(t *testing.T) {
			t.Parallel()
			checkVersionCase(t, tc.raw, tc.accept, tc.wantErr)
		})
	}
}

func checkVersionCase(t *testing.T, raw string, accept, wantParseErr bool) {
	t.Helper()
	version, parseErr := ParseGitVersion(raw)
	if wantParseErr {
		requireVersionError(t, fmt.Sprintf("ParseGitVersion(%q)", raw), parseErr)
		return
	}
	if parseErr != nil {
		t.Fatalf("ParseGitVersion(%q): %v", raw, parseErr)
	}
	checkErr := CheckVersion(version)
	if accept {
		if checkErr != nil {
			t.Fatalf("CheckVersion(%q) = %v, want nil", raw, checkErr)
		}
		return
	}
	requireVersionError(t, fmt.Sprintf("CheckVersion(%q)", raw), checkErr)
}

func requireVersionCheck(t *testing.T, raw string, accept bool) {
	t.Helper()
	version, err := ParseGitVersion(raw)
	if err != nil {
		t.Fatalf("ParseGitVersion(%q): %v", raw, err)
	}
	checkErr := CheckVersion(version)
	if accept && checkErr != nil {
		t.Fatalf("CheckVersion(%q) = %v, want nil", raw, checkErr)
	}
	if !accept {
		requireVersionError(t, fmt.Sprintf("CheckVersion(%q)", raw), checkErr)
	}
}

func requireVersionError(t *testing.T, label string, err error) {
	t.Helper()
	if !errors.Is(err, ErrGitVersionUnsupported) || err.Error() != "git_version_unsupported" {
		t.Fatalf("%s = %v, want git_version_unsupported", label, err)
	}
}
