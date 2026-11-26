//layercheck:host-test reads and copies the frozen reference fixtures in temporary directories

package l1_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	referenceDir        = "testdata/reference"
	referenceInputName  = "exa.config.toml"
	journalCaseID       = "journal-chained-rows"
	processCaseID       = "process-request-outcomes"
	journalInputName    = "input.json"
	minJournalRows      = 2
	referenceObsName    = "observation.json"
	referenceManifest   = "manifest.json"
	referenceCasesFile  = "core_l1_cases.json"
	referenceSchemaV    = 1
	referenceParentSHA  = "a956e0c8a413919cd0be3099eaec83e2b100b9fc"
	referenceInvalidKey = "system.log_level"
	referenceInvalidTag = "invalid_value"
)

// referenceCase holds the values the case author chose before the pinned service ran.
type referenceCase struct {
	id    string
	root  string
	level string
	valid bool
}

func authoredReferenceCases() []referenceCase {
	return []referenceCase{
		{id: "config-explicit-root", root: "workspace", level: "debug", valid: true},
		{id: "config-explicit-root-alternate", root: "nested/alternate", level: "warn", valid: true},
		{id: "config-invalid-field", root: "workspace", level: "verbose"},
	}
}

type referenceIssue struct {
	Path string `json:"path"`
	Code string `json:"code"`
}

type referenceObservation struct {
	ID           string           `json:"id"`
	Outcome      string           `json:"outcome"`
	AuthoredRoot string           `json:"authored_root"`
	LogLevel     *string          `json:"log_level"`
	ResolvedRoot *string          `json:"resolved_root"`
	Issues       []referenceIssue `json:"issues"`
}

type referenceManifestCase struct {
	ID                string `json:"id"`
	InputSHA256       string `json:"input_sha256"`
	ObservationSHA256 string `json:"observation_sha256"`
}

type referenceManifestFile struct {
	SchemaVersion   int                     `json:"schema_version"`
	ReferenceParent string                  `json:"reference_parent"`
	Cases           []referenceManifestCase `json:"cases"`
}

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func dirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	slices.Sort(names)
	return names, nil
}

func loadReferenceManifest(dir string) (referenceManifestFile, error) {
	var manifest referenceManifestFile
	raw, err := os.ReadFile(filepath.Join(dir, referenceManifest))
	if err != nil {
		return manifest, err
	}
	if err := decodeStrict(raw, &manifest); err != nil {
		return manifest, fmt.Errorf("manifest: %w", err)
	}
	if manifest.SchemaVersion != referenceSchemaV || manifest.ReferenceParent != referenceParentSHA {
		return manifest, errors.New("manifest: wrong schema version or reference parent")
	}
	return manifest, nil
}

// inputFileFor names the input file of a case.
func inputFileFor(id string) string {
	if strings.HasPrefix(id, "config-") {
		return referenceInputName
	}
	return journalInputName
}

// loaderCaseIDs lists the blueprint and context cases that the recorder authors. The replay tests compare them.
func loaderCaseIDs() []string {
	return []string{
		"blueprint-yaml-optional", "blueprint-yaml-configured-model", "blueprint-yaml-explicit",
		"blueprint-plain-markdown", "blueprint-retired-toml", "blueprint-yaml-date-created",
		"blueprint-unknown-fields", "blueprint-invalid-frontmatter", "blueprint-invalid-yaml",
		"blueprint-empty-frontmatter", "blueprint-crlf-is-plain", "blueprint-frontmatter-list",
		"blueprint-frontmatter-blank", "blueprint-missing-role",
		"context-budget-and-order", "context-drop-largest", "context-drop-oldest", "context-truncate-each",
		"context-truncate-each-partial", "context-truncate-each-insufficient", "context-truncate-each-exact-100",
		"context-exact-fit", "context-per-file-cap",
		"context-fractional-margin", "context-local-agent", "context-unicode-estimate", "context-missing-and-empty",
	}
}

// verifyReferenceFiles checks the exact file set and the digest of every file of one case.
func verifyReferenceFiles(dir string, entry referenceManifestCase) (inputBytes, observationBytes []byte, err error) {
	caseDir := filepath.Join(dir, entry.ID)
	names, err := dirNames(caseDir)
	if err != nil {
		return nil, nil, err
	}
	if !slices.Equal(names, []string{inputFileFor(entry.ID), referenceObsName}) {
		return nil, nil, fmt.Errorf("%s: unexpected file set %v", entry.ID, names)
	}
	if inputBytes, observationBytes, err = readCaseFiles(caseDir, entry.ID); err != nil {
		return nil, nil, err
	}
	if digestOf(inputBytes) != entry.InputSHA256 || digestOf(observationBytes) != entry.ObservationSHA256 {
		return nil, nil, fmt.Errorf("%s: digest mismatch", entry.ID)
	}
	return inputBytes, observationBytes, nil
}

func verifyInvalidObservation(authored referenceCase, got referenceObservation) error {
	issues := []referenceIssue{{Path: referenceInvalidKey, Code: referenceInvalidTag}}
	unexpected := got.LogLevel != nil || got.ResolvedRoot != nil || !slices.Equal(got.Issues, issues)
	if got.Outcome != "invalid" || unexpected {
		return fmt.Errorf("%s: invalid observation differs", authored.id)
	}
	return nil
}

func verifyValidObservation(authored referenceCase, got referenceObservation) error {
	if got.Outcome != "valid" || len(got.Issues) != 0 || got.LogLevel == nil || *got.LogLevel != authored.level ||
		got.ResolvedRoot == nil || *got.ResolvedRoot != authored.root {
		return fmt.Errorf("%s: valid observation differs", authored.id)
	}
	return nil
}

// verifyReferenceValues compares one case with the values its author chose.
func verifyReferenceValues(authored referenceCase, input, observed []byte) error {
	var got referenceObservation
	if err := decodeStrict(observed, &got); err != nil {
		return fmt.Errorf("%s: %w", authored.id, err)
	}
	wantInput := fmt.Sprintf("[system]\nroot = %q\nlog_level = %q\n", authored.root, authored.level)
	if got.ID != authored.id || got.AuthoredRoot != authored.root || string(input) != wantInput {
		return fmt.Errorf("%s: identity or authored input differs", authored.id)
	}
	if !authored.valid {
		return verifyInvalidObservation(authored, got)
	}
	return verifyValidObservation(authored, got)
}

// verifyReference checks the manifest, the exact file set, every digest and every authored value.
func verifyReference(dir string) error {
	manifest, err := loadReferenceManifest(dir)
	if err != nil {
		return err
	}
	authored := authoredReferenceCases()
	want := append([]string{referenceManifest, referenceCasesFile, journalCaseID, processCaseID}, loaderCaseIDs()...)
	for _, entry := range authored {
		want = append(want, entry.id)
	}
	slices.Sort(want)
	names, err := dirNames(dir)
	if err != nil {
		return err
	}
	if !slices.Equal(names, want) {
		return fmt.Errorf("unexpected top-level entries %v", names)
	}
	if len(manifest.Cases) != len(authored)+2+len(loaderCaseIDs()) {
		return errors.New("manifest lists another case set")
	}
	for index, entry := range manifest.Cases[:len(authored)] {
		if entry.ID != authored[index].id {
			return fmt.Errorf("manifest case %d is %q, want %q", index, entry.ID, authored[index].id)
		}
		input, observed, err := verifyReferenceFiles(dir, entry)
		if err != nil {
			return err
		}
		if err := verifyReferenceValues(authored[index], input, observed); err != nil {
			return err
		}
	}
	if err := verifyJournalCase(dir, manifest.Cases[len(authored)]); err != nil {
		return err
	}
	loaderEnd := len(authored) + 1 + len(loaderCaseIDs())
	if err := verifyLoaderCases(dir, manifest.Cases[len(authored)+1:loaderEnd]); err != nil {
		return err
	}
	return verifyProcessCase(dir, manifest.Cases[loaderEnd])
}

// verifyLoaderCases checks the case set, the file sets and the digests of the blueprint and context cases.
// The replay tests compare their values.
func verifyLoaderCases(dir string, entries []referenceManifestCase) error {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	if !slices.Equal(sortedStrings(ids), sortedStrings(loaderCaseIDs())) {
		return fmt.Errorf("manifest lists the loader cases %v", ids)
	}
	for _, entry := range entries {
		input, observed, err := verifyReferenceFiles(dir, entry)
		if err != nil {
			return err
		}
		for name, data := range map[string][]byte{journalInputName: input, referenceObsName: observed} {
			var decoded struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(data, &decoded); err != nil {
				return fmt.Errorf("%s/%s: %w", entry.ID, name, err)
			}
			if name == journalInputName && decoded.ID != entry.ID {
				return fmt.Errorf("%s: the input names the case %q", entry.ID, decoded.ID)
			}
		}
	}
	return nil
}

func sortedStrings(items []string) []string {
	out := slices.Clone(items)
	slices.Sort(out)
	return out
}

// verifyJournalCase checks the digests, the pairing of inputs with rows and the hash links of the journal case.
func verifyJournalCase(dir string, entry referenceManifestCase) error {
	if entry.ID != journalCaseID {
		return fmt.Errorf("manifest case %q, want %q", entry.ID, journalCaseID)
	}
	input, observed, err := verifyReferenceFiles(dir, entry)
	if err != nil {
		return err
	}
	var inputs struct {
		Entries []pinnedEntry `json:"entries"`
	}
	var rows struct {
		Rows []l1.JournalActivity `json:"rows"`
	}
	if err := decodeStrict(input, &inputs); err != nil {
		return fmt.Errorf("%s input: %w", entry.ID, err)
	}
	if err := decodeStrict(observed, &rows); err != nil {
		return fmt.Errorf("%s observation: %w", entry.ID, err)
	}
	if len(inputs.Entries) < minJournalRows || len(inputs.Entries) != len(rows.Rows) {
		return fmt.Errorf("%s: %d inputs and %d rows", entry.ID, len(inputs.Entries), len(rows.Rows))
	}
	prev := ""
	for index, row := range rows.Rows {
		if row.ID != inputs.Entries[index].ID || row.Payload != inputs.Entries[index].Payload || row.PrevHash != prev {
			return fmt.Errorf("%s: row %d does not follow its input and the previous row", entry.ID, index)
		}
		prev = row.RowHash
	}
	return nil
}

func copyReference(t *testing.T) string {
	t.Helper()
	target := filepath.Join(t.TempDir(), "reference")
	err := filepath.WalkDir(referenceDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(referenceDir, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if entry.IsDir() {
			return os.MkdirAll(destination, 0o700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func TestReferenceManifestMatchesFixtures(t *testing.T) {
	if err := verifyReference(referenceDir); err != nil {
		t.Fatal(err)
	}
	levels := map[string]bool{}
	for _, entry := range authoredReferenceCases() {
		if !entry.valid {
			continue
		}
		observed, err := os.ReadFile(filepath.Join(referenceDir, entry.id, referenceObsName))
		if err != nil {
			t.Fatal(err)
		}
		var got referenceObservation
		if err := json.Unmarshal(observed, &got); err != nil || got.LogLevel == nil {
			t.Fatalf("%s: unreadable observation: %v", entry.id, err)
		}
		levels[*got.LogLevel] = true
	}
	if len(levels) < 2 {
		t.Errorf("the valid cases resolve to one log level: %v", levels)
	}
}

func replaceIn(path, old, replacement string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), old) {
		return fmt.Errorf("%s does not contain %q", path, old)
	}
	return os.WriteFile(path, []byte(strings.Replace(string(data), old, replacement, 1)), 0o600)
}

func readCaseFiles(caseDir, id string) (input, observed []byte, err error) {
	if input, err = os.ReadFile(filepath.Join(caseDir, inputFileFor(id))); err != nil {
		return nil, nil, err
	}
	observed, err = os.ReadFile(filepath.Join(caseDir, referenceObsName))
	return input, observed, err
}

// reseal recomputes every manifest digest so that only value verification can reject a changed file.
func reseal(dir string) error {
	manifest, err := loadReferenceManifest(dir)
	if err != nil {
		return err
	}
	for index, entry := range manifest.Cases {
		input, observed, readErr := readCaseFiles(filepath.Join(dir, entry.ID), entry.ID)
		if readErr != nil {
			return readErr
		}
		manifest.Cases[index].InputSHA256 = digestOf(input)
		manifest.Cases[index].ObservationSHA256 = digestOf(observed)
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, referenceManifest), encoded, 0o600)
}

// edit changes one file and reseals the manifest.
func edit(dir, relative, old, replacement string) error {
	if err := replaceIn(filepath.Join(dir, relative), old, replacement); err != nil {
		return err
	}
	return reseal(dir)
}

func addFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("x"), 0o600)
}

func TestReferenceVerificationRejectsTampering(t *testing.T) {
	obs := referenceObsName
	tests := []struct {
		name   string
		mutate func(dir string) error
	}{
		{"changed input byte without a new digest", func(dir string) error {
			return replaceIn(filepath.Join(dir, "config-explicit-root", referenceInputName), "debug", "info")
		}},
		{"changed authored input with a new digest", func(dir string) error {
			return edit(dir, filepath.Join("config-explicit-root", referenceInputName), "debug", "info")
		}},
		{"changed observed level with a new digest", func(dir string) error {
			return edit(dir, filepath.Join("config-explicit-root-alternate", obs), `"warn"`, `"debug"`)
		}},
		{"changed resolved root with a new digest", func(dir string) error {
			return edit(dir, filepath.Join("config-explicit-root-alternate", obs), `"nested/alternate",
  "issues"`, `"nested",
  "issues"`)
		}},
		{"changed journal payload with a new digest", func(dir string) error {
			return edit(dir, filepath.Join(journalCaseID, obs), `"payload": "{}"`, `"payload": "{ }"`)
		}},
		{"broken journal link with a new digest", func(dir string) error {
			return edit(dir, filepath.Join(journalCaseID, obs), `"prev_hash": "`, `"prev_hash": "0`)
		}},
		{"changed journal input id with a new digest", func(dir string) error {
			return edit(dir, filepath.Join(journalCaseID, journalInputName), "000000000001", "0000000000ff")
		}},
		{"changed blueprint observation without a new digest", func(dir string) error {
			return replaceIn(filepath.Join(dir, "blueprint-yaml-optional", obs), "Sample Agent", "Other Agent")
		}},
		{"extra file in a context case", func(dir string) error {
			return addFile(filepath.Join(dir, "context-drop-oldest", "extra.txt"))
		}},
		{"missing context observation", func(dir string) error {
			return os.Remove(filepath.Join(dir, "context-local-agent", obs))
		}},
		{"unknown loader case directory", func(dir string) error {
			return addFile(filepath.Join(dir, "blueprint-extra", journalInputName))
		}},
		{"changed invalid issue code with a new digest", func(dir string) error {
			return edit(dir, filepath.Join("config-invalid-field", obs), "invalid_value", "other")
		}},
		{"changed manifest digest", func(dir string) error {
			return replaceIn(filepath.Join(dir, referenceManifest), `"input_sha256": "`, `"input_sha256": "0`)
		}},
		{"wrong reference parent", func(dir string) error {
			zeros := strings.Repeat("0", len(referenceParentSHA))
			return replaceIn(filepath.Join(dir, referenceManifest), referenceParentSHA, zeros)
		}},
		{"extra case file", func(dir string) error {
			return addFile(filepath.Join(dir, "config-invalid-field", "extra.txt"))
		}},
		{"extra case directory", func(dir string) error {
			return addFile(filepath.Join(dir, "config-extra", referenceInputName))
		}},
		{"missing case file", func(dir string) error {
			return os.Remove(filepath.Join(dir, "config-invalid-field", obs))
		}},
		{"unknown field in the invalid observation", func(dir string) error {
			return edit(dir, filepath.Join("config-invalid-field", obs), `"issues"`, `"value": "verbose", "issues"`)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := copyReference(t)
			if err := tt.mutate(dir); err != nil {
				t.Fatal(err)
			}
			if err := verifyReference(dir); err == nil {
				t.Fatal("tampered reference passed verification")
			}
		})
	}
}

// verifyProcessCase checks the pinned process case and its normalized request and observation.
func verifyProcessCase(dir string, entry referenceManifestCase) error {
	if entry.ID != processCaseID {
		return fmt.Errorf("manifest case %q, want %q", entry.ID, processCaseID)
	}
	input, observed, err := verifyReferenceFiles(dir, entry)
	if err != nil {
		return err
	}
	var spec struct {
		ID          string   `json:"id"`
		Executable  string   `json:"executable"`
		Args        []string `json:"args"`
		Cwd         string   `json:"cwd"`
		Environment []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"environment"`
		MaxOutputBytes int `json:"maxOutputBytes"`
		TimeoutMs      int `json:"timeoutMs"`
	}
	var observation processReferenceObservation
	if err := decodeStrict(input, &spec); err != nil {
		return fmt.Errorf("%s input: %w", entry.ID, err)
	}
	if err := decodeStrict(observed, &observation); err != nil {
		return fmt.Errorf("%s observation: %w", entry.ID, err)
	}
	keys := make([]string, len(spec.Environment))
	for index, item := range spec.Environment {
		keys[index] = item.Key
	}
	slices.Sort(keys)
	if spec.ID != processCaseID || observation.ID != processCaseID || spec.Executable == "" || spec.Cwd == "" {
		return fmt.Errorf("%s: identity differs", entry.ID)
	}
	if !processRequestMatches(spec.Args, spec.Cwd, keys, observation) {
		return fmt.Errorf("%s: request and observation differ", entry.ID)
	}
	if !processOutcomeBounded(observation, spec.MaxOutputBytes) {
		return fmt.Errorf("%s: bounded outcome differs", entry.ID)
	}
	return nil
}

func processRequestMatches(argv []string, cwd string, keys []string, observation processReferenceObservation) bool {
	return slices.Equal(argv, observation.Argv) && cwd == observation.Cwd &&
		slices.Equal(keys, observation.EnvironmentKeys)
}

func processOutcomeBounded(observation processReferenceObservation, maxBytes int) bool {
	return observation.Category == "failed" && observation.ExitCode != 0 &&
		len(observation.Stdout) <= maxBytes && len(observation.Stderr) <= maxBytes
}

type processReferenceObservation struct {
	ID              string   `json:"id"`
	Argv            []string `json:"argv"`
	Cwd             string   `json:"cwd"`
	EnvironmentKeys []string `json:"environment_keys"`
	Stdout          string   `json:"stdout"`
	Stderr          string   `json:"stderr"`
	ExitCode        int      `json:"exit_code"`
	Category        string   `json:"category"`
}
