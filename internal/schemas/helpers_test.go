package schemas

import "testing"

// decodeAs decodes through the registry and checks the type of the decoded value.
func decodeAs[T any](t *testing.T, schema, raw string) (T, error) {
	t.Helper()
	got, err := decodeNamed(t, schema, raw)
	var zero T
	if err != nil {
		return zero, err
	}
	out, ok := got.(T)
	if !ok {
		t.Fatalf("%s returned %T, want %T", schema, got, zero)
	}
	return out, nil
}
