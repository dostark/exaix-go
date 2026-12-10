package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Export problems that VerifyExport reports.
const (
	ExportDigestMismatch = "digest_mismatch"
	ExportExtraFile      = "extra_file"
	ExportMissingFile    = "missing_file"
	ExportExecutable     = "executable"
	ExportForbiddenFile  = "forbidden_file"
	ExportManifestDigest = "export_digest"
)

// maxExportManifestBytes bounds the manifest that ReadExportManifest decodes.
const maxExportManifestBytes = 1 << 20

func forbiddenExportExtensions() []string { return []string{".ts", ".js", ".sh"} }

// ExportManifest lists every file of a data-only scenario export with its digest.
type ExportManifest struct {
	SchemaVersion int             `json:"schema_version"`
	Reference     string          `json:"reference"`
	Selection     ExportSelection `json:"selection"`
	Cases         []ExportCase    `json:"cases"`
	Portals       []ExportPortal  `json:"portals"`
	Files         []ExportFile    `json:"files"`
	// ExportSHA256 digests the path<TAB>sha256 lines of Files, sorted by path, each line ending in a newline.
	ExportSHA256 string `json:"export_sha256"`
}

// ExportSelection records the catalog rule that chose the exported scenarios.
type ExportSelection struct {
	Profile string `json:"profile"`
	Edition string `json:"edition"`
	Rule    string `json:"rule"`
}

// ExportCase is the expected verdict of one exported scenario.
type ExportCase struct {
	ID      string  `json:"id"`
	Verdict Verdict `json:"verdict"`
}

// ExportPortal records the disposition of one portal that an exported scenario declares.
type ExportPortal struct {
	ScenarioID  string `json:"scenario_id"`
	Alias       string `json:"alias"`
	Disposition string `json:"disposition"`
}

// ExportFile is one exported file, its source path at the pin and its SHA-256 digest.
type ExportFile struct {
	ExportPath string `json:"export_path"`
	SourcePath string `json:"source_path"`
	SHA256     string `json:"sha256"`
}

// ExportError reports the first export file that differs from its manifest.
type ExportError struct {
	Path    string
	Problem string
}

// Error names the file and the problem.
func (e *ExportError) Error() string { return "export " + e.Path + ": " + e.Problem }

// ReadExportManifest decodes an export manifest strictly.
func ReadExportManifest(name string) (ExportManifest, error) {
	file, err := os.Open(filepath.Clean(name))
	if err != nil {
		return ExportManifest{}, fmt.Errorf("open export manifest: %w", err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxExportManifestBytes+1))
	if err != nil {
		return ExportManifest{}, fmt.Errorf("read export manifest: %w", err)
	}
	if len(raw) > maxExportManifestBytes {
		return ExportManifest{}, fmt.Errorf("export manifest exceeds %d bytes", maxExportManifestBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var manifest ExportManifest
	if err := decoder.Decode(&manifest); err != nil {
		return ExportManifest{}, fmt.Errorf("decode export manifest: %w", err)
	}
	return manifest, nil
}

// VerifyExport checks that dir holds exactly the manifest files with their digests, that no file is a symlink,
// executable or script, and that the manifest's export digest covers its file list.
func VerifyExport(dir string, manifest ExportManifest) error {
	want := make(map[string]string, len(manifest.Files))
	for _, file := range manifest.Files {
		if err := checkExportName(file.ExportPath); err != nil {
			return err
		}
		want[file.ExportPath] = file.SHA256
	}
	if exportDigest(manifest.Files) != manifest.ExportSHA256 {
		return &ExportError{Path: ".", Problem: ExportManifestDigest}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open export: %w", err)
	}
	defer func() { _ = root.Close() }()
	seen := map[string]bool{}
	walkErr := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walk export %s: %w", name, err)
		}
		if entry.IsDir() {
			return nil
		}
		seen[name] = true
		return checkExportEntry(root, name, entry, want)
	})
	if walkErr != nil {
		return walkErr
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if !seen[name] {
			return &ExportError{Path: name, Problem: ExportMissingFile}
		}
	}
	return nil
}

func checkExportName(name string) error {
	if !filepath.IsLocal(filepath.FromSlash(name)) || path.Clean(name) != name ||
		slices.Contains(forbiddenExportExtensions(), strings.ToLower(path.Ext(name))) {
		return &ExportError{Path: name, Problem: ExportForbiddenFile}
	}
	return nil
}

func checkExportEntry(root *os.Root, name string, entry fs.DirEntry, want map[string]string) error {
	if !entry.Type().IsRegular() {
		return &ExportError{Path: name, Problem: ExportForbiddenFile}
	}
	if err := checkExportName(name); err != nil {
		return err
	}
	digest, listed := want[name]
	if !listed {
		return &ExportError{Path: name, Problem: ExportExtraFile}
	}
	info, err := entry.Info()
	if err != nil {
		return fmt.Errorf("stat export %s: %w", name, err)
	}
	if info.Mode().Perm()&executableBits != 0 {
		return &ExportError{Path: name, Problem: ExportExecutable}
	}
	actual, err := fileDigest(root, name)
	if err != nil {
		return err
	}
	if actual != digest {
		return &ExportError{Path: name, Problem: ExportDigestMismatch}
	}
	return nil
}

func fileDigest(root *os.Root, name string) (string, error) {
	file, err := root.Open(name)
	if err != nil {
		return "", fmt.Errorf("open export %s: %w", name, err)
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("read export %s: %w", name, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// exportDigest digests the path<TAB>sha256 lines of files, sorted by path.
func exportDigest(files []ExportFile) string {
	lines := make([]string, 0, len(files))
	for _, file := range files {
		lines = append(lines, file.ExportPath+"\t"+file.SHA256+"\n")
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "")))
	return hex.EncodeToString(sum[:])
}
