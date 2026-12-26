package schemas_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

type parserDecisionExpected struct {
	Kind  schemas.ValueKind `json:"kind"`
	Value json.RawMessage   `json:"value"`
	Error string            `json:"error"`
}

type parserDecisionCase struct {
	Parser   string                 `json:"parser"`
	ID       string                 `json:"id"`
	Input    string                 `json:"input"`
	Path     []string               `json:"path"`
	Target   string                 `json:"target"`
	Expected parserDecisionExpected `json:"expected"`
}

type parserDecisionDoc struct {
	SchemaVersion int                  `json:"schema_version"`
	Cases         []parserDecisionCase `json:"cases"`
}

func TestParserDecisionCases(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("testdata", "parser_cases.json"))
	if err != nil {
		t.Fatalf("read parser_cases.json: %v", err)
	}
	var doc parserDecisionDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal parser_cases.json: %v", err)
	}
	if doc.SchemaVersion != 1 || len(doc.Cases) == 0 {
		t.Fatalf("unexpected parser_cases.json header: version=%d cases=%d", doc.SchemaVersion, len(doc.Cases))
	}
	for _, tc := range doc.Cases {
		if tc.Parser == "glob" {
			continue
		}
		t.Run(tc.ID, func(t *testing.T) {
			t.Parallel()
			switch tc.Parser {
			case "regex":
				checkRegexDecisionCase(t, tc)
			case "yaml", "toml":
				checkDataDecisionCase(t, tc)
			default:
				t.Fatalf("unknown parser %q", tc.Parser)
			}
		})
	}
}

func checkRegexDecisionCase(t *testing.T, tc parserDecisionCase) {
	t.Helper()
	re, err := regexp.Compile(tc.Input)
	if tc.Expected.Kind == "error" {
		if err == nil {
			t.Fatalf("expected error %q, got nil", tc.Expected.Error)
		}
		return
	}
	if err != nil {
		t.Fatalf("compile regex %q: %v", tc.Input, err)
	}
	var want bool
	if err := json.Unmarshal(tc.Expected.Value, &want); err != nil {
		t.Fatalf("unmarshal expected bool: %v", err)
	}
	if got := re.MatchString(tc.Target); got != want {
		t.Fatalf("MatchString(%q) = %t, want %t", tc.Target, got, want)
	}
}

func checkDataDecisionCase(t *testing.T, tc parserDecisionCase) {
	t.Helper()
	limits := schemas.DefaultLimits()
	var (
		decoded schemas.Value
		err     error
	)
	if tc.Parser == "yaml" {
		decoded, err = schemas.DecodeYAML([]byte(tc.Input), limits)
	} else {
		decoded, err = schemas.DecodeTOML([]byte(tc.Input), limits)
	}
	if err != nil {
		var valErr *schemas.ValidationError
		if tc.Expected.Kind == "error" && tc.Expected.Error == "syntax" &&
			errors.As(err, &valErr) && len(valErr.Issues) == 1 && valErr.Issues[0].Code == schemas.IssueSyntaxError {
			return
		}
		t.Fatalf("unexpected parse error: %v", err)
	}
	if tc.Expected.Kind == "error" {
		t.Fatalf("expected error %q, got value %+v", tc.Expected.Error, decoded)
	}
	got := decoded
	for _, key := range tc.Path {
		next, ok := got.Fields[key]
		if !ok {
			got = schemas.Value{Kind: schemas.KindAbsent}
			break
		}
		got = next
	}
	compareDecisionValue(t, tc.Expected, got)
}

func compareDecisionValue(t *testing.T, want parserDecisionExpected, got schemas.Value) {
	t.Helper()
	if want.Kind != got.Kind {
		t.Fatalf("kind = %s, want %s", got.Kind, want.Kind)
	}
	switch want.Kind {
	case schemas.KindNull, schemas.KindAbsent:
		return
	case schemas.KindString:
		var wantText string
		if err := json.Unmarshal(want.Value, &wantText); err != nil {
			t.Fatal(err)
		}
		if got.Text != wantText {
			t.Fatalf("value = %q, want %q", got.Text, wantText)
		}
	case schemas.KindBool:
		var wantBool bool
		if err := json.Unmarshal(want.Value, &wantBool); err != nil {
			t.Fatal(err)
		}
		if got.Bool != wantBool {
			t.Fatalf("value = %t, want %t", got.Bool, wantBool)
		}
	default:
		compareDecisionScalar(t, want, got)
	}
}

func compareDecisionScalar(t *testing.T, want parserDecisionExpected, got schemas.Value) {
	t.Helper()
	var wantText string
	if err := json.Unmarshal(want.Value, &wantText); err != nil {
		t.Fatal(err)
	}
	if want.Kind == schemas.KindInt {
		if n, err := strconv.ParseInt(wantText, 10, 64); err == nil {
			wantText = strconv.FormatInt(n, 10)
		}
	}
	actual := strings.TrimSpace(got.Text)
	if actual == "" {
		actual = got.Number
	}
	if wantText != got.Text && wantText != got.Number {
		t.Fatalf("value = %q, want %q", actual, wantText)
	}
}
