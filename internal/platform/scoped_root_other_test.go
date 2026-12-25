//go:build !unix

package platform

import (
	"errors"
	"testing"
)

func TestReadIdentityUnavailableRefuses(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"file": "secret"})
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead, OperationList), dir)
	reader, err := roots.Reader(testRequest(1))
	must(t, err)
	reads := 0
	reader.entry.files.beforeReadOpen = func() { reads++ }
	data, readErr := reader.Read(t.Context(), "file")
	failed, ok := errors.AsType[*FileReadError](readErr)
	if data != nil || !ok || failed.ReadKind() != string(FileReadUnsupported) || reads != 0 {
		t.Fatalf("read = (%q, %v), opens=%d, want FileReadUnsupported and no open", data, readErr, reads)
	}
	lister, err := roots.Lister(testRequest(1))
	must(t, err)
	entries, listErr := lister.List(t.Context(), ".")
	failed, ok = errors.AsType[*FileReadError](listErr)
	if entries != nil || !ok || failed.ReadKind() != string(FileReadUnsupported) {
		t.Fatalf("list = (%v, %v), want FileReadUnsupported", entries, listErr)
	}
	var holdReadErr error
	must(t, reader.HoldTools(t.Context(), func(read LeasedRead, _ LeasedList) error {
		_, holdReadErr = read(t.Context(), "file", MaxScopedFileBytes)
		return nil
	}))
	failed, ok = errors.AsType[*FileReadError](holdReadErr)
	if !ok || failed.Kind != FileReadUnsupported {
		t.Fatalf("held read error = %v, want FileReadUnsupported", holdReadErr)
	}
}
