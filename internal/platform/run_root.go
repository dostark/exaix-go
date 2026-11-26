package platform

import (
	"context"
	"slices"
)

// RunRoot exposes one managed root as the read, list and write store of a Factory run.
type RunRoot struct {
	reader    *RootReader
	lister    *RootLister
	publisher *RootPublisher
}

// NewRunRoot combines the capabilities of one grant. All three capabilities must be present.
func NewRunRoot(reader *RootReader, lister *RootLister, publisher *RootPublisher) (*RunRoot, error) {
	if reader == nil || lister == nil || publisher == nil {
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
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	slices.Sort(names)
	return names, nil
}

// WriteRunFile stores one regular file below the root.
func (r *RunRoot) WriteRunFile(ctx context.Context, name string, data []byte) error {
	return r.publisher.Write(ctx, name, data)
}

// EnsureRunDir creates one directory below the root when it is absent.
func (r *RunRoot) EnsureRunDir(ctx context.Context, dir string) error {
	return r.publisher.EnsureDir(ctx, dir)
}
