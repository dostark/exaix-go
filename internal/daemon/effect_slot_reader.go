package daemon

import (
	"context"
	"errors"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

// EffectSlotReader reads round-scoped effect slots through the run directory seam.
type EffectSlotReader struct {
	Runs RunDirectoryFactory
}

// NewEffectSlotReader builds the effect slot reader over a run directory factory.
func NewEffectSlotReader(runs RunDirectoryFactory) *EffectSlotReader {
	return &EffectSlotReader{Runs: runs}
}

// EffectSlot returns the stored bytes of the selected step and round effect slot.
//
//nolint:gocritic // Effect slot read returns bytes, presence and error.
func (r *EffectSlotReader) EffectSlot(
	ctx context.Context, runID leaf.RunID, step, round int,
) ([]byte, bool, error) {
	if r == nil || r.Runs == nil {
		return nil, false, ErrInvalidStartup
	}
	effectID, err := l1.EffectID(runID, step, round)
	if err != nil {
		return nil, false, err
	}
	slot, err := l1.NewRunSlot(l1.RunSlotEffect, string(effectID))
	if err != nil {
		return nil, false, err
	}
	directory, err := r.Runs(runID)
	if err != nil {
		return nil, false, err
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		if runErr, ok := errors.AsType[*l1.RunDirectoryError](err); ok &&
			runErr.Category == l1.RunErrorMissing {
			return nil, false, nil
		}
		return nil, false, err
	}
	return raw, true, nil
}
