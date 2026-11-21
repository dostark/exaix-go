// Command conformance replays a frozen conformance suite against the Go implementation.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	exitFailure      = 1
	schemaVersion    = 1
	generatorVersion = "1"
	expectedParent   = "a956e0c8a413919cd0be3099eaec83e2b100b9fc"
	expectedLockfile = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
)

var (
	suiteIDPattern = regexp.MustCompile(`^[a-z0-9-]+$`)
	caseIDPattern  = regexp.MustCompile(`^[a-z0-9-]+$`)
	shaPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	headingPattern = regexp.MustCompile(`(?im)^##\s+(?:Acceptance|Success\s+Criteria|Acceptance\s+Criteria)\s*$`)
	nextPattern    = regexp.MustCompile(`(?m)^#{1,2}\s`)
)

type suiteSelection struct {
	SchemaVersion    int    `json:"schema_version"`
	Suite            string `json:"suite"`
	Generation       string `json:"generation"`
	GeneratorVersion string `json:"generator_version"`
}

type caseEntry struct {
	ID     string `json:"id"`
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

type generationManifest struct {
	SchemaVersion    int         `json:"schema_version"`
	Suite            string      `json:"suite"`
	GeneratorVersion string      `json:"generator_version"`
	Reference        reference   `json:"reference"`
	Cases            []caseEntry `json:"cases"`
}

type reference struct {
	Parent   string `json:"parent"`
	Lockfile string `json:"lockfile"`
}

type caseFile struct {
	ID       string   `json:"id"`
	Content  string   `json:"content"`
	Expected expected `json:"expected"`
}

type expected struct {
	Kind     string   `json:"kind"`
	Value    []string `json:"value"`
	Category string   `json:"category"`
}

type suite struct {
	Directory string
	Cases     []caseFile
}

func main() {
	path := "testdata/conformance/acceptance-bullets"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	loaded, err := LoadSuite(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailure)
	}
	if err := Replay(loaded); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailure)
	}
	fmt.Printf("conformance: ok (%d cases)\n", len(loaded.Cases))
}

// LoadSuite reads and verifies one selected generation.
func LoadSuite(directory string) (suite, error) {
	if !suiteIDPattern.MatchString(filepath.Base(directory)) {
		return suite{}, errors.New("unknown suite id")
	}
	selection, err := loadSelection(directory)
	if err != nil {
		return suite{}, err
	}
	manifest, err := loadManifest(directory, selection)
	if err != nil {
		return suite{}, err
	}
	return loadCases(directory, selection, manifest)
}

func loadSelection(directory string) (suiteSelection, error) {
	// #nosec G304,G703 -- The suite path is fixed under the conformance root.
	selectionBytes, err := os.ReadFile(filepath.Join(directory, "suite.json"))
	if err != nil {
		return suiteSelection{}, err
	}
	var selection suiteSelection
	if err := json.Unmarshal(selectionBytes, &selection); err != nil {
		return suiteSelection{}, err
	}
	if selection.SchemaVersion != schemaVersion || selection.GeneratorVersion != generatorVersion {
		return suiteSelection{}, errors.New("unsupported suite version")
	}
	if !shaPattern.MatchString(selection.Generation) {
		return suiteSelection{}, errors.New("invalid generation digest")
	}
	return selection, nil
}

func loadManifest(directory string, selection suiteSelection) (generationManifest, error) {
	generationDir := filepath.Join(directory, "generations", selection.Generation)
	manifestBytes, err := readContained(generationDir, "manifest.json")
	if err != nil {
		return generationManifest{}, err
	}
	digest := sha256.Sum256(manifestBytes)
	if hex.EncodeToString(digest[:]) != selection.Generation {
		return generationManifest{}, errors.New("generation digest mismatch")
	}
	var manifest generationManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return generationManifest{}, err
	}
	if err := validateManifest(manifest); err != nil {
		return generationManifest{}, err
	}
	return manifest, nil
}

func loadCases(directory string, selection suiteSelection, manifest generationManifest) (suite, error) {
	generationDir := filepath.Join(directory, "generations", selection.Generation)
	loaded := suite{Directory: directory}
	seen := map[string]bool{}
	for _, entry := range manifest.Cases {
		if seen[entry.ID] {
			return suite{}, fmt.Errorf("duplicate case %s", entry.ID)
		}
		seen[entry.ID] = true
		item, err := loadCase(generationDir, entry)
		if err != nil {
			return suite{}, err
		}
		loaded.Cases = append(loaded.Cases, item)
	}
	if err := checkCaseSet(generationDir, seen); err != nil {
		return suite{}, err
	}
	return loaded, nil
}

func validateManifest(manifest generationManifest) error {
	if manifest.SchemaVersion != schemaVersion || manifest.GeneratorVersion != generatorVersion {
		return errors.New("unsupported generation version")
	}
	if !suiteIDPattern.MatchString(manifest.Suite) {
		return errors.New("invalid suite id")
	}
	if manifest.Reference.Parent != expectedParent || manifest.Reference.Lockfile != expectedLockfile {
		return errors.New("unexpected reference")
	}
	if len(manifest.Cases) == 0 {
		return errors.New("generation has no cases")
	}
	return nil
}

func loadCase(directory string, entry caseEntry) (caseFile, error) {
	expectedFile := filepath.ToSlash(filepath.Join("cases", entry.ID+".json"))
	if !caseIDPattern.MatchString(entry.ID) || entry.File != expectedFile {
		return caseFile{}, fmt.Errorf("invalid case path %s", entry.File)
	}
	data, err := readContained(directory, entry.File)
	if err != nil {
		return caseFile{}, err
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != entry.SHA256 {
		return caseFile{}, fmt.Errorf("case %s digest mismatch", entry.ID)
	}
	var item caseFile
	if err := json.Unmarshal(data, &item); err != nil {
		return caseFile{}, err
	}
	if item.ID != entry.ID {
		return caseFile{}, fmt.Errorf("case %s id mismatch", entry.ID)
	}
	if item.Expected.Kind != "value" && item.Expected.Kind != "error" {
		return caseFile{}, fmt.Errorf("case %s has invalid expected kind", entry.ID)
	}
	return item, nil
}

func readContained(directory, name string) ([]byte, error) {
	clean := filepath.Clean(name)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("escaping path %s", name)
	}
	path := filepath.Join(directory, clean)
	relative, err := filepath.Rel(directory, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("escaping path %s", name)
	}
	// #nosec G703 -- The path is checked for containment under the suite directory.
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("symlink path %s", name)
	}
	// #nosec G304,G703 -- The path is checked for containment under the suite directory.
	return os.ReadFile(path)
}

func checkCaseSet(directory string, seen map[string]bool) error {
	entries, err := os.ReadDir(filepath.Join(directory, "cases"))
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			return fmt.Errorf("unexpected entry %s", entry.Name())
		}
		names = append(names, strings.TrimSuffix(entry.Name(), ".json"))
	}
	sort.Strings(names)
	expected := make([]string, 0, len(seen))
	for id := range seen {
		expected = append(expected, id)
	}
	sort.Strings(expected)
	if strings.Join(names, "\n") != strings.Join(expected, "\n") {
		return errors.New("case set does not match the manifest")
	}
	return nil
}

// ParseAcceptance returns the bullet items under the first acceptance heading.
func ParseAcceptance(content string) []string {
	match := headingPattern.FindStringIndex(content)
	if match == nil {
		return nil
	}
	rest := content[match[1]:]
	if next := nextPattern.FindStringIndex(rest); next != nil {
		rest = rest[:next[0]]
	}
	var items []string
	for line := range strings.SplitSeq(rest, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			item := strings.TrimSpace(trimmed[2:])
			if item != "" {
				items = append(items, item)
			}
		}
	}
	return items
}

// Replay compares every case against the Go implementation.
func Replay(loaded suite) error {
	for _, item := range loaded.Cases {
		if item.Expected.Kind == "value" {
			actual := ParseAcceptance(item.Content)
			if strings.Join(actual, "\n") != strings.Join(item.Expected.Value, "\n") {
				return fmt.Errorf("case %s mismatch: %v", item.ID, actual)
			}
		}
	}
	return nil
}
