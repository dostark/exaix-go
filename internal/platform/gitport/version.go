package gitport

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/platform/oci"
)

const (
	versionPrefix    = "git version "
	versionPartCount = 3
	maxVersionNumber = 1_000_000
	supportedMajor   = 2
	minimumMinor     = 30
)

// ErrGitVersionUnsupported reports an old, missing or malformed host Git version.
var ErrGitVersionUnsupported = errors.New("git_version_unsupported")

// Version is one parsed host Git release.
type Version struct {
	Major int
	Minor int
	Patch int
}

// ParseGitVersion parses exact `git version <major>.<minor>.<patch>` output.
func ParseGitVersion(raw string) (Version, error) {
	text := raw
	if trimmed, found := strings.CutSuffix(text, "\n"); found {
		text = strings.TrimSuffix(trimmed, "\r")
	}
	if strings.ContainsAny(text, "\r\n") || !strings.HasPrefix(text, versionPrefix) {
		return Version{}, ErrGitVersionUnsupported
	}
	parts := strings.Split(strings.TrimPrefix(text, versionPrefix), ".")
	if len(parts) != versionPartCount {
		return Version{}, ErrGitVersionUnsupported
	}
	numbers := make([]int, versionPartCount)
	for index, part := range parts {
		number, ok := parseVersionNumber(part)
		if !ok {
			return Version{}, ErrGitVersionUnsupported
		}
		numbers[index] = number
	}
	return Version{Major: numbers[0], Minor: numbers[1], Patch: numbers[2]}, nil
}

func parseVersionNumber(raw string) (int, bool) {
	if raw == "" || (len(raw) > 1 && raw[0] == '0') {
		return 0, false
	}
	for index := range len(raw) {
		if raw[index] < '0' || raw[index] > '9' {
			return 0, false
		}
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 || value > maxVersionNumber {
		return 0, false
	}
	return value, true
}

// CheckVersion enforces the minimum supported host Git version (2.30.0+).
func CheckVersion(version Version) error {
	if version.Major > supportedMajor {
		return nil
	}
	if version.Major != supportedMajor || version.Minor < minimumMinor {
		return ErrGitVersionUnsupported
	}
	return nil
}

// ReadVersion runs `git --version` with the hardened environment and parses its output.
func ReadVersion(ctx context.Context, runner gitRunner) (Version, error) {
	if runner == nil {
		return Version{}, ErrGitVersionUnsupported
	}
	raw, err := runner.Run(ctx, oci.ProcessRequest{
		Executable:     gitExecutableName,
		Args:           versionArgs(),
		Environment:    HardenedGitEnvironment(),
		MaxOutputBytes: MaxVersionOutputBytes,
		Timeout:        gitCommandTimeout,
	})
	if err != nil || raw.ExitCode != 0 || raw.StdoutCut {
		return Version{}, ErrGitVersionUnsupported
	}
	return ParseGitVersion(raw.Stdout)
}
