package schemas_test

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

// valueWithinLimits checks a decoded value against the published limits. The root value has depth 0.
func valueWithinLimits(v schemas.Value, depth int, limits schemas.Limits) error {
	if depth > limits.MaxNestingDepth {
		return fmt.Errorf("decoded value depth %d exceeds limit %d", depth, limits.MaxNestingDepth)
	}
	var children []schemas.Value
	switch v.Kind {
	case schemas.KindList:
		if len(v.Items) > limits.MaxCollectionEntries {
			return fmt.Errorf("decoded list length %d exceeds limit %d", len(v.Items), limits.MaxCollectionEntries)
		}
		children = v.Items
	case schemas.KindMap:
		if len(v.Fields) > limits.MaxCollectionEntries {
			return fmt.Errorf("decoded map length %d exceeds limit %d", len(v.Fields), limits.MaxCollectionEntries)
		}
		for _, item := range v.Fields {
			children = append(children, item)
		}
	default:
	}
	for _, item := range children {
		if err := valueWithinLimits(item, depth+1, limits); err != nil {
			return err
		}
	}
	return nil
}

// frontDoorViolation decodes data twice and reports the first property that a front door breaks: a different
// result for the same bytes, or a decoded value that is larger or deeper than the limits allow.
func frontDoorViolation(
	data []byte, decode func([]byte, schemas.Limits) (schemas.Value, error), limits schemas.Limits,
) error {
	v1, err1 := decode(data, limits)
	v2, err2 := decode(data, limits)
	if (err1 == nil) != (err2 == nil) {
		return fmt.Errorf("non-deterministic error presence: %w", errors.Join(err1, err2))
	}
	if err1 != nil {
		if err1.Error() != err2.Error() {
			return fmt.Errorf("non-deterministic error text: %q vs %q", err1.Error(), err2.Error())
		}
		return nil
	}
	if len(data) > limits.MaxDocumentBytes {
		return fmt.Errorf("decoded input of %d bytes past MaxDocumentBytes=%d", len(data), limits.MaxDocumentBytes)
	}
	if err := valueWithinLimits(v1, 0, limits); err != nil {
		return err
	}
	if !reflect.DeepEqual(v1, v2) {
		return errors.New("non-deterministic decoded value for identical input")
	}
	return nil
}

func runFrontDoorFuzz(t *testing.T, data []byte, decode func([]byte, schemas.Limits) (schemas.Value, error)) {
	t.Helper()
	if err := frontDoorViolation(data, decode, schemas.DefaultLimits()); err != nil {
		t.Fatal(err)
	}
}

func FuzzDecodeTOML(f *testing.F) {
	f.Add([]byte("[system]\nroot = \"/workspace\"\n"))
	f.Add([]byte("a = 1\na = 2\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		runFrontDoorFuzz(t, data, schemas.DecodeTOML)
	})
}

func FuzzDecodeYAML(f *testing.F) {
	f.Add([]byte("name: demo\nsteps: []\n"))
	f.Add([]byte("a: &x [1, 2]\nb: [*x, *x]\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		runFrontDoorFuzz(t, data, schemas.DecodeYAML)
	})
}

func FuzzDecodeJSON(f *testing.F) {
	f.Add([]byte(`{"schema_version":1,"skills":["a"]}`))
	f.Add([]byte(`{"a":1,"a":2}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		runFrontDoorFuzz(t, data, schemas.DecodeJSON)
	})
}

type frontDoorCase struct {
	name        string
	decode      func([]byte, schemas.Limits) (schemas.Value, error)
	valid       string
	deepPrefix  string
	deepSuffix  string
	syntaxError string
}

// nested returns a document whose innermost value sits at the given depth below the root.
func (tc frontDoorCase) nested(depth int) []byte {
	open, closing := strings.Repeat("[", depth-1), strings.Repeat("]", depth-1)
	return []byte(tc.deepPrefix + open + "7" + closing + tc.deepSuffix)
}

func frontDoorCases() []frontDoorCase {
	return []frontDoorCase{
		{"TOML", schemas.DecodeTOML, "name = %q\nflags = [%t, %t]\nnumber = %d", "nested = ", "", "a = 1\na = 2"},
		{"YAML", schemas.DecodeYAML, "name: %q\nflags: [%t, %t]\nnumber: %d", "nested: ", "", "a: [invalid"},
		{"JSON", schemas.DecodeJSON, `{"name":%q,"flags":[%t,%t],"number":%d}`, `{"nested":`, "}", `{"a":1,"a":2}`},
	}
}

func FuzzFrontDoorsPreserveAuthoredValues(f *testing.F) {
	f.Add(int16(-32768), false)
	f.Add(int16(0), false)
	f.Add(int16(1), true)
	f.Add(int16(32767), true)
	f.Fuzz(func(t *testing.T, number int16, flag bool) {
		name := fmt.Sprintf("sample-%d", number)
		want := schemas.Value{Kind: schemas.KindMap, Fields: map[string]schemas.Value{
			"name":   {Kind: schemas.KindString, Text: name},
			"number": {Kind: schemas.KindInt, Number: strconv.Itoa(int(number))},
			"flags": {Kind: schemas.KindList, Items: []schemas.Value{
				{Kind: schemas.KindBool, Bool: flag}, {Kind: schemas.KindBool, Bool: !flag},
			}},
		}}
		for _, tc := range frontDoorCases() {
			raw := fmt.Sprintf(tc.valid, name, flag, !flag, number)
			got, err := tc.decode([]byte(raw), schemas.DefaultLimits())
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s valid document: got %+v, want %+v, error %v", tc.name, got, want, err)
			}
		}
	})
}

func TestFrontDoorFuzzBoundarySeeds(t *testing.T) {
	t.Parallel()
	limits := schemas.DefaultLimits()
	for _, tc := range frontDoorCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			nested := tc.nested
			atLimit := nested(limits.MaxNestingDepth)
			got, err := tc.decode(atLimit, limits)
			if err != nil {
				t.Fatalf("valid document at depth %d rejected: %v", limits.MaxNestingDepth, err)
			}
			runFrontDoorFuzz(t, atLimit, tc.decode)
			value := got.Fields["nested"]
			for range limits.MaxNestingDepth - 1 {
				if len(value.Items) != 1 {
					t.Fatalf("nested document lost a level")
				}
				value = value.Items[0]
			}
			if value.Kind != schemas.KindInt || value.Number != "7" {
				t.Errorf("nested value: got %+v, want integer 7", value)
			}
			_, err = tc.decode(nested(limits.MaxNestingDepth+1), limits)
			assertFrontDoorIssue(t, err, schemas.IssueLimitExceeded)
			_, err = tc.decode([]byte(tc.syntaxError), limits)
			assertFrontDoorIssue(t, err, schemas.IssueSyntaxError)
		})
	}
}

func assertFrontDoorIssue(t *testing.T, err error, code schemas.IssueCode) {
	t.Helper()
	var validation *schemas.ValidationError
	if !errors.As(err, &validation) || len(validation.Issues) != 1 || validation.Issues[0].Code != code {
		t.Fatalf("got %v, want one %q issue", err, code)
	}
}

// TestFrontDoorOracleDetectsADepthRegression shows that the fuzz oracle accepts a document at the published depth,
// accepts the limit rejection above it, and reports a decoder that lets a deeper value through.
func TestFrontDoorOracleDetectsADepthRegression(t *testing.T) {
	t.Parallel()
	limits := schemas.DefaultLimits()
	const extraDepth = 5
	for _, tc := range frontDoorCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, depth := range []int{limits.MaxNestingDepth, limits.MaxNestingDepth + 1} {
				if err := frontDoorViolation(tc.nested(depth), tc.decode, limits); err != nil {
					t.Errorf("depth %d: the oracle reported a violation for the published decoder: %v", depth, err)
				}
			}
			widened := func(data []byte, in schemas.Limits) (schemas.Value, error) {
				in.MaxNestingDepth += extraDepth
				return tc.decode(data, in)
			}
			if err := frontDoorViolation(tc.nested(limits.MaxNestingDepth+1), widened, limits); err == nil {
				t.Error("the oracle accepted a decoder that returns a value deeper than the limit")
			}
			if err := frontDoorViolation(tc.nested(limits.MaxNestingDepth), widened, limits); err != nil {
				t.Errorf("a regression above the limit must not change a value at the limit: %v", err)
			}
		})
	}
}
