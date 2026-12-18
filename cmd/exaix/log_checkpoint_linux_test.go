//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func extraNonRegularCheckpointPinCases(t *testing.T) []checkpointPinPathCase {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pin.fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Logf("mkfifo %s: %v", path, err)
		return nil
	}
	return []checkpointPinPathCase{{"fifo", path}}
}

func unblockCheckpointPinFIFO(t *testing.T, path string) {
	t.Helper()
	handle, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatalf("unblock swapped FIFO: %v", err)
	}
	t.Cleanup(func() { _ = handle.Close() })
}

func TestReadCheckpointPinRefusesFIFOSwapWithoutBlocking(t *testing.T) {
	t.Parallel()
	assertCheckpointPinFIFOSwapRejected(t)
	assertLogVerifyFIFOSwapRejected(t)
}

func assertCheckpointPinFIFOSwapRejected(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	pinPath := filepath.Join(dir, "pin.json")
	fifoPath := filepath.Join(dir, "pin.fifo")
	if err := os.WriteFile(pinPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatal(err)
	}
	var swapErr error
	reader := checkpointPinReader{beforeOpen: func() { swapErr = os.Rename(fifoPath, pinPath) }}
	readCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := reader.read(pinPath)
		finished <- err
	}()
	select {
	case err := <-finished:
		if swapErr != nil {
			t.Fatal(swapErr)
		}
		if err == nil {
			t.Fatal("readCheckpointPin accepted a FIFO swapped after stat")
		}
	case <-readCtx.Done():
		unblockCheckpointPinFIFO(t, pinPath)
		readErr := <-finished
		if readErr == nil {
			t.Fatal("readCheckpointPin returned no error after unblocking the swapped FIFO")
		}
		t.Fatal("readCheckpointPin blocked on a FIFO swapped after stat")
	}
}

func assertLogVerifyFIFOSwapRejected(t *testing.T) {
	t.Helper()
	journalPath, rows := signedVerifyJournal(t)
	verifyPin := filepath.Join(t.TempDir(), "pin.json")
	if err := exportLatestCheckpoint(t.Context(), journalPath, verifyPin); err != nil {
		t.Fatal(err)
	}
	verifyFIFO := filepath.Join(t.TempDir(), "pin.fifo")
	if err := syscall.Mkfifo(verifyFIFO, 0o600); err != nil {
		t.Fatal(err)
	}
	var swapErr error
	reader := checkpointPinReader{beforeOpen: func() { swapErr = os.Rename(verifyFIFO, verifyPin) }}
	var stdout, stderr bytes.Buffer
	codes := make(chan int, 1)
	go func() {
		codes <- runLogVerifyWithReader(
			[]string{"--db", journalPath, "--checkpoint", verifyPin}, &stdout, &stderr, reader,
		)
	}()
	verifyCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	select {
	case code := <-codes:
		if swapErr != nil {
			t.Fatal(swapErr)
		}
		wantOut := "OK: false\nRows checked: " + strconv.Itoa(rows) +
			"\nUnverifiable prefix: 0\nFirst broken row: -\ncheckpoints: 1\npin: none\n"
		wantErr := integrityFailedReasonPrefix + checkpointPinMismatch + "\n"
		if code != exitInvalid || stdout.String() != wantOut || stderr.String() != wantErr {
			t.Fatalf("swap verify = code %d stdout %q stderr %q, want 6 out %q err %q",
				code, stdout.String(), stderr.String(), wantOut, wantErr)
		}
	case <-verifyCtx.Done():
		unblockCheckpointPinFIFO(t, verifyPin)
		<-codes
		t.Fatal("runLogVerify blocked on a FIFO swapped after stat")
	}
}
