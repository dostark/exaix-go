package platform

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// MaxBlueprintFileBytes is the largest blueprint file that the platform reads.
	MaxBlueprintFileBytes = schemas.MaxDocumentBytes
	// MaxSkillFileBytes is the largest SKILL.md or exaix.yaml file that the platform reads.
	MaxSkillFileBytes = schemas.MaxDocumentBytes
	// SkillFileName is the instruction file of one skill folder.
	SkillFileName = "SKILL.md"
	// SkillSidecarFileName is the optional sidecar file of one skill folder.
	SkillSidecarFileName = "exaix.yaml"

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
	return s.files.readFile(ctx, role+blueprintExtension, MaxBlueprintFileBytes)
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

// SkillSource reads the SKILL.md and exaix.yaml files of one skills directory for one tenant and generation.
// It holds the directory root open until Close.
type SkillSource struct {
	files *rootFiles
	key   string
}

// OpenSkillSource opens the skills directory with the same scope key rules as OpenAgentsSource.
func OpenSkillSource(dir, tenant string, generation uint64) (*SkillSource, error) {
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, &FileReadError{Kind: FileReadUnreadable, cause: err}
	}
	files, err := openRootFiles(canonical, true)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("tenant=%q root=%q generation=%d", tenant, canonical, generation)
	return &SkillSource{files: files, key: key}, nil
}

// ScopeKey returns the identity of the tenant, directory and generation.
func (s *SkillSource) ScopeKey() string { return s.key }

// ListSkills returns the skill folder names in sorted order. It skips links, files and invalid names.
func (s *SkillSource) ListSkills(ctx context.Context) ([]string, error) {
	entries, err := s.files.listDirectory(ctx, currentDirectory)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, entry := range entries {
		if entry.IsDir && schemas.IsSkillName(entry.Name) {
			names = append(names, entry.Name)
		}
	}
	return names, nil
}

// ReadSkillFile returns SKILL.md or exaix.yaml of one skill.
// Another file name, an invalid skill name, a link, another file kind and an oversized file fail with a typed error.
func (s *SkillSource) ReadSkillFile(ctx context.Context, name, file string) ([]byte, error) {
	if !schemas.IsSkillName(name) || (file != SkillFileName && file != SkillSidecarFileName) {
		return nil, &FileReadError{Kind: FileReadInvalidName}
	}
	return s.files.readFile(ctx, name+"/"+file, MaxSkillFileBytes)
}

// Close releases the directory root.
func (s *SkillSource) Close() error { return s.files.close() }
