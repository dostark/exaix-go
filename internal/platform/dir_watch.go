package platform

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultDirScanInterval is the default polling interval for directory snapshots.
	DefaultDirScanInterval = 500 * time.Millisecond
	requestDirMode         = 0o750
	watchedExtension       = ".md"
	maxWatchedNameBytes    = 255
	dotPrefix              = "."
)

var (
	// ErrWatchPathUnsafe reports a workspace or requests path that escapes the root or crosses a symlink.
	ErrWatchPathUnsafe = errors.New("watch_path_unsafe")
	// ErrWatchRetry signals that a reported change could not be acknowledged due to transient contention.
	ErrWatchRetry = errors.New("watch_retry")
)

// DirChange describes one stable new or modified regular Markdown file detected in a watched directory.
type DirChange struct {
	Name string
	Size int64
}

// DirWatchOptions configures a polling directory watcher.
type DirWatchOptions struct {
	Interval       time.Duration
	Debounce       time.Duration
	StabilityCheck bool
	Clock          func() time.Time
	Ticks          <-chan time.Time
}

type watchedEntry struct {
	size      int64
	modTime   time.Time
	firstSeen time.Time
	reported  bool
}

// DirWatcher polls one directory through os.Root and reports stable regular Markdown file changes.
type DirWatcher struct {
	root           *os.Root
	interval       time.Duration
	debounce       time.Duration
	stabilityCheck bool
	clock          func() time.Time
	ticks          <-chan time.Time
	tracked        map[string]watchedEntry
}

// EnsureLocalDir validates each authored path segment, creates missing directories (0750) via os.OpenRoot,
// and refuses symlinks or non-directory components along the path.
func EnsureLocalDir(root string, segments ...string) (absPath, relPath string, err error) {
	dir, relative, err := OpenLocalDir(root, segments...)
	if err != nil {
		return "", "", err
	}
	_ = dir.Close()
	return filepath.Join(root, filepath.FromSlash(relative)), relative, nil
}

// OpenLocalDir creates missing local directories and returns the verified directory handle.
// The caller closes the handle. Each path component must be a directory without a symlink.
func OpenLocalDir(root string, segments ...string) (*os.Root, string, error) {
	parts, err := splitLocalSegments(segments)
	if err != nil {
		return nil, "", err
	}
	current, err := os.OpenRoot(root)
	if err != nil {
		return nil, "", ErrWatchPathUnsafe
	}
	for _, part := range parts {
		next, openErr := openLocalComponent(current, part)
		_ = current.Close()
		if openErr != nil {
			return nil, "", openErr
		}
		current = next
	}
	return current, strings.Join(parts, "/"), nil
}

func splitLocalSegments(segments []string) ([]string, error) {
	if len(segments) == 0 {
		return nil, ErrWatchPathUnsafe
	}
	var all []string
	for _, seg := range segments {
		if seg == "" || seg == dotPrefix || !filepath.IsLocal(seg) {
			return nil, ErrWatchPathUnsafe
		}
		cleaned := filepath.ToSlash(filepath.Clean(seg))
		if cleaned == "" || cleaned == dotPrefix ||
			strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") {
			return nil, ErrWatchPathUnsafe
		}
		for part := range strings.SplitSeq(cleaned, "/") {
			if part == "" || part == dotPrefix || part == ".." {
				return nil, ErrWatchPathUnsafe
			}
			all = append(all, part)
		}
	}
	return all, nil
}

func openLocalComponent(parent *os.Root, part string) (*os.Root, error) {
	info, err := parent.Lstat(part)
	if errors.Is(err, fs.ErrNotExist) {
		if mkErr := parent.Mkdir(part, requestDirMode); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
			return nil, ErrWatchPathUnsafe
		}
		info, err = parent.Lstat(part)
	}
	if err != nil || !info.IsDir() {
		return nil, ErrWatchPathUnsafe
	}
	dir, err := parent.OpenRoot(part)
	if err != nil {
		return nil, ErrWatchPathUnsafe
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = dir.Close()
		return nil, ErrWatchPathUnsafe
	}
	return dir, nil
}

// OpenDirWatcher opens dir through os.OpenRoot and returns a polling watcher.
func OpenDirWatcher(dir string, opts DirWatchOptions) (*DirWatcher, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return newDirWatcher(root, opts), nil
}

// OpenDirWatcherAt watches the verified directory and owns a separate handle to it.
func OpenDirWatcherAt(dir *os.Root, opts DirWatchOptions) (*DirWatcher, error) {
	root, err := dir.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	return newDirWatcher(root, opts), nil
}

func newDirWatcher(root *os.Root, opts DirWatchOptions) *DirWatcher {
	interval := opts.Interval
	if interval <= 0 {
		interval = DefaultDirScanInterval
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	return &DirWatcher{
		root:           root,
		interval:       interval,
		debounce:       opts.Debounce,
		stabilityCheck: opts.StabilityCheck,
		clock:          clock,
		ticks:          opts.Ticks,
		tracked:        make(map[string]watchedEntry),
	}
}

// Close releases the underlying os.Root directory handle.
func (w *DirWatcher) Close() error {
	if w == nil || w.root == nil {
		return nil
	}
	return w.root.Close()
}

// Baseline snapshots all currently existing watched entries so they are not reported as new changes.
func (w *DirWatcher) Baseline(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	snapshot, err := w.snapshotDir()
	if err != nil {
		return err
	}
	now := w.clock()
	for name, info := range snapshot {
		w.tracked[name] = watchedEntry{
			size:      info.Size(),
			modTime:   info.ModTime(),
			firstSeen: now,
			reported:  true,
		}
	}
	return nil
}

// Run polls the watched directory on each tick until ctx is canceled or a fatal scan/report error occurs.
func (w *DirWatcher) Run(ctx context.Context, report func(DirChange) error) error {
	tickCh := w.ticks
	if tickCh == nil {
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()
		tickCh = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tickCh:
			if err := w.scanOnce(ctx, report); err != nil {
				return err
			}
		}
	}
}

func (w *DirWatcher) scanOnce(ctx context.Context, report func(DirChange) error) error {
	select {
	case <-ctx.Done():
		return nil
	default:
	}
	snapshot, err := w.snapshotDir()
	if err != nil {
		return err
	}
	for name := range w.tracked {
		if _, exists := snapshot[name]; !exists {
			delete(w.tracked, name)
		}
	}
	names := make([]string, 0, len(snapshot))
	for name := range snapshot {
		names = append(names, name)
	}
	slices.Sort(names)

	now := w.clock()
	for _, name := range names {
		if err := w.evaluateEntry(name, snapshot[name], now, report); err != nil {
			return err
		}
	}
	return nil
}

func (w *DirWatcher) evaluateEntry(
	name string, info fs.FileInfo, now time.Time, report func(DirChange) error,
) error {
	size := info.Size()
	modTime := info.ModTime()
	prev, existed := w.tracked[name]
	same := existed && prev.size == size && prev.modTime.Equal(modTime)
	if same && prev.reported {
		return nil
	}
	if !w.stabilityCheck {
		return w.reportEntry(name, size, modTime, now, report)
	}
	if size == 0 {
		w.tracked[name] = watchedEntry{size: 0, modTime: modTime, firstSeen: now, reported: false}
		return nil
	}
	if !same {
		w.tracked[name] = watchedEntry{size: size, modTime: modTime, firstSeen: now, reported: false}
		return nil
	}
	if now.Sub(prev.firstSeen) < w.debounce {
		return nil
	}
	return w.reportEntry(name, size, modTime, prev.firstSeen, report)
}

func (w *DirWatcher) reportEntry(
	name string, size int64, modTime, firstSeen time.Time, report func(DirChange) error,
) error {
	err := report(DirChange{Name: name, Size: size})
	if err == nil {
		w.tracked[name] = watchedEntry{size: size, modTime: modTime, firstSeen: firstSeen, reported: true}
		return nil
	}
	if errors.Is(err, ErrWatchRetry) {
		w.tracked[name] = watchedEntry{size: size, modTime: modTime, firstSeen: firstSeen, reported: false}
		return nil
	}
	return err
}

func (w *DirWatcher) snapshotDir() (map[string]fs.FileInfo, error) {
	dir, err := w.root.Open(dotPrefix)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()

	entries, err := dir.ReadDir(MaxListEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > MaxListEntries {
		return nil, ErrListTooLarge
	}
	out := make(map[string]fs.FileInfo, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !isValidWatchedName(name) {
			continue
		}
		info, statErr := w.root.Lstat(name)
		if errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		if statErr != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		out[name] = info
	}
	return out, nil
}

func isValidWatchedName(name string) bool {
	if name == "" || len(name) > maxWatchedNameBytes {
		return false
	}
	if strings.HasPrefix(name, dotPrefix) || !strings.HasSuffix(name, watchedExtension) {
		return false
	}
	if len(name) == len(watchedExtension) {
		return false
	}
	return utf8.ValidString(name)
}
