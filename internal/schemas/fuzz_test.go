package schemas_test

import (
	"reflect"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

func assertValueWithinLimits(t *testing.T, v schemas.Value, depth int, limits schemas.Limits) {
	t.Helper()
	if depth > limits.MaxNestingDepth {
		t.Fatalf("decoded value depth %d exceeds limit %d", depth, limits.MaxNestingDepth)
	}
	switch v.Kind {
	case schemas.KindList:
		if len(v.Items) > limits.MaxCollectionEntries {
			t.Fatalf("decoded list length %d exceeds limit %d", len(v.Items), limits.MaxCollectionEntries)
		}
		for _, item := range v.Items {
			assertValueWithinLimits(t, item, depth+1, limits)
		}
	case schemas.KindMap:
		if len(v.Fields) > limits.MaxCollectionEntries {
			t.Fatalf("decoded map length %d exceeds limit %d", len(v.Fields), limits.MaxCollectionEntries)
		}
		for _, item := range v.Fields {
			assertValueWithinLimits(t, item, depth+1, limits)
		}
	default:
	}
}

func runFrontDoorFuzz(t *testing.T, data []byte, decode func([]byte, schemas.Limits) (schemas.Value, error)) {
	t.Helper()
	limits := schemas.DefaultLimits()
	v1, err1 := decode(data, limits)
	v2, err2 := decode(data, limits)
	if (err1 == nil) != (err2 == nil) {
		t.Fatalf("non-deterministic error presence: first=%v second=%v", err1, err2)
	}
	if err1 != nil {
		if err1.Error() != err2.Error() {
			t.Fatalf("non-deterministic error text: %q vs %q", err1.Error(), err2.Error())
		}
		return
	}
	if len(data) > limits.MaxDocumentBytes {
		t.Fatalf("decoded input of %d bytes past MaxDocumentBytes=%d", len(data), limits.MaxDocumentBytes)
	}
	assertValueWithinLimits(t, v1, 1, limits)
	if !reflect.DeepEqual(v1, v2) {
		t.Fatalf("non-deterministic decoded value for identical input")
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
