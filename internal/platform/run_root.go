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
	mapper    RunNameMapper
}

// RunNameMapper maps a logical run store name into the granted runs subtree.
type RunNameMapper func(name string) (string, error)

// NewRunRoot combines the capabilities of one grant. All three capabilities must be present.
// An optional mapper strips the logical runs prefix before the scoped facets see the name.
func NewRunRoot(
	reader *RootReader, lister *RootLister, publisher *RootPublisher, mappers ...RunNameMapper,
) (*RunRoot, error) {
	if reader == nil || lister == nil || publisher == nil ||
		reader.entry != publisher.entry || lister.entry != publisher.entry {
		return nil, ErrInvalidGrant
	}
	var mapper RunNameMapper
	if len(mappers) > 0 {
		mapper = mappers[0]
	}
	return &RunRoot{reader: reader, lister: lister, publisher: publisher, mapper: mapper}, nil
}

func (r *RunRoot) name(logical string) (string, error) {
	if r.mapper == nil {
		return logical, nil
	}
	return r.mapper(logical)
}

// ReadRunFile returns one regular file below the root.
func (r *RunRoot) ReadRunFile(ctx context.Context, name string) ([]byte, error) {
	mapped, err := r.name(name)
	if err != nil {
		return nil, err
	}
	return r.reader.Read(ctx, mapped)
}

// ListRunFiles returns the sorted names in one directory below the root.
func (r *RunRoot) ListRunFiles(ctx context.Context, dir string) ([]string, error) {
	mapped, err := r.name(dir)
	if err != nil {
		return nil, err
	}
	entries, err := r.lister.List(ctx, mapped)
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
	mapped, err := r.name(name)
	if err != nil {
		return err
	}
	return r.publisher.Write(ctx, mapped, data)
}

// RemoveRunTemp removes one writer temporary below the run root.
func (r *RunRoot) RemoveRunTemp(ctx context.Context, name string) error {
	mapped, err := r.name(name)
	if err != nil {
		return err
	}
	return r.publisher.RemoveTemp(ctx, mapped)
}

// RemoveRunFile removes one regular file below the run root with the writer lock and lease held.
func (r *RunRoot) RemoveRunFile(ctx context.Context, name string) error {
	mapped, err := r.name(name)
	if err != nil {
		return err
	}
	return r.publisher.removeRegularFile(ctx, mapped)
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
		scope := &runRecoveryScope{files: entry.files, mapper: r.mapper}
		defer scope.close()
		return fn(recoveryCtx, scope)
	})
}

type runRecoveryScope struct {
	mu     sync.RWMutex
	files  *rootFiles
	mapper RunNameMapper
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
	mapped, mapErr := s.mapName(name)
	if mapErr != nil {
		return nil, mapErr
	}
	data, _, err := s.files.readFile(ctx, mapped, MaxScopedFileBytes)
	return data, err
}

func (s *runRecoveryScope) ListRunFiles(ctx context.Context, dir string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.files == nil {
		return nil, ErrAccessDenied
	}
	mapped, mapErr := s.mapName(dir)
	if mapErr != nil {
		return nil, mapErr
	}
	entries, err := s.files.listDirectory(ctx, mapped)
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
	mapped, mapErr := s.mapName(name)
	if mapErr != nil {
		return mapErr
	}
	return s.files.removeTemp(ctx, mapped)
}

// EnsureRunDir creates one directory below the root when it is absent.
func (r *RunRoot) EnsureRunDir(ctx context.Context, dir string) error {
	mapped, err := r.name(dir)
	if err != nil {
		return err
	}
	return r.publisher.EnsureDir(ctx, mapped)
}

func (s *runRecoveryScope) mapName(name string) (string, error) {
	if s.mapper == nil {
		return name, nil
	}
	return s.mapper(name)
}
