package leaf

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const (
	vocabularyFixturePath = "../core/l0/testdata/reference/vocabulary.json"
	kindEnum              = "enum"
	regexpTag             = "$regexp"
	undefinedTag          = "$undefined"
	setTag                = "$set"
	goRegexpFlags         = "ims"
)

type vocabularySymbol struct {
	Symbol string          `json:"symbol"`
	Kind   string          `json:"kind"`
	Target string          `json:"target"`
	Value  json.RawMessage `json:"value"`
}

type vocabularyFixture struct {
	Symbols []vocabularySymbol `json:"symbols"`
}

func loadVocabularyFixture(t *testing.T) []vocabularySymbol {
	t.Helper()
	data, err := os.ReadFile(filepath.FromSlash(vocabularyFixturePath))
	if err != nil {
		t.Fatalf("read reference fixture: %v", err)
	}
	var fixture vocabularyFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("decode reference fixture: %v", err)
	}
	if len(fixture.Symbols) == 0 {
		t.Fatal("reference fixture has no symbols")
	}
	return fixture.Symbols
}

func goSymbolName(target string) string {
	return target[strings.LastIndex(target, ".")+1:]
}

// regexpList pairs each pattern source with its flags in the shape of the reference fixture.
func regexpList(sources, flags []string) []any {
	out := make([]any, len(sources))
	for i := range sources {
		out[i] = map[string]any{regexpTag: sources[i], "flags": flags[i]}
	}
	return out
}

// normalizeVocabulary maps the absent-value tag to nil and the enum members to a sorted value list.
func normalizeVocabulary(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		if _, absent := typed[undefinedTag]; absent {
			return nil
		}
		if members, isSet := typed[setTag]; isSet {
			return normalizeVocabulary(members)
		}
		out := make(map[string]any, len(typed))
		for key, member := range typed {
			out[key] = normalizeVocabulary(member)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, member := range typed {
			out[i] = normalizeVocabulary(member)
		}
		return out
	default:
		return value
	}
}

func sortedMemberValues(value any) []any {
	var out []any
	switch typed := value.(type) {
	case map[string]any:
		for _, member := range typed {
			out = append(out, member)
		}
	case []any:
		out = append(out, typed...)
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]) < fmt.Sprint(out[j]) })
	return out
}

func asJSONValue(t *testing.T, value any) any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal Go value: %v", err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal Go value: %v", err)
	}
	return normalizeVocabulary(out)
}

func expectedVocabulary(t *testing.T, row vocabularySymbol) any {
	t.Helper()
	var raw any
	if err := json.Unmarshal(row.Value, &raw); err != nil {
		t.Fatalf("decode fixture value of %s: %v", row.Symbol, err)
	}
	want := normalizeVocabulary(raw)
	if row.Kind == kindEnum {
		return sortedMemberValues(want)
	}
	return want
}

func TestKeptCoreVocabularyMatchesReference(t *testing.T) {
	t.Parallel()

	rows := loadVocabularyFixture(t)
	actual := keptVocabularyActual()
	if len(actual) != len(rows) {
		t.Fatalf("value table holds %d symbols, reference holds %d", len(actual), len(rows))
	}
	for _, row := range rows {
		t.Run(row.Symbol, func(t *testing.T) {
			t.Parallel()
			got, ok := actual[goSymbolName(row.Target)]
			if !ok {
				t.Fatalf("%s: Go symbol %s is missing", row.Symbol, row.Target)
			}
			gotValue := asJSONValue(t, got)
			if row.Kind == kindEnum {
				gotValue = sortedMemberValues(gotValue)
			}
			if want := expectedVocabulary(t, row); !reflect.DeepEqual(gotValue, want) {
				t.Fatalf("%s: got %v, want %v", row.Symbol, gotValue, want)
			}
		})
	}
}

func enumStringValues(t *testing.T, row vocabularySymbol) []string {
	t.Helper()
	members, ok := expectedVocabulary(t, row).([]any)
	if !ok {
		t.Fatalf("%s: enum members are not a list", row.Symbol)
	}
	values := make([]string, 0, len(members))
	for _, member := range members {
		value, isString := member.(string)
		if !isString {
			t.Fatalf("%s: enum member %v is not a string", row.Symbol, member)
		}
		values = append(values, value)
	}
	return values
}

func assertEnumParser(t *testing.T, name string, parse func(string) (string, error), values []string) {
	t.Helper()
	for _, value := range values {
		if got, err := parse(value); err != nil || got != value {
			t.Errorf("Parse%s(%q) = (%q, %v)", name, value, got, err)
		}
	}
	for _, bad := range []string{"", " ", "unknown_value_xyz"} {
		if _, err := parse(bad); err == nil {
			t.Errorf("Parse%s(%q) must be rejected", name, bad)
		}
	}
}

func TestKeptCoreEnumParsersRejectUnknownValues(t *testing.T) {
	t.Parallel()

	byTarget := map[string]vocabularySymbol{}
	for _, row := range loadVocabularyFixture(t) {
		byTarget[goSymbolName(row.Target)] = row
	}
	parsers := keptEnumParsers()
	if len(parsers) == 0 {
		t.Fatal("no enum parsers are registered")
	}
	for name, parse := range parsers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			row, ok := byTarget[name]
			if !ok {
				t.Fatalf("%s: enum is missing from the reference", name)
			}
			assertEnumParser(t, name, parse, enumStringValues(t, row))
		})
	}
}

func TestKeptCoreNumericEnumParsersRejectUnknownValues(t *testing.T) {
	t.Parallel()

	for _, value := range []int{0, 2, 3, 4, 999} {
		if got, err := ParsePriorityLevel(value); err != nil || int(got) != value {
			t.Errorf("ParsePriorityLevel(%d) = (%d, %v)", value, got, err)
		}
	}
	for _, bad := range []int{-1, 1, 5, 1000} {
		if _, err := ParsePriorityLevel(bad); err == nil {
			t.Errorf("ParsePriorityLevel(%d) must be rejected", bad)
		}
	}
	if _, err := ParseJsonRpcErrorCode(-32700); err != nil {
		t.Errorf("ParseJsonRpcErrorCode(-32700): %v", err)
	}
	if _, err := ParseJsonRpcErrorCode(0); err == nil {
		t.Error("ParseJsonRpcErrorCode(0) must be rejected")
	}
}

// lookaroundPatterns lists the kept patterns that use look-around, which Go regular expressions reject.
func lookaroundPatterns() map[string]bool {
	return map[string]bool{
		"ANALYSIS_FILE_REF_PATTERN":        true,
		"VALID_EXECUTION_TRACE_ID_PATTERN": true,
	}
}

// goPatternSource turns a reference pattern into a Go regular expression with the supported flags.
func goPatternSource(pattern map[string]any) string {
	source, _ := pattern[regexpTag].(string)
	flags, _ := pattern["flags"].(string)
	var prefix strings.Builder
	for _, flag := range flags {
		if strings.ContainsRune(goRegexpFlags, flag) {
			prefix.WriteRune(flag)
		}
	}
	if prefix.Len() == 0 {
		return source
	}
	return "(?" + prefix.String() + ")" + source
}

func TestKeptCorePatternsCompileInGo(t *testing.T) {
	t.Parallel()

	rejected := map[string]bool{}
	for _, row := range loadVocabularyFixture(t) {
		var found []map[string]any
		collectPatterns(expectedVocabulary(t, row), &found)
		for _, pattern := range found {
			if _, err := regexp.Compile(goPatternSource(pattern)); err != nil {
				rejected[row.Symbol] = true
				if !lookaroundPatterns()[row.Symbol] {
					t.Errorf("%s: pattern does not compile in Go: %v", row.Symbol, err)
				}
			}
		}
	}
	for symbol := range lookaroundPatterns() {
		if !rejected[symbol] {
			t.Errorf("%s now compiles in Go; remove it from the look-around list", symbol)
		}
	}
}

func collectPatterns(value any, out *[]map[string]any) {
	switch typed := value.(type) {
	case map[string]any:
		if _, ok := typed[regexpTag]; ok {
			*out = append(*out, typed)
			return
		}
		for _, member := range typed {
			collectPatterns(member, out)
		}
	case []any:
		for _, member := range typed {
			collectPatterns(member, out)
		}
	}
}
