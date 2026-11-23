package schemas

import (
	"fmt"
	"strings"
	"testing"
)

func TestOversizedDocumentIsRejected(t *testing.T) {
	t.Parallel()
	limits := DefaultLimits()
	limits.MaxDocumentBytes = 32
	oversized := []byte(`{"k": "` + strings.Repeat("a", 40) + `"}`)

	if _, err := DecodeJSON(oversized, limits); err == nil {
		t.Fatal("DecodeJSON accepted oversized document")
	}
	if _, err := DecodeYAML([]byte("k: "+strings.Repeat("a", 40)), limits); err == nil {
		t.Fatal("DecodeYAML accepted oversized document")
	}
	if _, err := DecodeTOML([]byte(`k = "`+strings.Repeat("a", 40)+`"`), limits); err == nil {
		t.Fatal("DecodeTOML accepted oversized document")
	}
}

func TestDeepNestingIsRejected(t *testing.T) {
	t.Parallel()
	limits := DefaultLimits()
	limits.MaxNestingDepth = 4

	jsonDeep := []byte(strings.Repeat(`{"a":`, 6) + "1" + strings.Repeat("}", 6))
	if _, err := DecodeJSON(jsonDeep, limits); err == nil {
		t.Fatal("DecodeJSON accepted overly nested document")
	}
	yamlDeep := []byte(strings.Repeat("[", 6) + "1" + strings.Repeat("]", 6))
	if _, err := DecodeYAML(yamlDeep, limits); err == nil {
		t.Fatal("DecodeYAML accepted overly nested document")
	}
	tomlDeep := []byte("a = " + strings.Repeat("[", 6) + "1" + strings.Repeat("]", 6))
	if _, err := DecodeTOML(tomlDeep, limits); err == nil {
		t.Fatal("DecodeTOML accepted overly nested document")
	}
}

func TestYAMLAliasBombIsRejected(t *testing.T) {
	t.Parallel()
	limits := DefaultLimits()
	limits.MaxYAMLAliases = 2
	bomb := []byte("a: &a [1, 2]\nb: [*a, *a, *a]\n")
	if _, err := DecodeYAML(bomb, limits); err == nil {
		t.Fatal("DecodeYAML accepted alias count above MaxYAMLAliases")
	}
}

func TestOversizedCollectionIsRejected(t *testing.T) {
	t.Parallel()
	limits := DefaultLimits()
	limits.MaxCollectionEntries = 5

	var sb strings.Builder
	sb.WriteString("[")
	for i := range 6 {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, "%d", i)
	}
	sb.WriteString("]")
	if _, err := DecodeJSON([]byte(sb.String()), limits); err == nil {
		t.Fatal("DecodeJSON accepted collection larger than MaxCollectionEntries")
	}
}

func TestFrontDoorStructuralBounds(t *testing.T) {
	t.Parallel()
	limits := Limits{MaxNestingDepth: 2, MaxCollectionEntries: 2}
	for _, tc := range []struct {
		name    string
		decode  func([]byte, Limits) (Value, error)
		atLimit string
		tooDeep string
		tooWide string
		tooLong string
	}{
		{"JSON", DecodeJSON, `{"a":{"x":1,"y":2}}`, `{"a":[[1]]}`, `{"a":1,"b":2,"c":3}`, `{"a":[1,2,3]}`},
		{"YAML", DecodeYAML, "a:\n  x: 1\n  y: 2\n", "a: [[1]]\n", "a: 1\nb: 2\nc: 3\n", "a: [1, 2, 3]\n"},
		{"TOML", DecodeTOML, "[a]\nx=1\ny=2\n", "a.b.c=1\n", "a=1\nb=2\nc=3\n", "a=[1,2,3]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			value, err := tc.decode([]byte(tc.atLimit), limits)
			if err != nil || SelectPath(value, []string{"a", "y"}).Number != "2" {
				t.Fatalf("document at limits: got %+v, error %v", value, err)
			}
			for _, raw := range []string{tc.tooDeep, tc.tooWide, tc.tooLong} {
				_, err := tc.decode([]byte(raw), limits)
				assertDecodeIssue(t, err, IssueLimitExceeded)
			}
		})
	}
}

func TestNormalizeStopsAtStructuralLimit(t *testing.T) {
	t.Parallel()
	limits := Limits{MaxNestingDepth: 1, MaxCollectionEntries: 1}
	probe := normalizationProbe(func() {
		t.Error("normalization visited a value beyond the structural limit")
	})
	for _, raw := range []any{
		map[string]any{"a": probe, "b": probe},
		[]any{probe, probe},
		map[string]any{"a": []any{probe}},
	} {
		value, err := normalizeBoundedValue(raw, 0, limits)
		assertDecodeIssue(t, err, IssueLimitExceeded)
		if value.Kind != "" {
			t.Fatalf("got partial result %+v", value)
		}
	}
}

type normalizationProbe func()

func (p normalizationProbe) String() string {
	p()
	return "probe"
}

func TestIntegerAbove2Pow53KeepsReferenceBehavior(t *testing.T) {
	t.Parallel()
	got, err := DecodeYAML([]byte("9007199254740993"), DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeYAML big int: %v", err)
	}
	if got.Kind != KindInt || got.Number != "9007199254740993" {
		t.Fatalf("got %+v, want int 9007199254740993", got)
	}
}

func TestOutOfRangeDateIsRejected(t *testing.T) {
	t.Parallel()
	if _, err := DecodeTOML([]byte("d = 2026-02-30\n"), DefaultLimits()); err == nil {
		t.Fatal("DecodeTOML accepted out-of-range calendar date")
	}
}

func TestDefaultLimits(t *testing.T) {
	t.Parallel()
	want := Limits{
		MaxDocumentBytes: 1 << 20, MaxNestingDepth: 64,
		MaxCollectionEntries: 10_000, MaxYAMLAliases: 10,
	}
	if got := DefaultLimits(); got != want {
		t.Fatalf("got default limits %+v, want %+v", got, want)
	}

	var yamlAliases strings.Builder
	for index := 0; index <= want.MaxYAMLAliases; index++ {
		fmt.Fprintf(&yamlAliases, "- &item%d 0\n", index)
	}
	tests := []struct {
		name   string
		decode func([]byte, Limits) (Value, error)
		raw    string
	}{
		{"bytes", DecodeJSON, strings.Repeat(" ", want.MaxDocumentBytes+1)},
		{"depth", DecodeJSON, strings.Repeat("[", want.MaxNestingDepth+1) + "0" +
			strings.Repeat("]", want.MaxNestingDepth+1)},
		{"entries", DecodeJSON, "[" + strings.Repeat("0,", want.MaxCollectionEntries) + "0]"},
		{"aliases", DecodeYAML, yamlAliases.String()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := tc.decode([]byte(tc.raw), Limits{})
			assertDecodeIssue(t, err, IssueLimitExceeded)
		})
	}
}
