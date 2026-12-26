package schemas

import (
	"errors"
	"maps"
	"strings"
	"testing"
)

func TestJSONDuplicateMemberIsRejected(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"a": 1, "a": 2}`)
	if _, err := DecodeJSON(raw, DefaultLimits()); err == nil {
		t.Fatal("DecodeJSON accepted duplicate member")
	}
}

func TestJSONCaseVariantMemberIsRejected(t *testing.T) {
	t.Parallel()
	type sample struct {
		Name string `json:"name"`
	}
	var dst sample
	raw := []byte(`{"Name": "alice"}`)
	if err := DecodeJSONStruct(raw, &dst, DefaultLimits(), true); err == nil {
		t.Fatalf("DecodeJSONStruct accepted case-variant member: %+v", dst)
	}
}

func TestJSONUnknownMemberIsRejectedInStrictMode(t *testing.T) {
	t.Parallel()
	type sample struct {
		Name string `json:"name"`
	}
	var dst sample
	raw := []byte(`{"name": "alice", "extra": true}`)
	if err := DecodeJSONStruct(raw, &dst, DefaultLimits(), true); err == nil {
		t.Fatalf("DecodeJSONStruct accepted unknown member in strict mode: %+v", dst)
	}
}

func TestJSONMemberNameContract(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"name":"first","Name":"second"}`)
	duplicate := []byte(`{"name":"first","\u006eame":"second"}`)
	parsed, err := DecodeJSON(raw, DefaultLimits())
	if err != nil || parsed.Fields["name"].Text != "first" || parsed.Fields["Name"].Text != "second" {
		t.Fatalf("distinct member names: got %+v, error %v", parsed, err)
	}
	var typed struct {
		Name string `json:"name"`
	}
	assertDecodeIssue(t, DecodeJSONStruct(raw, &typed, DefaultLimits(), true), IssueSyntaxError)
	if err = DecodeJSONStruct(raw, &typed, DefaultLimits(), false); err != nil || typed.Name != "first" {
		t.Fatalf("case-sensitive struct: got %+v, error %v", typed, err)
	}
	var named map[string]string
	if err = DecodeJSONStruct(raw, &named, DefaultLimits(), true); err != nil ||
		named["name"] != "first" || named["Name"] != "second" {
		t.Fatalf("case-sensitive map: got %+v, error %v", named, err)
	}
	_, err = DecodeJSON(duplicate, DefaultLimits())
	assertDecodeIssue(t, err, IssueSyntaxError)
	assertDecodeIssue(t, DecodeJSONStruct(duplicate, &named, DefaultLimits(), true), IssueSyntaxError)
}

func TestDecodeYAMLRejectsTrailingDocument(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"implicit first", "step: 1\ntitle: Example\n---\nstep: 2\ntitle: Second\n"},
		{"explicit first", "---\nstep: 1\ntitle: Example\n---\nstep: 2\ntitle: Second\n"},
		{"empty first", "---\n---\nstep: 1\ntitle: Example\n"},
		{"empty last", "step: 1\ntitle: Example\n---\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := DecodeYAML([]byte(tc.raw), DefaultLimits())
			assertDecodeIssue(t, err, IssueSyntaxError)
		})
	}
}

func TestDecodeYAMLAcceptsSingleDocumentMarkers(t *testing.T) {
	t.Parallel()
	raw := []byte("%YAML 1.2\n---\nstep: 1\ntitle: |\n  ---\n...\n# end\n")
	got, err := DecodeYAML(raw, DefaultLimits())
	if err != nil || got.Fields["step"].Number != "1" || got.Fields["title"].Text != "---\n" {
		t.Fatalf("single document: got %+v, error %v", got, err)
	}
}

func TestDecodeYAMLSyntaxErrorOmitsSource(t *testing.T) {
	t.Parallel()
	const marker = "test-placeholder"
	raw := []byte("credential: " + marker + "\ninvalid: [unterminated\n")
	_, err := DecodeYAML(raw, DefaultLimits())
	assertDecodeIssue(t, err, IssueSyntaxError)
	if strings.Contains(err.Error(), marker) {
		t.Fatal("YAML diagnostic includes an input value")
	}
	if !strings.Contains(err.Error(), "line ") {
		t.Fatalf("YAML diagnostic lacks a source position: %v", err)
	}
}

func TestDecodeYAMLRejectsInvalidUTF8(t *testing.T) {
	t.Parallel()
	_, err := DecodeYAML([]byte("value: \xff\n"), DefaultLimits())
	assertDecodeIssue(t, err, IssueSyntaxError)
}

func assertDecodeIssue(t *testing.T, err error, code IssueCode) {
	t.Helper()
	var validation *ValidationError
	if !errors.As(err, &validation) || len(validation.Issues) != 1 || validation.Issues[0].Code != code {
		t.Fatalf("got error %v, want one %q issue", err, code)
	}
}

func TestPassthroughKeepsUnknownKeys(t *testing.T) {
	t.Parallel()
	obj := map[string]Value{
		"known": {Kind: KindString, Text: "ok"},
		"extra": {Kind: KindBool, Bool: true},
	}
	kept, issues := ValidateObjectKeys(obj, []string{"known"}, UnknownKeysPassthrough, nil)
	if len(issues) != 0 {
		t.Fatalf("passthrough mode returned issues: %+v", issues)
	}
	if !maps.EqualFunc(kept, obj, func(got, want Value) bool {
		return got.Kind == want.Kind && got.Text == want.Text && got.Bool == want.Bool
	}) {
		t.Errorf("passthrough = %+v, want %+v", kept, obj)
	}
}

func TestAbsentDiffersFromNullAndZeroInTOMLYAMLAndJSON(t *testing.T) {
	t.Parallel()
	limits := DefaultLimits()

	jsonVal, err := DecodeJSON([]byte(`{"zero": 0, "nil": null}`), limits)
	if err != nil {
		t.Fatalf("DecodeJSON: %v", err)
	}
	assertPresenceKinds(t, "json", jsonVal, true)

	yamlVal, err := DecodeYAML([]byte("zero: 0\nnil: null\n"), limits)
	if err != nil {
		t.Fatalf("DecodeYAML: %v", err)
	}
	assertPresenceKinds(t, "yaml", yamlVal, true)

	tomlVal, err := DecodeTOML([]byte("zero = 0\n"), limits)
	if err != nil {
		t.Fatalf("DecodeTOML: %v", err)
	}
	assertPresenceKinds(t, "toml", tomlVal, false)
}

func selectPath(current Value, path []string) Value {
	for _, key := range path {
		next, ok := current.Fields[key]
		if !ok {
			return Value{Kind: KindAbsent}
		}
		current = next
	}
	return current
}

func assertPresenceKinds(t *testing.T, label string, doc Value, checkNull bool) {
	t.Helper()
	if got := selectPath(doc, []string{"absent"}).Kind; got != KindAbsent {
		t.Fatalf("%s absent: got %q, want %q", label, got, KindAbsent)
	}
	if got := selectPath(doc, []string{"zero"}); got.Kind != KindInt || got.Number != "0" {
		t.Fatalf("%s zero: got %+v, want int 0", label, got)
	}
	if checkNull {
		if got := selectPath(doc, []string{"nil"}).Kind; got != KindNull {
			t.Fatalf("%s nil: got %q, want %q", label, got, KindNull)
		}
	}
}
