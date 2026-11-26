package platform

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// MaxBlueprintFileBytes is the largest blueprint file that the platform reads.
	MaxBlueprintFileBytes = schemas.MaxDocumentBytes
	// MaxContextFileBytes is the largest context file that the platform reads, also for a local agent.
	MaxContextFileBytes = 4 << 20

	blueprintExtension = ".md"
)

// AgentsSource reads the blueprint files of one agents directory for one tenant and generation.
// It holds the directory root open until Close.
type AgentsSource struct {
	files *rootFiles
	key   string
}

// OpenAgentsSource opens the agents directory. The scope key binds the tenant, the canonical directory
// and the generation, so a loader cache never mixes the files of two sources.
func OpenAgentsSource(dir, tenant string, generation uint64) (*AgentsSource, error) {
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, &FileReadError{Kind: FileReadUnreadable, cause: err}
	}
	files, err := openRootFiles(canonical, false)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("tenant=%q root=%q generation=%d", tenant, canonical, generation)
	return &AgentsSource{files: files, key: key}, nil
}

// ScopeKey returns the identity of the tenant, directory and generation.
func (s *AgentsSource) ScopeKey() string { return s.key }

// ReadBlueprint returns the bytes of the blueprint file of one role.
// A role that is not a file name, a link, another file kind and a file over the limit fail with a typed error.
func (s *AgentsSource) ReadBlueprint(ctx context.Context, role string) ([]byte, error) {
	if role == "" {
		return nil, &FileReadError{Kind: FileReadInvalidName}
	}
	data, _, err := s.files.readFile(ctx, role+blueprintExtension, MaxBlueprintFileBytes)
	return data, err
}

// ListBlueprints returns the roles of the regular blueprint files in sorted order.
func (s *AgentsSource) ListBlueprints(ctx context.Context) ([]string, error) {
	names, err := s.files.regularNames(ctx)
	if err != nil {
		return nil, err
	}
	roles := []string{}
	for _, name := range names {
		if role, found := strings.CutSuffix(name, blueprintExtension); found && role != "" {
			roles = append(roles, role)
		}
	}
	return roles, nil
}

// Close releases the directory root.
func (s *AgentsSource) Close() error { return s.files.close() }

// ContextFileSource reads context files below one directory by their relative paths.
type ContextFileSource struct {
	files *rootFiles
}

// OpenContextFileSource opens the directory that holds the context files.
func OpenContextFileSource(dir string) (*ContextFileSource, error) {
	files, err := openRootFiles(dir, true)
	if err != nil {
		return nil, err
	}
	return &ContextFileSource{files: files}, nil
}

// ReadContextFile returns the bytes and the modification time of one regular file.
// A path that leaves the root, a symlink at any component, another file kind and a file over the limit fail.
func (s *ContextFileSource) ReadContextFile(ctx context.Context, path string) ([]byte, time.Time, error) {
	return s.files.readFile(ctx, path, MaxContextFileBytes)
}

// Close releases the directory root.
func (s *ContextFileSource) Close() error { return s.files.close() }
