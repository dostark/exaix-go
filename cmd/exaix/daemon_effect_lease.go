package main

import (
	"context"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
)

var (
	_ l1.RunWriterLock = runEffectLease{}
	_ l1.EffectLease   = runEffectLease{}
)

// runEffectLease holds the run root writer lock around one effect callback.
type runEffectLease struct {
	root *platform.RunRoot
}

// WithWriterLock runs fn under the run root writer lock and active generation lease.
func (l runEffectLease) WithWriterLock(
	ctx context.Context, fn func(context.Context) error,
) error {
	if l.root == nil || fn == nil {
		return daemon.ErrInvalidStartup
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.root.WithWriterLock(ctx, func(inner context.Context, _ platform.RunRecoveryFiles) error {
		if err := inner.Err(); err != nil {
			return err
		}
		return fn(inner)
	})
}

// Hold runs fn under the run root writer lock.
func (l runEffectLease) Hold(ctx context.Context, fn func() error) error {
	if fn == nil {
		return daemon.ErrInvalidStartup
	}
	return l.WithWriterLock(ctx, func(context.Context) error { return fn() })
}
