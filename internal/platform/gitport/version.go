package gitport

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	versionPrefix     = "git version "
	versionPartCount  = 3
	maxVersionNumber  = 1_000_000
	supportedMajor    = 2
	minor43           = 43
	minor44           = 44
	minor45           = 45
	minor46           = 46
	minor47           = 47
	minor48           = 48
	minor49           = 49
	minor50           = 50
	minimumMinor      = minor43
	futureMinorFloor  = minor50
	minor43PatchFloor = 7
	minor44PatchFloor = 4
	minor45PatchFloor = 4
	minor46PatchFloor = 4
	minor47PatchFloor = 3
	minor48PatchFloor = 2
	minor49PatchFloor = 1
	minor50PatchFloor = 1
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

// CheckVersion enforces the accepted host Git release floor.
func CheckVersion(version Version) error {
	if version.Major > supportedMajor {
		return nil
	}
	if version.Major != supportedMajor || version.Minor < minimumMinor {
		return ErrGitVersionUnsupported
	}
	if version.Minor > futureMinorFloor {
		return nil
	}
	floor, ok := gitVersionFloor(version.Minor)
	if !ok {
		return ErrGitVersionUnsupported
	}
	if version.Patch < floor {
		return ErrGitVersionUnsupported
	}
	return nil
}

func gitVersionFloor(minor int) (int, bool) {
	switch minor {
	case minor43:
		return minor43PatchFloor, true
	case minor44:
		return minor44PatchFloor, true
	case minor45:
		return minor45PatchFloor, true
	case minor46:
		return minor46PatchFloor, true
	case minor47:
		return minor47PatchFloor, true
	case minor48:
		return minor48PatchFloor, true
	case minor49:
		return minor49PatchFloor, true
	case minor50:
		return minor50PatchFloor, true
	default:
		return 0, false
	}
}

// ReadVersion runs `git --version` with the hardened environment and parses its output.
func ReadVersion(ctx context.Context, runner l1.ProcessRecorder) (Version, error) {
	if runner == nil {
		return Version{}, ErrGitVersionUnsupported
	}
	raw, err := runner.Run(ctx, l1.ProcessRequest{
		Executable:     gitExecutableName,
		Args:           versionArgs(),
		Environment:    HardenedGitEnvironment(),
		MaxOutputBytes: MaxVersionOutputBytes,
		Timeout:        gitCommandTimeout,
	})
	if err != nil || raw.ExitCode != 0 {
		return Version{}, ErrGitVersionUnsupported
	}
	return ParseGitVersion(raw.Stdout)
}
