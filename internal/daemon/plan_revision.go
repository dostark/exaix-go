package daemon

import (
	"context"
	"errors"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

var (
	errPlanRevisionMissing = errors.New("plan_revision_missing")
	errPlanRevisionCorrupt = errors.New("plan_revision_corrupt")
)

// resolvedPlan is the active plan revision of one run and its verified bytes.
type resolvedPlan struct {
	revision int
	digest   leaf.Digest
	raw      []byte
}

// resolveActivePlan reads the highest committed plan revision of one run and verifies its slot bytes.
func resolveActivePlan(
	ctx context.Context, revisions l1.PlanRevisionReader, directory *l1.RunDirectory, runID leaf.RunID,
) (resolvedPlan, error) {
	states, err := revisions.PlanRevisions(ctx, runID)
	if err != nil {
		return resolvedPlan{}, err
	}
	if len(states) == 0 {
		return resolvedPlan{}, errPlanRevisionMissing
	}
	highest := 0
	digests := make(map[int]leaf.Digest, len(states))
	for _, state := range states {
		if state.RunID != runID || !planRevisionValid(state.PlanRevision) {
			return resolvedPlan{}, errPlanRevisionCorrupt
		}
		if previous, seen := digests[state.PlanRevision]; seen && previous != state.PlanDigest {
			return resolvedPlan{}, errPlanRevisionCorrupt
		}
		digests[state.PlanRevision] = state.PlanDigest
		if state.PlanRevision > highest {
			highest = state.PlanRevision
		}
	}
	slot, err := planRevisionSlot(highest)
	if err != nil {
		return resolvedPlan{}, errPlanRevisionCorrupt
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return resolvedPlan{}, err
	}
	if PlanReplyDigest(raw) != digests[highest] {
		return resolvedPlan{}, errPlanRevisionCorrupt
	}
	return resolvedPlan{revision: highest, digest: digests[highest], raw: raw}, nil
}

// journalTxRevisions adapts one journal transaction to the plan revision reader.
type journalTxRevisions struct{ tx l1.JournalTx }

// PlanRevisions returns the committed plan revision rows of one run inside the transaction.
func (r journalTxRevisions) PlanRevisions(
	_ context.Context, runID leaf.RunID,
) ([]l1.PlanRevisionState, error) {
	return r.tx.PlanRevisions(runID)
}

func planRevisionValid(revision int) bool {
	return revision >= 1 && revision <= l1.MaxPlanRevisions
}

func planRevisionSlot(revision int) (l1.RunSlot, error) {
	item, err := l1.PlanSlotItemForRevision(revision)
	if err != nil {
		return l1.RunSlot{}, err
	}
	return l1.NewRunSlot(l1.RunSlotPlan, item)
}

// planSlotError reports whether err is one run directory slot error with the given category.
func planSlotError(err error, category string) bool {
	runErr, ok := errors.AsType[*l1.RunDirectoryError](err)
	return ok && runErr.Category == category
}

// planLoadError maps a plan resolution failure to the plan control refusal reason.
func planLoadError(err error) error {
	switch {
	case errors.Is(err, errPlanRevisionMissing), planSlotError(err, l1.RunErrorMissing):
		return refusePlan(PlanReasonNotFound)
	case errors.Is(err, errPlanRevisionCorrupt), planSlotError(err, l1.RunErrorCorrupt):
		return refusePlan(PlanReasonApprovalBindingMissing)
	default:
		return err
	}
}

// runContentRefusal maps a missing or corrupt run slot to the recovery refusal reason.
func runContentRefusal(err error) (string, bool) {
	runErr, ok := errors.AsType[*l1.RunDirectoryError](err)
	if !ok || (runErr.Category != l1.RunErrorMissing && runErr.Category != l1.RunErrorCorrupt) {
		return "", false
	}
	return PlanReasonRunContentUnrecoverable, true
}

// planBindingError maps a plan resolution failure to a lost approval binding.
func planBindingError(err error) bool {
	if _, ok := runContentRefusal(err); ok {
		return true
	}
	return errors.Is(err, errPlanRevisionMissing) || errors.Is(err, errPlanRevisionCorrupt) ||
		planSlotError(err, l1.RunErrorInvalidSlot)
}
