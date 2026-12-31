package l0

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
)

// correctionsPath holds the Go-owned corrections of frozen request-to-plan-v1 cases (D-261-12).
// It is outside testdata/reference, so the parent recorder and manifest.json do not own it.
const correctionsPath = "testdata/corrections/request_to_plan.json"

//go:embed testdata/corrections/request_to_plan.json
var correctionsFile []byte

// referenceCorrection replaces one field of one frozen case with the Go value and names the reason.
type referenceCorrection struct {
	File      string          `json:"file"`
	Group     string          `json:"group"`
	Index     int             `json:"index"`
	Field     string          `json:"field"`
	Reference json.RawMessage `json:"reference"`
	Go        json.RawMessage `json:"go"`
	Reason    string          `json:"reason"`
}

type referenceCorrections struct {
	SchemaVersion int                   `json:"schema_version"`
	Suite         string                `json:"suite"`
	Corrections   []referenceCorrection `json:"corrections"`
}

func loadReferenceCorrections(t *testing.T) referenceCorrections {
	t.Helper()
	var out referenceCorrections
	decoder := json.NewDecoder(bytes.NewReader(correctionsFile))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("%s: %v", correctionsPath, err)
	}
	if out.SchemaVersion != 1 || out.Suite != requestToPlanSuite {
		t.Fatalf("%s: schema %d suite %q", correctionsPath, out.SchemaVersion, out.Suite)
	}
	return out
}

// correctedRaw returns the Go value when a correction names the case field, and frozen otherwise.
func correctedRaw(t *testing.T, file, group string, index int, field string, frozen json.RawMessage) json.RawMessage {
	t.Helper()
	for _, c := range loadReferenceCorrections(t).Corrections {
		if c.File == file && c.Group == group && c.Index == index && c.Field == field {
			return c.Go
		}
	}
	return frozen
}

// correctedString is correctedRaw for a string field.
func correctedString(t *testing.T, file, group string, index int, field, frozen string) string {
	t.Helper()
	encoded, err := json.Marshal(frozen)
	if err != nil {
		t.Fatal(err)
	}
	var out string
	if err := json.Unmarshal(correctedRaw(t, file, group, index, field, encoded), &out); err != nil {
		t.Fatalf("%s %s[%d].%s correction is not a string: %v", file, group, index, field, err)
	}
	return out
}

// validateCorrections checks that each entry names an existing frozen field and records its exact value.
func validateCorrections(fsys fs.FS, corrections []referenceCorrection) error {
	seen := map[string]bool{}
	for _, c := range corrections {
		key := fmt.Sprintf("%s|%s|%d|%s", c.File, c.Group, c.Index, c.Field)
		switch {
		case seen[key]:
			return fmt.Errorf("%s: duplicate correction", key)
		case strings.TrimSpace(c.Reason) == "":
			return fmt.Errorf("%s: missing reason", key)
		case correctionJSON(c.Go) == correctionJSON(c.Reference):
			return fmt.Errorf("%s: the Go value equals the reference", key)
		}
		seen[key] = true
		frozen, err := frozenField(fsys, c.File, c.Group, c.Index, c.Field)
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		if correctionJSON(frozen) != correctionJSON(c.Reference) {
			return fmt.Errorf("%s: the reference value differs from the frozen case", key)
		}
	}
	return nil
}

func frozenField(fsys fs.FS, file, group string, index int, field string) (json.RawMessage, error) {
	raw, err := fs.ReadFile(fsys, referenceFolder+"/"+file)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if group == "" {
		value, ok := fields[field]
		if !ok {
			return nil, fmt.Errorf("field %q is absent", field)
		}
		return value, nil
	}
	var cases []map[string]json.RawMessage
	if err := json.Unmarshal(fields[group], &cases); err != nil {
		return nil, fmt.Errorf("group %q: %w", group, err)
	}
	if index < 0 || index >= len(cases) {
		return nil, errors.New("case index out of range")
	}
	value, ok := cases[index][field]
	if !ok {
		return nil, fmt.Errorf("field %q is absent", field)
	}
	return value, nil
}

func correctionJSON(raw json.RawMessage) string {
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return "invalid:" + string(raw)
	}
	return out.String()
}

// TestReferenceCorrectionsNameFrozenCases keeps every correction tied to the exact frozen value it replaces.
func TestReferenceCorrectionsNameFrozenCases(t *testing.T) {
	if strings.HasPrefix(correctionsPath, referenceFolder) {
		t.Fatalf("%s is inside the frozen reference folder", correctionsPath)
	}
	if err := validateCorrections(referenceTree, loadReferenceCorrections(t).Corrections); err != nil {
		t.Fatal(err)
	}
	valid := referenceCorrection{
		File: "request_file.json", Group: "subjects", Index: 0, Field: "expected",
		Reference: json.RawMessage(`"Explicit subject"`), Go: json.RawMessage(`"Changed"`), Reason: "probe",
	}
	if err := validateCorrections(referenceTree, []referenceCorrection{valid}); err != nil {
		t.Fatalf("a valid correction was refused: %v", err)
	}
	bad := map[string]func(c *referenceCorrection){
		"wrong reference": func(c *referenceCorrection) { c.Reference = json.RawMessage(`"Other"`) },
		"no reason":       func(c *referenceCorrection) { c.Reason = " " },
		"no change":       func(c *referenceCorrection) { c.Go = c.Reference },
		"missing field":   func(c *referenceCorrection) { c.Field = "absent" },
		"missing case":    func(c *referenceCorrection) { c.Index = 99 },
		"missing file":    func(c *referenceCorrection) { c.File = "absent.json" },
	}
	for name, change := range bad {
		entry := valid
		change(&entry)
		if err := validateCorrections(referenceTree, []referenceCorrection{entry}); err == nil {
			t.Errorf("%s: correction accepted", name)
		}
	}
	if err := validateCorrections(referenceTree, []referenceCorrection{valid, valid}); err == nil {
		t.Error("a duplicate correction was accepted")
	}
}
