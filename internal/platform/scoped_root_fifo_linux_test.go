//go:build linux

package platform

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func createTestFIFO(t *testing.T, path string) bool {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Logf("mkfifo %s: %v", path, err)
		return false
	}
	return true
}

func TestScopedReadRefusesFIFOSwapWithoutBlocking(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"file": "regular"})
	fifo, name := filepath.Join(dir, "fifo"), filepath.Join(dir, "file")
	must(t, syscall.Mkfifo(fifo, 0o600))
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead, OperationList), dir)
	reader, err := roots.Reader(testRequest(1))
	must(t, err)

	var swapErr error
	reader.entry.files.beforeReadOpen = func() { swapErr = os.Rename(fifo, name) }

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		finished <- reader.HoldTools(ctx, func(read LeasedRead, _ LeasedList) error {
			data, err := read(ctx, "file", MaxScopedFileBytes)
			if data != nil {
				t.Errorf("the replaced entry returned %q", data)
			}
			return err
		})
	}()
	select {
	case err := <-finished:
		must(t, swapErr)
		assertLeasedReadRefused(t, nil, err, FileReadNotRegular)
	case <-ctx.Done():
		// Release a blocked open so a test failure can retire the lease.
		handle, openErr := os.OpenFile(name, os.O_RDWR|syscall.O_NONBLOCK, 0)
		must(t, openErr)
		readErr := <-finished
		must(t, handle.Close())
		t.Fatalf("opening the replaced entry blocked: %v", readErr)
	}
}
