package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// commitApproval repeats every check inside one write transaction, consumes the grant and appends the
// approval row. The replayed result reports that another writer committed the same request first.
func (c *PlanController) commitApproval(
	ctx context.Context, attempt *approvalAttempt,
) (row l1.PlanApprovalState, replayed bool, err error) {
	_, err = RunTx(ctx, c.cfg.Journal, func(tx l1.JournalTx) error {
		decision, found, lookupErr := tx.PlanDecisionByRequestID(attempt.command.requestID)
		if lookupErr != nil {
			return lookupErr
		}
		if found {
			if decision.Action != EventPlanApproved {
				return refusePlan(PlanReasonStateConflict)
			}
			stored := decision.Approval
			row, replayed = stored, true
			if stored.RunID != attempt.command.runID || stored.PlanDigest != attempt.command.digest {
				return refusePlan(PlanReasonStateConflict)
			}
			return nil
		}
		if checkErr := c.recheckApproval(ctx, tx, attempt); checkErr != nil {
			return checkErr
		}
		var appendErr error
		row, appendErr = c.appendApproval(tx, attempt)
		return appendErr
	})
	if err != nil {
		return l1.PlanApprovalState{}, false, err
	}
	return row, replayed, nil
}

func (c *PlanController) recheckApproval(ctx context.Context, tx l1.JournalTx, attempt *approvalAttempt) error {
	runID := attempt.command.runID
	if _, found, err := tx.PlanApprovalByRun(runID); err != nil {
		return err
	} else if found {
		return refusePlan(PlanReasonStateConflict)
	}
	events, err := tx.RunEvents(runID)
	if err != nil {
		return err
	}
	err = requireAwaitingPlan(attempt.command, events)
	if err != nil {
		return err
	}
	if _, err := c.recheckStoredPlan(ctx, tx, attempt); err != nil {
		return err
	}
	if err := c.recheckBinding(tx, attempt); err != nil {
		return err
	}
	if err := recheckGrantSlot(ctx, attempt); err != nil {
		return err
	}
	if attempt.stored.run.Deliverable != leaf.DeliverableCodeChange {
		return nil
	}
	return validatePlanActions(attempt.plan)
}

// recheckStoredPlan reads the run definition and the plan again. A changed bound value is a conflict.
func (c *PlanController) recheckStoredPlan(
	ctx context.Context, tx l1.JournalTx, attempt *approvalAttempt,
) (schemas.Plan, error) {
	before := attempt.stored
	run, err := readRunDefinition(ctx, before.directory, attempt.command.runID)
	if err != nil {
		return schemas.Plan{}, err
	}
	if run.RequestID != before.run.RequestID || run.Repository != before.run.Repository ||
		approvalTenant(run) != approvalTenant(before.run) {
		return schemas.Plan{}, refusePlan(PlanReasonStateConflict)
	}
	active, err := resolveActivePlan(ctx, journalTxRevisions{tx: tx}, before.directory, attempt.command.runID)
	if err != nil {
		return schemas.Plan{}, planLoadError(err)
	}
	if active.digest != attempt.command.digest {
		return schemas.Plan{}, &stalePlanDigestError{digest: active.digest, revision: active.revision}
	}
	plan, err := decodeStoredPlan(active.raw)
	if err != nil {
		return schemas.Plan{}, err
	}
	attempt.plan = plan
	return plan, nil
}

// recheckBinding compares the portal submission and the configuration with the values of the grant.
func (c *PlanController) recheckBinding(tx l1.JournalTx, attempt *approvalAttempt) error {
	snapshot := c.cfg.Config()
	if attempt.stored.run.Deliverable != leaf.DeliverableCodeChange &&
		isWorkspaceRepository(attempt.stored.run.Repository) {
		expected := workspaceApprovalBinding(attempt.stored, snapshot)
		if !reflect.DeepEqual(expected.submission, attempt.binding.submission) ||
			!reflect.DeepEqual(expected, attempt.binding) ||
			expected.validation != attempt.binding.validation ||
			snapshot.Generation != attempt.binding.generation ||
			policyRevisionOf(snapshot.Generation) != attempt.grant.PolicyRevision {
			return refusePlan(PlanReasonStateConflict)
		}
		return nil
	}
	submission, found, err := tx.PortalSubmissionByTrace(string(attempt.command.runID))
	if err != nil {
		return err
	}
	alias, _ := portalRepositoryAlias(attempt.stored.run.Repository)
	validation, digestErr := schemas.ValidationBindingDigest(snapshot.Config.Portals, alias, nil)
	if !found || !reflect.DeepEqual(submission, attempt.binding.submission) || digestErr != nil ||
		validation != attempt.binding.validation || snapshot.Generation != attempt.binding.generation ||
		policyRevisionOf(snapshot.Generation) != attempt.grant.PolicyRevision {
		return refusePlan(PlanReasonStateConflict)
	}
	return nil
}

func recheckGrantSlot(ctx context.Context, attempt *approvalAttempt) error {
	raw, err := attempt.stored.directory.ReadRunContent(ctx, attempt.slot)
	if err != nil {
		return slotRefusal(err, PlanReasonStateConflict)
	}
	if bytes.Equal(raw, attempt.raw) {
		return nil
	}
	grant, err := schemas.DecodeApprovalGrant(raw, schemas.DefaultLimits())
	// A version one grant decodes without a plan digest.
	if err != nil || grant.PlanDigest == "" {
		return refusePlan(PlanReasonApprovalBindingMissing)
	}
	return refusePlan(PlanReasonStateConflict)
}

// appendApproval writes the approved and consumed grant events and the approval row.
func (c *PlanController) appendApproval(
	tx l1.JournalTx, attempt *approvalAttempt,
) (l1.PlanApprovalState, error) {
	runID := attempt.command.runID
	approved := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventGrantStateChanged, RecordID: string(attempt.grant.GrantID),
		ContentDigest: attempt.stored.digest, GrantState: schemas.Set(leaf.ApprovalGrantApproved),
	}
	consumed, err := l0.ConsumeApprovalGrant(
		attempt.grant, attempt.scope(), []schemas.FactoryEvent{approved}, attempt.approvedAt,
	)
	if errors.Is(err, l0.ErrGrantScopeMismatch) {
		return l1.PlanApprovalState{}, refusePlan(PlanReasonStateConflict)
	}
	if err != nil {
		return l1.PlanApprovalState{}, err
	}
	entry := func(id string, event schemas.FactoryEvent) l1.FactoryJournalEntry {
		return l1.FactoryJournalEntry{Envelope: l1.JournalEnvelope{
			ID: id, TraceID: string(runID), Actor: daemonActor, Timestamp: attempt.approvedAt,
		}, Event: event}
	}
	entries := []l1.FactoryJournalEntry{
		entry(attempt.ids.approved, approved), entry(attempt.ids.consumed, consumed),
	}
	if attempt.stored.run.Deliverable != leaf.DeliverableCodeChange {
		completion, completionErr := c.nonCodeCompletionEntries(tx, attempt, entry)
		if completionErr != nil {
			return l1.PlanApprovalState{}, completionErr
		}
		entries = append(entries, completion...)
	}
	err = tx.AppendFactoryEvents(runID, entries)
	if err != nil {
		return l1.PlanApprovalState{}, err
	}
	row := c.approvalRow(attempt)
	input, err := approvalInput(attempt.ids.row, EventPlanApproved, runID, attempt.approvedAt, row)
	if err != nil {
		return l1.PlanApprovalState{}, err
	}
	// The strict decoder is what every later reader applies, so a row it refuses must not commit.
	if _, err = l1.DecodePlanApprovalState(input.Payload, schemas.DefaultLimits()); err != nil {
		return l1.PlanApprovalState{}, err
	}
	return row, tx.AppendInputs([]l1.JournalInput{input})
}

func (c *PlanController) approvalRow(attempt *approvalAttempt) l1.PlanApprovalState {
	grant := attempt.grant
	return l1.PlanApprovalState{
		RunID: attempt.command.runID, TraceID: string(attempt.command.runID),
		ReplayRequestID: attempt.command.requestID, RequestID: attempt.stored.run.RequestID,
		PlanDigest: grant.PlanDigest, ValidationDigest: grant.ValidationDigest,
		RepositoryID: grant.RepositoryID, PortalGeneration: grant.PortalGeneration,
		BaseRevision: grant.BaseRevision, ApprovalGrantID: grant.GrantID, ApprovedBy: grant.ApproverSubjectID,
		ApprovedAt: attempt.approvedAt.Format(PlanApprovalTimestampLayout),
		Outcome:    planApprovalOutcome, Via: planApprovalVia,
	}
}

func approvalInput(
	id, action string, runID leaf.RunID, at time.Time, payload any,
) (l1.JournalInput, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return l1.JournalInput{}, err
	}
	return l1.JournalInput{
		ID: id, TraceID: string(runID), Actor: daemonActor, ActionType: action, Payload: raw, Timestamp: at,
	}, nil
}

func (c *PlanController) nonCodeCompletionEntries(
	tx l1.JournalTx, attempt *approvalAttempt,
	entry func(string, schemas.FactoryEvent) l1.FactoryJournalEntry,
) ([]l1.FactoryJournalEntry, error) {
	events, err := tx.RunEvents(attempt.command.runID)
	if err != nil {
		return nil, err
	}
	input, err := planGateTransitionInput(
		attempt.stored.run, attempt.plan, attempt.stored.digest,
		c.approver(), policyRevisionOf(attempt.binding.generation), events,
	)
	if err != nil {
		return nil, err
	}
	result, err := l0.CompleteNonCodeRun(input)
	if err != nil {
		return nil, err
	}
	if result.Security != nil || len(result.Events) != 2 {
		return nil, refusePlan(PlanReasonStateConflict)
	}
	entries := make([]l1.FactoryJournalEntry, 0, len(result.Events))
	for _, event := range result.Events {
		id, idErr := c.newID()
		if idErr != nil {
			return nil, idErr
		}
		entries = append(entries, entry(id, event))
	}
	return entries, nil
}
