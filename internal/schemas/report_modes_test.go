package schemas

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type nestedModeCase struct {
	Name    string          `json:"name"`
	Schema  string          `json:"schema"`
	Section string          `json:"section"`
	Input   json.RawMessage `json:"input"`
	Want    any             `json:"want"`
}

// TestNestedReportUnknownKeyModes decodes reports that carry an unknown key at every nesting level. Each expected
// section is the output of the pinned decoder: a report root and the QA coverage cases keep unknown keys, an open
// map keeps its keys, and every other nested object strips them.
func TestNestedReportUnknownKeyModes(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("testdata", "reports", "nested_unknown_keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []nestedModeCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no nested report cases loaded")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			decoded, err := registeredDecoder(t, tc.Schema)(tc.Input, DefaultLimits())
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			got := reportSection(t, decoded, tc.Section)
			if !got.IsSet() {
				t.Fatalf("section %s is absent", tc.Section)
			}
			if actual := valueToAny(got.Value); !reflect.DeepEqual(actual, tc.Want) {
				gotJSON, _ := json.Marshal(actual)
				wantJSON, _ := json.Marshal(tc.Want)
				t.Errorf("section %s\n got: %s\nwant: %s", tc.Section, gotJSON, wantJSON)
			}
		})
	}
}

func reportSection(t *testing.T, decoded any, section string) Field[Value] {
	t.Helper()
	switch doc := decoded.(type) {
	case Plan:
		return map[string]Field[Value]{
			"analysis": doc.Analysis, "security": doc.Security, "qa": doc.QA, "performance": doc.Performance,
		}[section]
	case PortalKnowledge:
		return map[string]Field[Value]{
			"astDiagnostics": doc.AstDiagnostics, "testInfo": doc.TestInfo, "licenses": doc.Licenses,
			"vulnerabilities": doc.Vulnerabilities, "gitHistory": doc.GitHistory,
		}[section]
	}
	t.Fatalf("unexpected decoded type %T", decoded)
	return Field[Value]{}
}

// TestNormalizeShapeUnionUsesTheMatchingOption checks that a union keeps the fields of the option that accepts the
// value, and that the other option's fields are not required.
func TestNormalizeShapeUnionUsesTheMatchingOption(t *testing.T) {
	t.Parallel()

	union := oneOfShape(
		objectShape(required("a", stringShape())),
		objectShape(required("b", stringShape())),
	)
	cases := map[string]struct{ input, want string }{
		"first option":  {`{"a":"x","extra":1}`, `{"a":"x"}`},
		"second option": {`{"b":"y","extra":1}`, `{"b":"y"}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			val, err := DecodeJSON([]byte(tc.input), DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			if issues := validateShape(val, nil, union); len(issues) > 0 {
				t.Fatalf("the union must accept %s: %v", tc.input, issues)
			}
			got, _ := json.Marshal(valueToAny(normalizeShape(val, union)))
			if string(got) != tc.want {
				t.Errorf("normalized %s = %s, want %s", tc.input, got, tc.want)
			}
		})
	}
}
