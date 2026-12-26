package journalstore

import (
	"context"
	"errors"

	"github.com/dostark/exaix-go/internal/leaf"
)

// ErrRunSlotReaderMissing reports a progress read that needs an effect slot and has no bound reader.
var ErrRunSlotReaderMissing = errors.New("run_slot_reader_missing")

// RunSlotReader reads one round-scoped effect slot through the run-directory seam.
type RunSlotReader interface {
	EffectSlot(ctx context.Context, runID leaf.RunID, step, round int) ([]byte, bool, error)
}

// SetRunSlotReader binds the effect slot reader used by RunStepProgress.
func (s *Store) SetRunSlotReader(reader RunSlotReader) {
	if s == nil {
		return
	}
	s.runSlots = reader
}
