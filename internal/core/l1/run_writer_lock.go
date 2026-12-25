package l1

import "context"

// RunWriterLock serializes writers over one managed run root.
type RunWriterLock interface {
	WithWriterLock(ctx context.Context, fn func(context.Context) error) error
}
