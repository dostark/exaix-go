package gitport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/platform/oci"
)

func TestOldGitRefused(t *testing.T) {
	t.Parallel()
	t.Run("minor below floor refuses", func(t *testing.T) {
		t.Parallel()
		requireVersionCheck(t, "git version 2.29.9\n", false)
		requireVersionCheck(t, "git version 2.30.0\n", true)
	})
	t.Run("ubuntu 24.04 git 2.43.0 accepted", func(t *testing.T) {
		t.Parallel()
		requireVersionCheck(t, "git version 2.43.0\n", true)
	})
	t.Run("major below two refuses", func(t *testing.T) {
		t.Parallel()
		requireVersionCheck(t, "git version 1.99.0", false)
	})
}

func TestGitVersionFloorParsesKeptReleases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw     string
		accept  bool
		wantErr bool
	}{
		{"git version 2.29.9\n", false, false},
		{"git version 2.30.0\n", true, false},
		{"git version 2.43.0\n", true, false},
		{"git version 2.43.8\n", true, false},
		{"git version 2.44.0\n", true, false},
		{"git version 2.50.0\n", true, false},
		{"git version 2.51.0\n", true, false},
		{"git version 3.0.0\n", true, false},
		{"git version 1.99.0\n", false, false},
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

// TestFixGitRefusesCutOutput gives each caller a valid answer that the runner cut at its limit.
func TestFixGitRefusesCutOutput(t *testing.T) {
	t.Parallel()
	runner := &fakeGitRunner{run: func(context.Context, oci.ProcessRequest) (oci.RawProcessOutput, error) {
		return oci.RawProcessOutput{Stdout: "git version 2.45.0\n", StdoutCut: true}, nil
	}}
	if version, err := ReadVersion(t.Context(), runner); !errors.Is(err, ErrGitVersionUnsupported) {
		t.Fatalf("ReadVersion = %+v, %v, want ErrGitVersionUnsupported", version, err)
	}
	port := &Port{runner: runner, gitDir: "/repo/.git"}
	if _, err := port.run(t.Context(), []string{"rev-parse"}); !errors.Is(err, errGitOperation) {
		t.Fatalf("run error = %v, want errGitOperation", err)
	}
}
