// Command conformance replays a frozen conformance suite against the Go implementation.
//
// Boundary: tool. It reads the frozen suites and the approvals file and writes nothing.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	exitFailure         = 1
	versionBasic        = 1
	generatorBasic      = "1"
	versionStructured   = 2
	generatorStructured = "2"
	expectedParent      = "a956e0c8a413919cd0be3099eaec83e2b100b9fc"
	expectedLockfile    = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
	conformanceRoot     = "testdata/conformance"
	approvalsPath       = "port/decisions/d28_approvals.json"
	kindValue           = "value"
	kindIssues          = "issues"
	kindError           = "error"
	maxSchemaName       = 128
)

var (
	suiteIDPattern = regexp.MustCompile(`^[a-z0-9-]+$`)
	caseIDPattern  = regexp.MustCompile(`^[a-z0-9-]+$`)
	shaPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	schemaPattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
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

// legacyCase is the case document of a version 1 suite.
type legacyCase struct {
	ID       string `json:"id"`
	Content  string `json:"content"`
	Expected struct {
		Kind     string   `json:"kind"`
		Value    []string `json:"value"`
		Category string   `json:"category"`
	} `json:"expected"`
}

type input struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
}

type issue struct {
	Path []any  `json:"path"`
	Code string `json:"code"`
}

// outcome is the result of decoding one input: a value, an ordered issue list or an error category.
type outcome struct {
	Kind     string  `json:"kind"`
	Value    any     `json:"value,omitempty"`
	Issues   []issue `json:"issues,omitempty"`
	Category string  `json:"category,omitempty"`
}

type suiteCase struct {
	ID        string   `json:"id"`
	Schema    string   `json:"schema"`
	Input     input    `json:"input"`
	Reference outcome  `json:"reference"`
	Go        *outcome `json:"go,omitempty"`
	SHA256    string   `json:"-"`
}

type suite struct {
	Directory  string
	Name       string
	Version    int
	Generation string
	Reference  reference
	Cases      []suiteCase
}

// Subject replays one case against the Go implementation. The boolean is false when the schema is not ported yet.
type Subject func(suiteCase) (outcome, bool)

type replayResult struct {
	Cases    int
	Unported int
	Pending  []string
}

type approvalFile struct {
	Approvals []struct {
		Suite string `json:"suite"`
		Case  string `json:"case"`
	} `json:"approvals"`
}

func main() {
	approvals, err := loadApprovals(approvalsPath)
	if err != nil {
		fail(err)
	}
	registry := subjects()
	args := os.Args[1:]
	receipt := false
	if len(args) > 0 && args[0] == "--receipt" {
		receipt = true
		args = args[1:]
	}
	switch {
	case receipt:
		err = runReceipt(args, approvals, registry)
	case len(args) > 1:
		err = errors.New("accepts one suite directory")
	case len(args) == 1:
		err = replayOne(args[0], approvals, registry, os.Stdout)
	default:
		err = replayAll(conformanceRoot, approvals, registry, os.Stdout)
		if err == nil {
			err = replayRequired(conformanceRoot, approvals, registry, os.Stdout)
		}
	}
	if err != nil {
		fail(err)
	}
}

func runReceipt(args []string, approvals map[string]bool, registry map[string]Subject) error {
	if len(args) > 1 {
		return errors.New("--receipt accepts one core-l1 suite directory")
	}
	directory := conformanceRoot + "/" + coreL1Suite
	if len(args) == 1 {
		directory = args[0]
	}
	return replayCoreL1Receipt(directory, approvals, registry, os.Stdout)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(exitFailure)
}

// replayAll replays every published suite under root and fails when a published suite has no subject.
func replayAll(root string, approvals map[string]bool, registry map[string]Subject, out io.Writer) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		directory := filepath.Join(root, entry.Name())
		if entry.Name() == coreL1Suite {
			continue
		}
		if _, err := os.Stat(filepath.Join(directory, "suite.json")); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := replayOne(directory, approvals, registry, out); err != nil {
			return err
		}
	}
	return nil
}

func replayOne(directory string, approvals map[string]bool, registry map[string]Subject, out io.Writer) error {
	return replayOneWithReceipt(directory, approvals, registry, out, nil)
}

func replayOneWithReceipt(
	directory string, approvals map[string]bool, registry map[string]Subject, out io.Writer,
	receipt *coreL1Receipt,
) error {
	loaded, err := LoadSuite(directory)
	if err != nil {
		return err
	}
	if loaded.Name != filepath.Base(directory) {
		return fmt.Errorf("suite %s does not match its directory %s", loaded.Name, filepath.Base(directory))
	}
	if receipt != nil && loaded.Name != coreL1Suite {
		return errors.New("--receipt requires the core-l1 suite")
	}
	subject, ok := registry[loaded.Name]
	if !ok {
		return fmt.Errorf("no subject registered for suite %s", loaded.Name)
	}
	if loaded.Name == coreL1Suite {
		return replayCoreL1Loaded(loaded, subject, approvals, out, receipt)
	}
	result, err := Replay(loaded, subject, approvals)
	if err != nil {
		return fmt.Errorf("suite %s: %w", loaded.Name, err)
	}
	for _, line := range result.Pending {
		if _, err = fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	summary := "conformance %s: ok (%d cases, %d unported)\n"
	_, err = fmt.Fprintf(out, summary, loaded.Name, result.Cases, result.Unported)
	return err
}

// loadApprovals reads the D28 approvals, keyed by suite and case ID.
func loadApprovals(path string) (map[string]bool, error) {
	// #nosec G304 -- The approvals path is fixed under the repository root.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file approvalFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return nil, err
	}
	approved := map[string]bool{}
	for _, item := range file.Approvals {
		if !suiteIDPattern.MatchString(item.Suite) || !caseIDPattern.MatchString(item.Case) {
			return nil, fmt.Errorf("invalid approval %s/%s", item.Suite, item.Case)
		}
		approved[item.Suite+"/"+item.Case] = true
	}
	return approved, nil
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

func supportedVersion(version int, generator string) bool {
	return (version == versionBasic && generator == generatorBasic) ||
		(version == versionStructured && generator == generatorStructured)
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
	if !supportedVersion(selection.SchemaVersion, selection.GeneratorVersion) {
		return suiteSelection{}, errors.New("unsupported suite version")
	}
	if !shaPattern.MatchString(selection.Generation) {
		return suiteSelection{}, errors.New("invalid generation digest")
	}
	if selection.Suite != filepath.Base(directory) {
		return suiteSelection{}, errors.New("selector names another suite")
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
	if manifest.Suite != selection.Suite {
		return generationManifest{}, errors.New("generation belongs to another suite")
	}
	if manifest.SchemaVersion != selection.SchemaVersion || manifest.GeneratorVersion != selection.GeneratorVersion {
		return generationManifest{}, errors.New("generation version differs from the selector")
	}
	return manifest, nil
}

func loadCases(directory string, selection suiteSelection, manifest generationManifest) (suite, error) {
	generationDir := filepath.Join(directory, "generations", selection.Generation)
	loaded := suite{
		Directory: directory, Name: manifest.Suite, Version: manifest.SchemaVersion,
		Generation: selection.Generation, Reference: manifest.Reference,
	}
	seen := map[string]bool{}
	for _, entry := range manifest.Cases {
		if seen[entry.ID] {
			return suite{}, fmt.Errorf("duplicate case %s", entry.ID)
		}
		seen[entry.ID] = true
		item, err := loadCase(generationDir, entry, manifest.SchemaVersion)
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
	if !supportedVersion(manifest.SchemaVersion, manifest.GeneratorVersion) {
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

func loadCase(directory string, entry caseEntry, version int) (suiteCase, error) {
	expectedFile := filepath.ToSlash(filepath.Join("cases", entry.ID+".json"))
	if !caseIDPattern.MatchString(entry.ID) || entry.File != expectedFile {
		return suiteCase{}, fmt.Errorf("invalid case path %s", entry.File)
	}
	data, err := readContained(directory, entry.File)
	if err != nil {
		return suiteCase{}, err
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != entry.SHA256 {
		return suiteCase{}, fmt.Errorf("case %s digest mismatch", entry.ID)
	}
	item, err := decodeCase(data, version)
	if err != nil {
		return suiteCase{}, fmt.Errorf("case %s: %w", entry.ID, err)
	}
	if item.ID != entry.ID {
		return suiteCase{}, fmt.Errorf("case %s id mismatch", entry.ID)
	}
	item.SHA256 = entry.SHA256
	return item, nil
}

func decodeCase(data []byte, version int) (suiteCase, error) {
	if version == versionBasic {
		return decodeLegacyCase(data)
	}
	var item suiteCase
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&item); err != nil {
		return suiteCase{}, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return suiteCase{}, errors.New("case file holds more than one JSON document")
	}
	if err := checkOutcomeMembers(data); err != nil {
		return suiteCase{}, err
	}
	if item.Schema == "" || len(item.Schema) > maxSchemaName || !schemaPattern.MatchString(item.Schema) {
		return suiteCase{}, errors.New("invalid schema name")
	}
	switch item.Input.Kind {
	case "toml", "yaml", "json", "text":
	default:
		return suiteCase{}, fmt.Errorf("invalid input kind %q", item.Input.Kind)
	}
	if err := validateOutcome(item.Reference); err != nil {
		return suiteCase{}, fmt.Errorf("reference: %w", err)
	}
	if item.Go != nil {
		if err := validateOutcome(*item.Go); err != nil {
			return suiteCase{}, fmt.Errorf("go: %w", err)
		}
	}
	return item, nil
}

// checkOutcomeMembers requires the members that each outcome kind needs. A value outcome names its value, which
// may be null, and an issues outcome names a list, which may be empty.
func checkOutcomeMembers(data []byte) error {
	var document struct {
		Reference map[string]json.RawMessage `json:"reference"`
		Go        map[string]json.RawMessage `json:"go"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return err
	}
	named := []struct {
		name    string
		members map[string]json.RawMessage
	}{{"reference", document.Reference}, {"go", document.Go}}
	for _, item := range named {
		if item.members == nil {
			continue
		}
		if err := requireOutcomeMembers(item.members); err != nil {
			return fmt.Errorf("%s: %w", item.name, err)
		}
	}
	return nil
}

func requireOutcomeMembers(members map[string]json.RawMessage) error {
	// Decode the kind first, so a JSON escape such as "\u0076alue" selects the same member check as the plain
	// spelling. A missing or non-string kind is rejected here or by validateOutcome.
	var kind string
	if raw, ok := members["kind"]; ok {
		if err := json.Unmarshal(raw, &kind); err != nil {
			return fmt.Errorf("outcome kind: %w", err)
		}
	}
	switch kind {
	case kindValue:
		if _, ok := members["value"]; !ok {
			return errors.New("value outcome has no value member")
		}
	case kindIssues:
		if !bytes.HasPrefix(bytes.TrimSpace(members["issues"]), []byte("[")) {
			return errors.New("issues outcome has no issue list")
		}
	}
	return nil
}

func decodeLegacyCase(data []byte) (suiteCase, error) {
	var item legacyCase
	if err := json.Unmarshal(data, &item); err != nil {
		return suiteCase{}, err
	}
	converted := suiteCase{ID: item.ID, Input: input{Kind: "text", Content: item.Content}}
	switch item.Expected.Kind {
	case kindValue:
		values := item.Expected.Value
		if values == nil {
			values = []string{}
		}
		converted.Reference = outcome{Kind: kindValue, Value: values}
	case kindError:
		converted.Reference = outcome{Kind: kindError, Category: item.Expected.Category}
	default:
		return suiteCase{}, errors.New("invalid expected kind")
	}
	return converted, nil
}

func validateOutcome(item outcome) error {
	switch item.Kind {
	case kindValue:
		return nil
	case kindIssues:
		for _, entry := range item.Issues {
			if strings.TrimSpace(entry.Code) == "" {
				return errors.New("issue without a code")
			}
			for _, segment := range entry.Path {
				if err := validatePathSegment(segment); err != nil {
					return err
				}
			}
		}
		return nil
	case kindError:
		if strings.TrimSpace(item.Category) == "" {
			return errors.New("error without a category")
		}
		return nil
	default:
		return fmt.Errorf("invalid expectation kind %q", item.Kind)
	}
}

func validatePathSegment(segment any) error {
	switch value := segment.(type) {
	case string:
		return nil
	case json.Number:
		if strings.ContainsAny(value.String(), ".eE-") {
			return errors.New("issue path index is not a non-negative integer")
		}
		return nil
	default:
		return errors.New("issue path segment is neither a string nor an integer")
	}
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

// Replay compares every case against the Go subject. A case with a Go outcome records a D28 divergence.
func Replay(loaded suite, subject Subject, approvals map[string]bool) (replayResult, error) {
	result := replayResult{Cases: len(loaded.Cases)}
	for _, item := range loaded.Cases {
		got, ported := subject(item)
		if !ported {
			result.Unported++
			continue
		}
		want := item.Reference
		if item.Go != nil {
			want = *item.Go
			key := loaded.Name + "/" + item.ID
			if !approvals[key] {
				result.Pending = append(result.Pending, "pending D28: "+key)
			}
		}
		if describe(want) != describe(got) {
			return result, fmt.Errorf("case %s mismatch: got %s want %s", item.ID, describe(got), describe(want))
		}
	}
	return result, nil
}

// describe renders an outcome in one canonical form. Maps sort their keys and numbers keep their text.
func describe(item outcome) string {
	switch item.Kind {
	case kindValue:
		return kindValue + ":" + canonical(item.Value)
	case kindIssues:
		return kindIssues + ":" + canonical(item.Issues)
	case kindError:
		return kindError + ":" + item.Category
	default:
		return "invalid:" + item.Kind
	}
}

func canonical(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "unencodable:" + err.Error()
	}
	return string(data)
}
