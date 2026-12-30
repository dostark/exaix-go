package daemon

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// planDecisionCommand is the validated part of one plan decision request.
type planDecisionCommand struct {
	operation string
	runID     leaf.RunID
	digest    leaf.Digest
	requestID string
	feedback  string
}

// RunTx runs one plan decision transaction on the daemon journal.
// The underlying journal transaction uses BEGIN IMMEDIATE and refuses a second decision consumption.
func RunTx(
	ctx context.Context, journal RunJournal, fn func(l1.JournalTx) error,
) (l1.JournalAck, error) {
	return journal.WithWriteTx(ctx, fn)
}

func parsePlanDecision(
	req ControlRequest, operation string, feedbackRequired bool,
) (planDecisionCommand, error) {
	runID, runErr := leaf.ParseRunID(string(req.RunID))
	digest, digestErr := leaf.ParseDigest(string(req.PlanDigest))
	requestID, requestErr := leaf.ParseRequestID(req.RequestID)
	if errors.Join(runErr, digestErr, requestErr) != nil {
		return planDecisionCommand{}, refusePlan(PlanReasonBadRequest)
	}
	if feedbackRequired {
		if !ValidPlanFeedback(req.Feedback) {
			return planDecisionCommand{}, refusePlan(PlanReasonBadRequest)
		}
	} else if req.Feedback != "" {
		return planDecisionCommand{}, refusePlan(PlanReasonBadRequest)
	}
	return planDecisionCommand{
		operation: operation, runID: runID, digest: digest,
		requestID: string(requestID), feedback: req.Feedback,
	}, nil
}

// stalePlanDigestError carries the current plan revision of one stale digest refusal.
type stalePlanDigestError struct {
	digest   leaf.Digest
	revision int
}

// Error returns the stale plan digest refusal reason.
func (e *stalePlanDigestError) Error() string { return PlanReasonStaleDigest }

// resolveDecisionError records a stale digest audit row and maps a stale refusal to its reason.
func (c *PlanController) resolveDecisionError(
	ctx context.Context, command planDecisionCommand, run schemas.Run, err error,
) error {
	stale, ok := errors.AsType[*stalePlanDigestError](err)
	if !ok {
		return err
	}
	c.recordStaleDigest(ctx, command, run, stale.digest, stale.revision)
	return refusePlan(PlanReasonStaleDigest)
}

// recordStaleDigest appends one bounded plan.digest_stale audit row without changing run state.
func (c *PlanController) recordStaleDigest(
	ctx context.Context, command planDecisionCommand, run schemas.Run,
	currentDigest leaf.Digest, currentRevision int,
) {
	now := c.cfg.Clock().UTC()
	state := l1.PlanDigestStaleState{
		RunID: command.runID, RequestID: run.RequestID, ReplayRequestID: command.requestID,
		Operation: command.operation, PresentedPlanDigest: command.digest,
		CurrentPlanDigest: currentDigest, CurrentPlanRevision: currentRevision,
		RefusedAt: now.Format(PlanApprovalTimestampLayout),
	}
	raw, err := json.Marshal(state)
	if err == nil {
		_, err = l1.DecodePlanDigestStaleState(raw, schemas.DefaultLimits())
	}
	if err != nil {
		c.cfg.Logger.Error(recordAuditDegraded, fieldAction, EventPlanDigestStale)
		return
	}
	id, err := c.newID()
	if err != nil {
		c.cfg.Logger.Error(recordAuditDegraded, fieldAction, EventPlanDigestStale)
		return
	}
	input, err := approvalInput(id, EventPlanDigestStale, command.runID, now, state)
	if err != nil {
		c.cfg.Logger.Error(recordAuditDegraded, fieldAction, EventPlanDigestStale)
		return
	}
	if _, err = c.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{input}); err != nil {
		c.cfg.Logger.Error(recordAuditDegraded, fieldAction, EventPlanDigestStale)
	}
}
