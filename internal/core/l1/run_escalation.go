package l1

import (
	"bytes"
	"context"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// ParkForEscalation returns a park event only after the immutable escalation slot is published.
// The controller supplies the preallocated decision ID in the content and appends the event to the journal.
func (d *RunDirectory) ParkForEscalation(ctx context.Context, runDigest leaf.Digest, events []schemas.FactoryEvent,
	raw []byte, decisionRef leaf.DecisionID, policyRevision string,
) (l0.EscalationRaiseResult, error) {
	request, err := schemas.DecodeEscalation(raw, schemas.DefaultLimits())
	if err != nil {
		return l0.EscalationRaiseResult{}, err
	}
	result, err := l0.RaiseEscalation(leaf.RunID(d.runID), runDigest, events, request,
		leaf.Digest(contentDigest(raw)), decisionRef, policyRevision)
	if err != nil {
		return l0.EscalationRaiseResult{}, err
	}
	slot := RunSlot{Kind: RunSlotEscalation, Item: string(request.EscalationID)}
	published, err := d.PublishRunContent(ctx, slot, raw)
	if err != nil {
		return l0.EscalationRaiseResult{}, err
	}
	if published.Outcome == RunPublishUnchanged {
		existing, err := d.ReadRunContent(ctx, slot)
		if err != nil {
			return l0.EscalationRaiseResult{}, err
		}
		if !bytes.Equal(existing, raw) {
			return l0.EscalationRaiseResult{}, &RunDirectoryError{Category: RunErrorCorrupt}
		}
	}
	return result, nil
}
