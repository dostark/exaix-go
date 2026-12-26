//go:build linux

package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func runWatcherTicks(
	t *testing.T, watcher *DirWatcher, ticks chan time.Time, steps func(tick func()),
) []DirChange {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var reported []DirChange
	done := make(chan error, 1)
	go func() {
		done <- watcher.Run(ctx, func(ch DirChange) error {
			reported = append(reported, ch)
			return nil
		})
	}()
	tick := func() {
		ticks <- time.Now()
		// Send a second tick barrier only when caller asks; synchronize by sending on unbuffered chan.
	}
	steps(tick)
	cancel()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("watcher.Run: %v", err)
	}
	return reported
}

func mustWriteWatchFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func openTestDirWatcher(t *testing.T, dir string, opts DirWatchOptions) *DirWatcher {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	watcher, err := OpenDirWatcherAt(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = watcher.Close() })
	return watcher
}

func TestDirWatcherReportsStableChanges(t *testing.T) {
	dir := t.TempDir()
	mustWriteWatchFile(t, filepath.Join(dir, "baseline.md"), "initial")

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	readClock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	ticks := make(chan time.Time)
	watcher := openTestDirWatcher(t, dir, DirWatchOptions{
		Debounce:       200 * time.Millisecond,
		StabilityCheck: true,
		Clock:          readClock,
		Ticks:          ticks,
	})
	if err := watcher.Baseline(t.Context()); err != nil {
		t.Fatal(err)
	}

	var got []DirChange
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- watcher.Run(ctx, func(ch DirChange) error {
			got = append(got, ch)
			return nil
		})
	}()
	stepTick := func(advance time.Duration) {
		clockMu.Lock()
		now = now.Add(advance)
		tVal := now
		clockMu.Unlock()
		ticks <- tVal
		ticks <- tVal
	}

	mustWriteWatchFile(t, filepath.Join(dir, "req1.md"), "hello")
	stepTick(0)
	stepTick(250 * time.Millisecond)

	mustWriteWatchFile(t, filepath.Join(dir, "req1.md"), "hello world")
	stepTick(50 * time.Millisecond)
	stepTick(250 * time.Millisecond)

	if err := os.Remove(filepath.Join(dir, "req1.md")); err != nil {
		t.Fatal(err)
	}
	stepTick(50 * time.Millisecond)
	mustWriteWatchFile(t, filepath.Join(dir, "req1.md"), "re-added")
	stepTick(50 * time.Millisecond)
	stepTick(250 * time.Millisecond)

	tmpFile := filepath.Join(t.TempDir(), "staged.tmp")
	mustWriteWatchFile(t, tmpFile, "renamed")
	if err := os.Rename(tmpFile, filepath.Join(dir, "req2.md")); err != nil {
		t.Fatal(err)
	}
	stepTick(50 * time.Millisecond)
	stepTick(250 * time.Millisecond)

	mustWriteWatchFile(t, filepath.Join(dir, "zero.md"), "")
	stepTick(50 * time.Millisecond)
	stepTick(250 * time.Millisecond)

	mustWriteWatchFile(t, filepath.Join(dir, "grow.md"), "a")
	stepTick(50 * time.Millisecond)
	mustWriteWatchFile(t, filepath.Join(dir, "grow.md"), "ab")
	stepTick(150 * time.Millisecond)
	mustWriteWatchFile(t, filepath.Join(dir, "grow.md"), "abc")
	stepTick(150 * time.Millisecond)
	stepTick(250 * time.Millisecond)

	cancel()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("Run: %v", err)
	}

	want := []DirChange{
		{Name: "req1.md", Size: 5},
		{Name: "req1.md", Size: 11},
		{Name: "req1.md", Size: 8},
		{Name: "req2.md", Size: 7},
		{Name: "grow.md", Size: 3},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("change[%d]=%+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestDirWatcherIgnoresRefusedEntries(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	ticks := make(chan time.Time)
	watcher := openTestDirWatcher(t, dir, DirWatchOptions{
		Debounce:       0,
		StabilityCheck: false,
		Clock:          func() time.Time { return now },
		Ticks:          ticks,
	})
	if err := watcher.Baseline(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Symlink, directory, named pipe, dot file, other extension.
	target := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.md"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hidden.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if isValidWatchedName(strings.Repeat("a", 253) + ".md") {
		t.Fatal("expected >255-byte name to be refused")
	}

	got := runWatcherTicks(t, watcher, ticks, func(tick func()) {
		tick()
		tick()
	})
	if len(got) != 0 {
		t.Fatalf("expected 0 reported changes for refused entries, got %+v", got)
	}
}

func TestDirWatcherBoundsEntries(t *testing.T) {
	dir := t.TempDir()
	for i := range MaxListEntries + 1 {
		name := filepath.Join(dir, "f"+string(rune('a'+(i%26)))+"_"+string(rune('0'+(i/26)%10))+
			"_"+string(rune('0'+(i/260)%10))+".txt")
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	watcher := openTestDirWatcher(t, dir, DirWatchOptions{StabilityCheck: false})
	if err := watcher.Baseline(t.Context()); !errors.Is(err, ErrListTooLarge) {
		t.Fatalf("Baseline on %d entries: err=%v, want ErrListTooLarge", MaxListEntries+1, err)
	}
}
