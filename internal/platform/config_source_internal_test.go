package platform

import (
	"bytes"
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

func checkCap(t *testing.T, size int, wantErr error) {
	t.Helper()
	source := bytes.NewReader(bytes.Repeat([]byte("a"), size))
	got, err := readWithinLimit(source, schemas.MaxDocumentBytes)
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}
	if wantErr == nil {
		if len(got) != size {
			t.Errorf("read %d bytes, want %d", len(got), size)
		}
		return
	}
	if got != nil {
		t.Error("an over-limit read returned data")
	}
	if want := size - (schemas.MaxDocumentBytes + 1); source.Len() != want {
		t.Errorf("reader has %d bytes left, want %d: the read must stop one byte past the cap", source.Len(), want)
	}
}

func TestReadWithinLimitEnforcesTheCapWithoutASizeHint(t *testing.T) {
	tests := []struct {
		name    string
		size    int
		wantErr error
	}{
		{name: "empty", size: 0},
		{name: "at the limit", size: schemas.MaxDocumentBytes},
		{name: "one byte over", size: schemas.MaxDocumentBytes + 1, wantErr: errOverLimit},
		{name: "far over", size: 2 * schemas.MaxDocumentBytes, wantErr: errOverLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkCap(t, tt.size, tt.wantErr) })
	}
}
