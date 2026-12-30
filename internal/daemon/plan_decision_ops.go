package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Reject cancels one run that waits for the exact stored plan revision.
func (c *PlanController) Reject(ctx context.Context, req ControlRequest) ControlResponse {
	if req.Peer.UID != c.cfg.OwnerUID {
		return c.planResponse(PlanResult{}, refusePlan(PlanReasonUnauthorized))
	}
	return c.planResponse(c.reject(ctx, req))
}

// Revise returns one run with an exact plan revision to planning with operator feedback.
func (c *PlanController) Revise(ctx context.Context, req ControlRequest) ControlResponse {
	if req.Peer.UID != c.cfg.OwnerUID {
		return c.planResponse(PlanResult{}, refusePlan(PlanReasonUnauthorized))
	}
	return c.planResponse(c.revise(ctx, req))
}

func (c *PlanController) reject(ctx context.Context, req ControlRequest) (PlanResult, error) {
	command, err := parsePlanDecision(req, l1.PlanOperationReject, false)
	if err != nil {
		return PlanResult{}, err
	}
	return c.decidePlan(ctx, command)
}

func (c *PlanController) revise(ctx context.Context, req ControlRequest) (PlanResult, error) {
	command, err := parsePlanDecision(req, l1.PlanOperationRevise, true)
	if err != nil {
		return PlanResult{}, err
	}
	return c.decidePlan(ctx, command)
}

func (c *PlanController) decidePlan(ctx context.Context, command planDecisionCommand) (PlanResult, error) {
	select {
	case c.approving <- struct{}{}:
		defer func() { <-c.approving }()
	case <-ctx.Done():
		return PlanResult{}, ctx.Err()
	}
	decision, found, err := c.cfg.Store.PlanDecisionByRequestID(ctx, command.requestID)
	if err != nil {
		return PlanResult{}, err
	}
	if found {
		if !decisionMatchesCommand(decision, command) {
			return PlanResult{}, refusePlan(PlanReasonStateConflict)
		}
		return c.replayDecision(ctx, decision, command)
	}
	stored, err := c.loadPlan(ctx, command.runID)
	if err != nil {
		return PlanResult{}, err
	}
	if stored.digest != command.digest {
		c.recordStaleDigest(ctx, command, stored.run, stored.digest, stored.revision)
		return PlanResult{}, refusePlan(PlanReasonStaleDigest)
	}
	if _, err = decodeStoredPlan(stored.planBytes); err != nil {
		return PlanResult{}, err
	}
	return c.commitDecision(ctx, command, stored)
}

func decisionMatchesCommand(decision l1.PlanDecision, command planDecisionCommand) bool {
	switch command.operation {
	case l1.PlanOperationReject:
		if decision.Action != EventPlanRejected {
			return false
		}
		state := decision.Rejected
		return state.RunID == command.runID && state.PlanDigest == command.digest
	case l1.PlanOperationRevise:
		if decision.Action != EventPlanRevised {
			return false
		}
		state := decision.Revised
		return state.RunID == command.runID && state.PlanDigest == command.digest &&
			state.Feedback == command.feedback
	default:
		return false
	}
}

func (c *PlanController) replayDecision(
	ctx context.Context, decision l1.PlanDecision, command planDecisionCommand,
) (PlanResult, error) {
	var runID leaf.RunID
	var requestID leaf.RequestID
	var digest leaf.Digest
	switch command.operation {
	case l1.PlanOperationReject:
		runID, requestID, digest = decision.Rejected.RunID, decision.Rejected.RequestID, decision.Rejected.PlanDigest
	case l1.PlanOperationRevise:
		state := decision.Revised
		runID, requestID, digest = state.RunID, state.RequestID, state.PlanDigest
		c.invokeRevised(ctx, state.RunID, state.PlanRevision+1, state.Feedback)
	}
	run, err := c.loadDecisionRun(ctx, runID)
	if err != nil {
		return PlanResult{}, err
	}
	state, err := c.currentRunState(ctx, runID)
	if err != nil {
		return PlanResult{}, err
	}
	return decisionResult(run, requestID, digest, state, command.operation), nil
}

func (c *PlanController) loadDecisionRun(ctx context.Context, runID leaf.RunID) (schemas.Run, error) {
	directory, err := c.cfg.Runs(runID)
	if err != nil {
		return schemas.Run{}, err
	}
	return readRunDefinition(ctx, directory, runID)
}

func decisionResult(
	run schemas.Run, requestID leaf.RequestID, digest leaf.Digest,
	state leaf.RunState, operation string,
) PlanResult {
	outcome := "rejected"
	if operation == l1.PlanOperationRevise {
		outcome = "revised"
	}
	return PlanResult{
		RunID: run.RunID, RequestID: requestID, State: state, PlanDigest: digest,
		RepositoryID: run.Repository.ID, Outcome: outcome, Via: "cli",
	}
}

type committedDecision struct {
	replayed bool
	decision l1.PlanDecision
	revision int
}

func (c *PlanController) commitDecision(
	ctx context.Context, command planDecisionCommand, stored storedPlan,
) (PlanResult, error) {
	committed := committedDecision{}
	_, err := RunTx(ctx, c.cfg.Journal, func(tx l1.JournalTx) error {
		return c.commitDecisionTx(ctx, tx, command, stored, &committed)
	})
	if err != nil {
		return PlanResult{}, c.resolveDecisionError(ctx, command, stored.run, err)
	}
	if committed.replayed {
		return c.replayDecision(ctx, committed.decision, command)
	}
	c.recordDecision(command, stored.run.RequestID, command.digest, committed.revision)
	if command.operation == l1.PlanOperationRevise {
		c.invokeRevised(ctx, command.runID, committed.revision+1, command.feedback)
	}
	state, err := c.currentRunState(ctx, command.runID)
	if err != nil {
		return PlanResult{}, err
	}
	return decisionResult(stored.run, stored.run.RequestID, command.digest, state, command.operation), nil
}

func (c *PlanController) commitDecisionTx(
	ctx context.Context, tx l1.JournalTx, command planDecisionCommand,
	stored storedPlan, committed *committedDecision,
) error {
	decision, found, err := tx.PlanDecisionByRequestID(command.requestID)
	if err != nil {
		return err
	}
	if found {
		if !decisionMatchesCommand(decision, command) {
			return refusePlan(PlanReasonStateConflict)
		}
		committed.replayed, committed.decision = true, decision
		return nil
	}
	recheck, err := c.recheckDecisionTx(ctx, tx, command, stored)
	if err != nil {
		return err
	}
	return c.appendDecisionTx(tx, command, recheck.run, recheck.events, recheck.active, committed)
}

type decisionRecheck struct {
	run    schemas.Run
	events []schemas.FactoryEvent
	active resolvedPlan
}

func (c *PlanController) recheckDecisionTx(
	ctx context.Context, tx l1.JournalTx, command planDecisionCommand, stored storedPlan,
) (decisionRecheck, error) {
	run, err := readRunDefinition(ctx, stored.directory, command.runID)
	if err != nil {
		return decisionRecheck{}, err
	}
	if run.RequestID != stored.run.RequestID || run.Repository != stored.run.Repository ||
		approvalTenant(run) != approvalTenant(stored.run) {
		return decisionRecheck{}, refusePlan(PlanReasonStateConflict)
	}
	if _, approved, readErr := tx.PlanApprovalByRun(command.runID); readErr != nil {
		return decisionRecheck{}, readErr
	} else if approved {
		return decisionRecheck{}, refusePlan(PlanReasonStateConflict)
	}
	events, err := tx.RunEvents(command.runID)
	if err != nil {
		return decisionRecheck{}, err
	}
	if awaitErr := requireAwaitingPlan(command, events); awaitErr != nil {
		return decisionRecheck{}, awaitErr
	}
	active, err := resolveActivePlan(ctx, journalTxRevisions{tx: tx}, stored.directory, command.runID)
	if err != nil {
		return decisionRecheck{}, planLoadError(err)
	}
	if active.digest != command.digest {
		return decisionRecheck{},
			&stalePlanDigestError{digest: active.digest, revision: active.revision}
	}
	if command.operation == l1.PlanOperationRevise && active.revision >= l1.MaxPlanRevisions {
		return decisionRecheck{}, refusePlan(PlanReasonRevisionLimitReached)
	}
	return decisionRecheck{run: run, events: events, active: active}, nil
}

func (c *PlanController) appendDecisionTx(
	tx l1.JournalTx, command planDecisionCommand, run schemas.Run,
	events []schemas.FactoryEvent, active resolvedPlan, committed *committedDecision,
) error {
	now := c.cfg.Clock().UTC()
	target := leaf.RunStateCancelled
	if command.operation == l1.PlanOperationRevise {
		target = leaf.RunStatePlanning
	}
	event, err := l0.TransitionRunState(command.runID, command.digest, events, target)
	if err != nil {
		return err
	}
	eventID, err := c.newID()
	if err != nil {
		return err
	}
	rowID, err := c.newID()
	if err != nil {
		return err
	}
	entry := l1.FactoryJournalEntry{
		Envelope: l1.JournalEnvelope{
			ID: eventID, TraceID: string(command.runID), Actor: daemonActor, Timestamp: now,
		},
		Event: event,
	}
	action, state := c.decisionRow(command, run, active, now)
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if action == EventPlanRejected {
		if _, err = l1.DecodePlanRejectedState(raw, schemas.DefaultLimits()); err != nil {
			return err
		}
	} else if _, err = l1.DecodePlanRevisedState(raw, schemas.DefaultLimits()); err != nil {
		return err
	}
	input, err := approvalInput(rowID, action, command.runID, now, state)
	if err != nil {
		return err
	}
	if err := tx.AppendFactoryEvents(command.runID, []l1.FactoryJournalEntry{entry}); err != nil {
		return err
	}
	if err := tx.AppendInputs([]l1.JournalInput{input}); err != nil {
		return err
	}
	committed.revision = active.revision
	return nil
}

func (c *PlanController) decisionRow(
	command planDecisionCommand, run schemas.Run, active resolvedPlan, now time.Time,
) (action string, state any) {
	at := now.Format(PlanApprovalTimestampLayout)
	if command.operation == l1.PlanOperationReject {
		return EventPlanRejected, l1.PlanRejectedState{
			RunID: command.runID, RequestID: run.RequestID, ReplayRequestID: command.requestID,
			PlanDigest: command.digest, PlanRevision: active.revision, RejectedBy: c.approver(),
			RejectedAt: at,
		}
	}
	return EventPlanRevised, l1.PlanRevisedState{
		RunID: command.runID, RequestID: run.RequestID, ReplayRequestID: command.requestID,
		PlanDigest: command.digest, PlanRevision: active.revision, RevisedBy: c.approver(),
		RevisedAt: at, Feedback: command.feedback,
	}
}

func (c *PlanController) recordDecision(
	command planDecisionCommand, requestID leaf.RequestID, digest leaf.Digest, revision int,
) {
	if command.operation == l1.PlanOperationReject {
		c.cfg.Logger.Info(RecordPlanRejected, fieldRunID, string(command.runID),
			fieldRequestID, string(requestID), fieldPlanDigest, string(digest),
			fieldPlanRevision, revision, fieldRejectedBy, string(c.approver()))
		return
	}
	c.cfg.Logger.Info(RecordPlanRevised, fieldRunID, string(command.runID),
		fieldRequestID, string(requestID), fieldPlanDigest, string(digest),
		fieldPlanRevision, revision, fieldRevisedBy, string(c.approver()))
}

func (c *PlanController) invokeRevised(
	ctx context.Context, runID leaf.RunID, revision int, feedback string,
) {
	if c.cfg.OnRevised == nil {
		return
	}
	if err := c.cfg.OnRevised(ctx, runID, revision, feedback); err != nil {
		c.cfg.Logger.Warn(recordPlanRevisionContinuationFailed, fieldRunID, string(runID),
			fieldPlanRevision, revision, fieldReasonCode, planRevisionFailureReason(err))
	}
}

func planRevisionFailureReason(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return PlanViewReasonCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return PlanViewReasonDeadline
	default:
		return "continuation_failed"
	}
}
