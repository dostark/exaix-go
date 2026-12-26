package daemon

import (
	"context"
	"encoding/json"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func (c *PlanContinuation) failRun(ctx context.Context, admitted AdmittedIngress, reason string) error {
	return c.failRunWith(ctx, admitted, reason)
}

func (c *PlanContinuation) failRunWith(
	ctx context.Context, admitted AdmittedIngress, reason string, extraEvents ...string,
) error {
	digest := PlanReplyDigest(admitted.RunJSON)
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		events, err := tx.RunEvents(admitted.RunID)
		if err != nil {
			return err
		}
		event, err := l0.TransitionRunState(admitted.RunID, digest, events, leaf.RunStateFailed)
		if err != nil {
			return err
		}
		entry := l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, Timestamp: c.cfg.Clock(),
			},
			Event: event,
		}
		if err := tx.AppendFactoryEvents(admitted.RunID, []l1.FactoryJournalEntry{entry}); err != nil {
			return err
		}
		inputs := []l1.JournalInput{c.journalRow(admitted, EventRequestFailed, map[string]any{
			fieldReasonCode: reason,
		})}
		for _, extra := range extraEvents {
			inputs = append(inputs, c.journalRow(admitted, extra, map[string]any{fieldReasonCode: reason}))
		}
		return tx.AppendInputs(inputs)
	})
	if err != nil {
		c.cfg.Logger.Error(RecordRunFailed, fieldRunID, string(admitted.RunID), fieldReasonCode, reason)
		return err
	}
	c.cfg.Logger.Error(RecordRunFailed, fieldRunID, string(admitted.RunID), fieldReasonCode, reason)
	return nil
}

// bindingRefusal rechecks the binding of a portal run. A run without a portal has no binding to check.
func (c *PlanContinuation) bindingRefusal(ctx context.Context, planning planContextOutcome) string {
	if planning.binding == nil {
		return ""
	}
	return c.cfg.BindingChecker.BindingRefusal(ctx, *planning.binding)
}

// parkStaleBinding parks a portal run whose binding the broker refused, and logs the broker reason.
func (c *PlanContinuation) parkStaleBinding(ctx context.Context, admitted AdmittedIngress, refusal string) error {
	return c.parkRunWith(ctx, admitted, reasonPortalBindingStale, leaf.EscalationKindAccessDenied,
		fieldBindingRefusal, refusal)
}

func (c *PlanContinuation) parkRun(
	ctx context.Context, admitted AdmittedIngress, reason string, kind leaf.EscalationKind,
) error {
	return c.parkRunWith(ctx, admitted, reason, kind)
}

// parkRunWith parks the run and adds the extra key-value pairs to the run.parked record.
func (c *PlanContinuation) parkRunWith(
	ctx context.Context, admitted AdmittedIngress, reason string, kind leaf.EscalationKind, extra ...any,
) error {
	events, err := c.runEvents(ctx, admitted.RunID)
	if err != nil {
		return err
	}
	escalationID := c.newID()
	decisionID := c.newID()
	raw := encodeEscalation(admitted.RunID, escalationID, kind, reason)
	runDir, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		return c.failRun(ctx, admitted, "park_failed")
	}
	result, err := runDir.ParkForEscalation(ctx, PlanReplyDigest(admitted.RunJSON), events, raw,
		leaf.DecisionID(decisionID), c.policyRevision())
	if err != nil {
		return c.failRun(ctx, admitted, "park_failed")
	}
	_, err = c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		entry := l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, Timestamp: c.cfg.Clock(),
			},
			Event: result.RunEvent,
		}
		if appendErr := tx.AppendFactoryEvents(admitted.RunID, []l1.FactoryJournalEntry{entry}); appendErr != nil {
			return appendErr
		}
		if result.Security == nil {
			return nil
		}
		input, inputErr := l1.SecurityJournalInput(*result.Security)
		if inputErr != nil {
			return inputErr
		}
		input.ID, input.TraceID = c.newID(), admitted.TraceID
		input.Actor, input.Timestamp = daemonActor, c.cfg.Clock()
		return tx.AppendInputs([]l1.JournalInput{input})
	})
	if err != nil {
		c.cfg.Logger.Error(RecordRunFailed, fieldRunID, string(admitted.RunID), fieldReasonCode, reason)
		return err
	}
	attrs := make([]any, 0, parkedRecordAttrs+len(extra))
	attrs = append(attrs, fieldRunID, string(admitted.RunID),
		fieldEscalationID, escalationID, fieldEscalationKind, string(kind), fieldReasonCode, reason)
	c.cfg.Logger.Warn(RecordRunParked, append(attrs, extra...)...)
	return nil
}

func (c *PlanContinuation) runEvents(
	ctx context.Context, runID leaf.RunID,
) ([]schemas.FactoryEvent, error) {
	var events []schemas.FactoryEvent
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		found, err := tx.RunEvents(runID)
		if err != nil {
			return err
		}
		events = found
		return nil
	})
	return events, err
}

func (c *PlanContinuation) policyRevision() string { return policyRevisionOf(c.cfg.PolicyRevision) }

func encodeEscalation(
	runID leaf.RunID, escalationID string, kind leaf.EscalationKind, reason string,
) []byte {
	raw, _ := json.Marshal(map[string]any{
		"schema_version":    1,
		"escalation_id":     escalationID,
		fieldRunID:          string(runID),
		fieldEscalationKind: string(kind),
		"required_decision": map[string]any{
			"gate": string(leaf.DecisionGatePlan),
		},
		"context":  reason,
		"options":  []string{},
		"not_done": []string{},
	})
	return raw
}

func (c *PlanContinuation) journalRow(
	admitted AdmittedIngress, action string, payload map[string]any,
) l1.JournalInput {
	encoded, _ := json.Marshal(payload)
	return l1.JournalInput{
		ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, ActionType: action,
		Payload: encoded, Timestamp: c.cfg.Clock(),
	}
}

// runEnrichment returns the stored enrichment of one admitted run. A missing or unreadable slot keeps the original.
func (c *PlanContinuation) runEnrichment(ctx context.Context, runID leaf.RunID) string {
	run, err := c.cfg.Runs(runID)
	if err != nil {
		return ""
	}
	slot, err := l1.NewRunSlot(l1.RunSlotRequest, slotRequestEnriched)
	if err != nil {
		return ""
	}
	raw, err := run.ReadRunContent(ctx, slot)
	if err != nil {
		return ""
	}
	return string(raw)
}

func (c *PlanContinuation) append(
	ctx context.Context, action string, admitted AdmittedIngress, payload map[string]any,
) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	row := l1.JournalInput{
		ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, ActionType: action,
		Payload: encoded, Timestamp: c.cfg.Clock(),
	}
	if _, err = c.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{row}); err != nil {
		c.cfg.Logger.Error(recordRunRefused, fieldReasonCode, reasonAuditUnavailable, fieldEvent, action)
	}
}

func (c *PlanContinuation) appendRequired(
	ctx context.Context, action string, admitted AdmittedIngress, payload map[string]any,
) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	row := l1.JournalInput{
		ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, ActionType: action,
		Payload: encoded, Timestamp: c.cfg.Clock(),
	}
	if _, err = c.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{row}); err != nil {
		c.cfg.Logger.Error(recordRunRefused, fieldReasonCode, reasonAuditUnavailable, fieldEvent, action)
		return err
	}
	return nil
}

func (c *PlanContinuation) newID() string {
	id, err := c.cfg.NewID()
	if err != nil {
		return ""
	}
	return id
}
