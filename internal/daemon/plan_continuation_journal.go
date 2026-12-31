package daemon

import (
	"context"
	"encoding/json"
	"strings"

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
	return c.cfg.BindingChecker(ctx, *planning.binding)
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
	escalationID := c.newID()
	decisionID := c.newID()
	escalation := schemas.Escalation{
		EscalationID: leaf.EscalationID(escalationID), RunID: admitted.RunID, Kind: kind,
		RequiredDecision: schemas.RequiredDecision{Gate: leaf.DecisionGatePlan},
		Context:          reason, Options: []string{}, NotDone: []string{},
	}
	return c.parkEscalationBytes(ctx, admitted, escalation, leaf.DecisionID(decisionID), reason, extra...)
}

// parkEscalationEnvelope converts one Surface A escalation envelope and parks the run through the
// immutable escalation slot.
func (c *PlanContinuation) parkEscalationEnvelope(
	ctx context.Context, admitted AdmittedIngress, envelope schemas.EscalationEnvelope,
) error {
	escalationID := c.newID()
	decisionID := c.newID()
	result, err := envelope.ToEscalation(schemas.EscalationEnvelopeInput{
		EscalationID: leaf.EscalationID(escalationID), RunID: admitted.RunID,
		RequiredDecision: schemas.RequiredDecision{
			Gate: leaf.DecisionGatePlan, DecisionID: schemas.Set(leaf.DecisionID(decisionID)),
		},
		Context: escalationEnvelopeContext(envelope), NotDone: []string{},
	})
	if err != nil || result.Escalation.Kind == "" {
		return c.failRun(ctx, admitted, "plan_validation_failed")
	}
	reason := result.Escalation.Context
	if reason == "" {
		reason = string(result.Escalation.Kind)
	}
	return c.parkEscalationBytes(
		ctx, admitted, result.Escalation, leaf.DecisionID(decisionID), reason,
		fieldEscalationKind, string(result.Escalation.Kind))
}

func escalationEnvelopeContext(envelope schemas.EscalationEnvelope) string {
	parts := make([]string, 0, len(envelope.Questions))
	for _, question := range envelope.Questions {
		parts = append(parts, question.Prompt)
	}
	text := strings.Join(parts, " | ")
	if text == "" {
		text = string(envelope.Reason)
	}
	runes := []rune(text)
	if len(runes) > schemas.MaxControlEnvelopeTextChars {
		runes = runes[:schemas.MaxControlEnvelopeTextChars]
	}
	return string(runes)
}

func (c *PlanContinuation) parkEscalationBytes(
	ctx context.Context, admitted AdmittedIngress, escalation schemas.Escalation,
	decisionID leaf.DecisionID, reason string, extra ...any,
) error {
	events, err := c.runEvents(ctx, admitted.RunID)
	if err != nil {
		return err
	}
	raw, err := encodeEscalationRecord(escalation)
	if err != nil {
		return c.failRun(ctx, admitted, "park_failed")
	}
	runDir, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		return c.failRun(ctx, admitted, "park_failed")
	}
	result, err := runDir.ParkForEscalation(ctx, PlanReplyDigest(admitted.RunJSON), events, raw,
		decisionID, c.policyRevision())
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
		fieldEscalationID, string(escalation.EscalationID),
		fieldEscalationKind, string(escalation.Kind), fieldReasonCode, reason)
	c.cfg.Logger.Warn(RecordRunParked, append(attrs, extra...)...)
	return nil
}

// encodeEscalationRecord encodes one persisted escalation with strict schema keys.
func encodeEscalationRecord(escalation schemas.Escalation) ([]byte, error) {
	required := map[string]any{"gate": string(escalation.RequiredDecision.Gate)}
	if escalation.RequiredDecision.DecisionID.IsSet() {
		required["decision_id"] = string(escalation.RequiredDecision.DecisionID.Value)
	}
	options := escalation.Options
	if options == nil {
		options = []string{}
	}
	notDone := escalation.NotDone
	if notDone == nil {
		notDone = []string{}
	}
	raw, err := json.Marshal(map[string]any{
		"schema_version":    1,
		"escalation_id":     string(escalation.EscalationID),
		fieldRunID:          string(escalation.RunID),
		fieldEscalationKind: string(escalation.Kind),
		"required_decision": required,
		"context":           escalation.Context,
		"options":           options,
		"not_done":          notDone,
	})
	if err != nil {
		return nil, err
	}
	if _, err = schemas.DecodeEscalation(raw, schemas.DefaultLimits()); err != nil {
		return nil, err
	}
	return raw, nil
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
	ctx context.Context, action string, admitted AdmittedIngress, payload any,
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
	ctx context.Context, action string, admitted AdmittedIngress, payload any,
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
