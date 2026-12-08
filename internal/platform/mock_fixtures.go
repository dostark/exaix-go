package platform

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
)

const (
	// DefaultMockFixtureMaxFiles is the largest number of entries in a fixture directory.
	DefaultMockFixtureMaxFiles = 4096
	// DefaultMockFixtureMaxBytes is the largest fixture file.
	DefaultMockFixtureMaxBytes = 1 << 20

	mockFixtureSuffix = ".json"
)

// MockFixtureLimits bounds a fixture directory. MaxFiles counts every entry, and MaxBytes applies to each file.
type MockFixtureLimits struct {
	MaxFiles int
	MaxBytes int
}

// DefaultMockFixtureLimits returns the default fixture directory bounds.
func DefaultMockFixtureLimits() MockFixtureLimits {
	return MockFixtureLimits{MaxFiles: DefaultMockFixtureMaxFiles, MaxBytes: DefaultMockFixtureMaxBytes}
}

// LoadMockFixtures decodes the top-level *.json regular files of dir in the order of their names.
// Dir is relative to the workspace root, or absolute inside it. No read leaves the root or follows a symlink.
// A symlinked file is skipped, and a missing directory gives no fixtures. Errors name dir, never a host path.
func LoadMockFixtures(
	ctx context.Context, workspaceRoot, dir string, limits MockFixtureLimits,
) ([]l0.MockFixture, error) {
	relative, ok := fixtureDirIn(workspaceRoot, dir)
	if !ok {
		return nil, &FileReadError{Kind: FileReadInvalidName}
	}
	files, err := openRootFiles(workspaceRoot, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = files.close() }()
	names, err := files.regularNamesIn(ctx, relative, limits.MaxFiles)
	if readErr, isRead := errors.AsType[*FileReadError](err); isRead && readErr.Kind == FileReadMissing {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var fixtures []l0.MockFixture
	for _, name := range names {
		if !strings.HasSuffix(name, mockFixtureSuffix) {
			continue
		}
		file := path.Join(relative, name)
		data, _, err := files.readFile(ctx, file, limits.MaxBytes)
		if err != nil {
			return nil, err
		}
		fixture, err := l0.DecodeMockFixture(data, file)
		if err != nil {
			return nil, err
		}
		fixtures = append(fixtures, fixture)
	}
	return fixtures, nil
}

// fixtureDirIn returns dir as a clean slash path relative to the root.
// It refuses a path outside the root and the root itself.
func fixtureDirIn(root, dir string) (string, bool) {
	if filepath.IsAbs(dir) {
		relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
		if err != nil {
			return "", false
		}
		dir = relative
	}
	clean := filepath.Clean(dir)
	if dir == "" || clean == "." || !filepath.IsLocal(clean) {
		return "", false
	}
	return filepath.ToSlash(clean), true
}
