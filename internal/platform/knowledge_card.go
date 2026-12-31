package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
// Portals/<portalAlias>/knowledge.json under portalsBaseDir when configFilesHash changes.
func RefreshKnowledgeCard(
	portalAlias, portalTargetDir, portalsBaseDir string, now time.Time, logger *slog.Logger,
) (KnowledgeCardResult, error) {
	if !isSingleLocalSegment(portalAlias) {
		return KnowledgeCardResult{}, &FileReadError{Name: portalAlias, Kind: FileReadInvalidName}
	}
	if strings.TrimSpace(portalTargetDir) == "" || strings.TrimSpace(portalsBaseDir) == "" {
		return KnowledgeCardResult{}, &FileReadError{Name: portalAlias, Kind: FileReadInvalidName}
	}

	configFiles, topDirs, err := scanPortalKnowledgeTarget(portalTargetDir)
	if err != nil {
		return KnowledgeCardResult{}, err
	}
	card := schemas.DetectKnowledgeCard(portalAlias, configFiles, topDirs, now)

	metaRoot, closeMeta, err := openPortalMetadataRoot(portalsBaseDir, portalAlias)
	if err != nil {
		return KnowledgeCardResult{}, err
	}
	defer func() { _ = closeMeta() }()

	outPath := filepath.Join(portalsBaseDir, portalAlias, schemas.KnowledgeCardFileName)
	if existing, ok := readCachedKnowledgeCard(metaRoot, card.ConfigFilesHash); ok {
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
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, classifyRead("", err)
	}

	dirs := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type()&fs.ModeSymlink != 0 || !entry.Type().IsDir() {
			continue
		}
		if strings.HasPrefix(name, ".") || isIgnoredKnowledgeDir(name) {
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

func openPortalMetadataRoot(portalsBaseDir, portalAlias string) (*os.Root, func() error, error) {
	if err := os.MkdirAll(portalsBaseDir, knowledgePortalDirMode); err != nil {
		return nil, nil, fmt.Errorf("create portals metadata dir: %w", err)
	}
	portalsRoot, err := os.OpenRoot(portalsBaseDir)
	if err != nil {
		return nil, nil, &FileReadError{Kind: FileReadUnreadable, cause: err}
	}

	info, statErr := portalsRoot.Lstat(portalAlias)
	switch {
	case errors.Is(statErr, fs.ErrNotExist):
		if mkErr := portalsRoot.Mkdir(portalAlias, knowledgePortalDirMode); mkErr != nil {
			_ = portalsRoot.Close()
			return nil, nil, fmt.Errorf("create portal metadata dir %q: %w", portalAlias, mkErr)
		}
	case statErr != nil:
		_ = portalsRoot.Close()
		return nil, nil, classifyRead(portalAlias, statErr)
	case info.Mode()&fs.ModeSymlink != 0:
		_ = portalsRoot.Close()
		return nil, nil, &FileReadError{Name: portalAlias, Kind: FileReadSymlink}
	case !info.IsDir():
		_ = portalsRoot.Close()
		return nil, nil, &FileReadError{Name: portalAlias, Kind: FileReadNotDirectory}
	}

	portalMetaRoot, err := portalsRoot.OpenRoot(portalAlias)
	if err != nil {
		_ = portalsRoot.Close()
		return nil, nil, classifyRead(portalAlias, err)
	}
	closeAll := func() error {
		return errors.Join(portalMetaRoot.Close(), portalsRoot.Close())
	}
	return portalMetaRoot, closeAll, nil
}

func readCachedKnowledgeCard(metaRoot *os.Root, expectedHash string) (schemas.KnowledgeCard, bool) {
	raw, err := ReadBoundedNestedFile(metaRoot, schemas.KnowledgeCardFileName, maxKnowledgeCardBytes)
	if err != nil {
		return schemas.KnowledgeCard{}, false
	}
	var existing schemas.KnowledgeCard
	if err := json.Unmarshal(raw, &existing); err != nil {
		return schemas.KnowledgeCard{}, false
	}
	if existing.SchemaVersion != schemas.KnowledgeCardSchemaVersion || existing.ConfigFilesHash != expectedHash {
		return schemas.KnowledgeCard{}, false
	}
	return existing, true
}

func isSingleLocalSegment(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if !filepath.IsLocal(name) || strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, '\x00') {
		return false
	}
	return true
}
