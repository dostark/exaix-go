package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventKnowledgeCardRefreshed is the structured slog event emitted when knowledge.json is written.
	EventKnowledgeCardRefreshed = "broker.portal.knowledge_card.refreshed"

	maxKnowledgeConfigFileBytes = 256 * 1024
	maxKnowledgeCardBytes       = 512 * 1024
	maxKnowledgeTopLevelEntries = 256
	knowledgeCardTempPrefix     = ".knowledge-"
	knowledgeCardFileMode       = 0o600
	knowledgePortalDirMode      = 0o700
)

// KnowledgeCardResult reports the Tier 1 repo card and whether knowledge.json was refreshed on disk.
type KnowledgeCardResult struct {
	Card       schemas.KnowledgeCard
	Refreshed  bool
	OutputPath string
}

// RefreshKnowledgeCard scans portalTargetDir strictly read-only through os.Root and atomically writes
// <portalsRelPath>/<portalAlias>/knowledge.json confined under workspaceRoot when configFilesHash changes.
func RefreshKnowledgeCard(
	portalAlias, portalTargetDir, workspaceRoot, portalsRelPath string,
	now time.Time, logger *slog.Logger,
) (KnowledgeCardResult, error) {
	if !isSingleLocalSegment(portalAlias) {
		return KnowledgeCardResult{}, &FileReadError{Name: portalAlias, Kind: FileReadInvalidName}
	}
	if strings.TrimSpace(portalTargetDir) == "" || strings.TrimSpace(workspaceRoot) == "" {
		return KnowledgeCardResult{}, &FileReadError{Name: portalAlias, Kind: FileReadInvalidName}
	}
	relParts, err := splitPortalRelPath(portalsRelPath)
	if err != nil {
		return KnowledgeCardResult{}, err
	}

	configFiles, topDirs, err := scanPortalKnowledgeTarget(portalTargetDir)
	if err != nil {
		return KnowledgeCardResult{}, err
	}
	card := schemas.DetectKnowledgeCard(portalAlias, configFiles, topDirs, now)

	metaRoot, relDir, err := openPortalMetadataRoot(workspaceRoot, relParts, portalAlias)
	if err != nil {
		return KnowledgeCardResult{}, err
	}
	defer func() { _ = metaRoot.Close() }()

	outPath := filepath.Join(workspaceRoot, filepath.FromSlash(relDir), schemas.KnowledgeCardFileName)
	if existing, ok := readCachedKnowledgeCard(metaRoot, portalAlias, card.ConfigFilesHash); ok {
		return KnowledgeCardResult{
			Card:       existing,
			Refreshed:  false,
			OutputPath: outPath,
		}, nil
	}

	encoded, err := json.MarshalIndent(card, "", "  ")
	if err != nil {
		return KnowledgeCardResult{}, fmt.Errorf("marshal knowledge card: %w", err)
	}
	encoded = append(encoded, '\n')

	if err := WriteRootFileAtomic(
		metaRoot, "", schemas.KnowledgeCardFileName, knowledgeCardTempPrefix, knowledgeCardFileMode, encoded, false,
	); err != nil {
		return KnowledgeCardResult{}, fmt.Errorf("write knowledge card: %w", err)
	}

	if logger != nil {
		logger.Info(
			EventKnowledgeCardRefreshed,
			"portal", portalAlias,
			"config_files_hash", card.ConfigFilesHash,
			"languages", strings.Join(card.Languages, ","),
		)
	}
	return KnowledgeCardResult{
		Card:       card,
		Refreshed:  true,
		OutputPath: outPath,
	}, nil
}

func scanPortalKnowledgeTarget(
	portalTargetDir string,
) (configFiles map[string][]byte, topDirs []string, err error) {
	portalRoot, err := os.OpenRoot(portalTargetDir)
	if err != nil {
		return nil, nil, &FileReadError{Kind: FileReadUnreadable, cause: err}
	}
	defer func() { _ = portalRoot.Close() }()

	configFiles = make(map[string][]byte)
	for _, name := range schemas.KnowledgeConfigFileNames() {
		data, present, readErr := readOptionalRootConfigFile(portalRoot, name)
		if readErr != nil {
			return nil, nil, readErr
		}
		if present {
			configFiles[name] = data
		}
	}
	topDirs, err = listKnowledgeTopLevelDirs(portalRoot)
	if err != nil {
		return nil, nil, err
	}
	return configFiles, topDirs, nil
}

func readOptionalRootConfigFile(root *os.Root, name string) (data []byte, present bool, err error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, classifyRead(name, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, false, &FileReadError{Name: name, Kind: FileReadSymlink}
	}
	if !info.Mode().IsRegular() {
		return nil, false, &FileReadError{Name: name, Kind: FileReadNotRegular}
	}
	data, readErr := ReadBoundedNestedFile(root, name, maxKnowledgeConfigFileBytes)
	if readErr != nil {
		return nil, false, readErr
	}
	return data, true, nil
}

func listKnowledgeTopLevelDirs(root *os.Root) ([]string, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, classifyRead("", err)
	}
	defer func() { _ = dir.Close() }()

	entries, err := dir.ReadDir(maxKnowledgeTopLevelEntries)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, fs.ErrNotExist) {
		return nil, classifyRead("", err)
	}

	dirs := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type()&fs.ModeSymlink != 0 || !entry.Type().IsDir() {
			continue
		}
		if strings.HasPrefix(name, ".") || hasControlRune(name) || isIgnoredKnowledgeDir(name) {
			continue
		}
		dirs = append(dirs, name)
	}
	slices.Sort(dirs)
	return dirs, nil
}

func isIgnoredKnowledgeDir(name string) bool {
	switch name {
	case "node_modules", "vendor", "target", "dist", "build", "__pycache__":
		return true
	default:
		return false
	}
}

func splitPortalRelPath(portalsRelPath string) ([]string, error) {
	if portalsRelPath == "" || portalsRelPath == "." ||
		!filepath.IsLocal(portalsRelPath) ||
		strings.ContainsRune(portalsRelPath, '\\') ||
		hasControlRune(portalsRelPath) {
		return nil, &FileReadError{Name: portalsRelPath, Kind: FileReadInvalidName}
	}
	cleaned := filepath.ToSlash(filepath.Clean(portalsRelPath))
	if cleaned == "" || cleaned == "." ||
		strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") {
		return nil, &FileReadError{Name: portalsRelPath, Kind: FileReadInvalidName}
	}
	parts := strings.Split(cleaned, "/")
	for _, part := range parts {
		if !isSingleLocalSegment(part) {
			return nil, &FileReadError{Name: portalsRelPath, Kind: FileReadInvalidName}
		}
	}
	return parts, nil
}

func openPortalMetadataRoot(workspaceRoot string, relParts []string, portalAlias string) (*os.Root, string, error) {
	current, err := os.OpenRoot(workspaceRoot)
	if err != nil {
		return nil, "", &FileReadError{Kind: FileReadUnreadable, cause: err}
	}
	parts := make([]string, 0, len(relParts)+1)
	parts = append(parts, relParts...)
	parts = append(parts, portalAlias)
	for _, part := range parts {
		next, openErr := openPortalDirComponent(current, part)
		_ = current.Close()
		if openErr != nil {
			return nil, "", openErr
		}
		current = next
	}
	return current, strings.Join(parts, "/"), nil
}

func openPortalDirComponent(parent *os.Root, part string) (*os.Root, error) {
	info, err := parent.Lstat(part)
	if errors.Is(err, fs.ErrNotExist) {
		if mkErr := parent.Mkdir(part, knowledgePortalDirMode); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
			return nil, fmt.Errorf("create portal metadata dir %q: %w", part, mkErr)
		}
		info, err = parent.Lstat(part)
	}
	if err != nil {
		return nil, classifyRead(part, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, &FileReadError{Name: part, Kind: FileReadSymlink}
	}
	if !info.IsDir() {
		return nil, &FileReadError{Name: part, Kind: FileReadNotDirectory}
	}
	dir, err := parent.OpenRoot(part)
	if err != nil {
		return nil, classifyRead(part, err)
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = dir.Close()
		return nil, &FileReadError{Name: part, Kind: FileReadSymlink}
	}
	return dir, nil
}

func readCachedKnowledgeCard(
	metaRoot *os.Root, portalAlias, expectedHash string,
) (schemas.KnowledgeCard, bool) {
	raw, err := ReadBoundedNestedFile(metaRoot, schemas.KnowledgeCardFileName, maxKnowledgeCardBytes)
	if err != nil {
		return schemas.KnowledgeCard{}, false
	}
	var existing schemas.KnowledgeCard
	if err := json.Unmarshal(raw, &existing); err != nil {
		return schemas.KnowledgeCard{}, false
	}
	if existing.SchemaVersion != schemas.KnowledgeCardSchemaVersion ||
		existing.Portal != portalAlias ||
		existing.ConfigFilesHash != expectedHash {
		return schemas.KnowledgeCard{}, false
	}
	return existing, true
}

func isSingleLocalSegment(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if !filepath.IsLocal(name) || strings.ContainsAny(name, `/\`) || hasControlRune(name) {
		return false
	}
	return true
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
