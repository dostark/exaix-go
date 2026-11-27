package platform

import (
	"context"
	"slices"
	"sync"
)

// RunRoot exposes one managed root as the read, list and write store of a Factory run.
type RunRoot struct {
	reader    *RootReader
	lister    *RootLister
	publisher *RootPublisher
}

// NewRunRoot combines the capabilities of one grant. All three capabilities must be present.
func NewRunRoot(reader *RootReader, lister *RootLister, publisher *RootPublisher) (*RunRoot, error) {
	if reader == nil || lister == nil || publisher == nil ||
		reader.entry != publisher.entry || lister.entry != publisher.entry {
		return nil, ErrInvalidGrant
	}
	return &RunRoot{reader: reader, lister: lister, publisher: publisher}, nil
}

// ReadRunFile returns one regular file below the root.
func (r *RunRoot) ReadRunFile(ctx context.Context, name string) ([]byte, error) {
	return r.reader.Read(ctx, name)
}

// ListRunFiles returns the sorted names in one directory below the root.
func (r *RunRoot) ListRunFiles(ctx context.Context, dir string) ([]string, error) {
	entries, err := r.lister.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	return runFileNames(entries), nil
}

func runFileNames(entries []ListedEntry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	slices.Sort(names)
	return names
}

// WriteRunFile stores one regular file below the root.
func (r *RunRoot) WriteRunFile(ctx context.Context, name string, data []byte) error {
	return r.publisher.Write(ctx, name, data)
}

// RemoveRunTemp removes one writer temporary below the run root.
func (r *RunRoot) RemoveRunTemp(ctx context.Context, name string) error {
	return r.publisher.RemoveTemp(ctx, name)
}

// RunRecoveryFiles is the read, list and temporary removal facet of a locked run root.
type RunRecoveryFiles interface {
	ReadRunFile(ctx context.Context, name string) ([]byte, error)
	ListRunFiles(ctx context.Context, dir string) ([]string, error)
	RemoveRunTemp(ctx context.Context, name string) error
}

// WithWriterLock runs fn with the writer lock and the active generation lease.
// Revocation cancels the callback context. The file facet expires when fn returns.
func (r *RunRoot) WithWriterLock(ctx context.Context, fn func(context.Context, RunRecoveryFiles) error) error {
	return r.publisher.WithWriterLock(ctx, func() error {
		entry := r.publisher.entry
		recoveryCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := entry.cancelOnRetirement(cancel)
		defer stop()
		if err := entry.recoveryContext.Err(); err != nil {
			return err
		}
		scope := &runRecoveryScope{files: entry.files}
		defer scope.close()
		return fn(recoveryCtx, scope)
	})
}

type runRecoveryScope struct {
	mu    sync.RWMutex
	files *rootFiles
}

func (s *runRecoveryScope) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files = nil
}

func (s *runRecoveryScope) ReadRunFile(ctx context.Context, name string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.files == nil {
		return nil, ErrAccessDenied
	}
	data, _, err := s.files.readFile(ctx, name, MaxScopedFileBytes)
	return data, err
}

func (s *runRecoveryScope) ListRunFiles(ctx context.Context, dir string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.files == nil {
		return nil, ErrAccessDenied
	}
	entries, err := s.files.listDirectory(ctx, dir)
	if err != nil {
		return nil, err
	}
	return runFileNames(entries), nil
}

func (s *runRecoveryScope) RemoveRunTemp(ctx context.Context, name string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.files == nil {
		return ErrAccessDenied
	}
	return s.files.removeTemp(ctx, name)
}

// EnsureRunDir creates one directory below the root when it is absent.
func (r *RunRoot) EnsureRunDir(ctx context.Context, dir string) error {
	return r.publisher.EnsureDir(ctx, dir)
}
