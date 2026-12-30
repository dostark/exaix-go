package daemon

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// ApprovalGrantTTL is the lifetime of one plan approval grant.
	ApprovalGrantTTL = 15 * time.Minute
	// PlanApprovalTimestampLayout is the UTC layout of the approval time in the journal row.
	PlanApprovalTimestampLayout = "2006-01-02T15:04:05.000Z"

	planApprovalOutcome    = "approved"
	planApprovalVia        = "cli"
	planGrantItemPrefix    = "grant-"
	planApproverPrefix     = "uid:"
	planGrantCleanupLimit  = 5 * time.Second
	planViewFailureTimeout = 5 * time.Second
)

// Bounded reasons of a failed grant slot removal.
const (
	grantCleanupRemoveFailed = "remove_failed"
	grantCleanupWriteFailed  = "write_failed"
)

// approvalIDs are the identifiers of one approval, in allocation order.
type approvalIDs struct{ grant, receipt, requirement, approved, consumed, row string }

// approvalAttempt is one approval from the checked plan to the committed row.
type approvalAttempt struct {
	command     planDecisionCommand
	stored      storedPlan
	plan        schemas.Plan
	binding     portalBinding
	approvedAt  time.Time
	ids         approvalIDs
	grant       schemas.ApprovalGrant
	slot        l1.RunSlot
	raw         []byte
	slotCreated bool
}

// Approve records one consumed approval grant for the exact stored plan and publishes the approved view.
// The run stays in awaiting_plan_approval.
func (c *PlanController) Approve(ctx context.Context, req ControlRequest) ControlResponse {
	if req.Peer.UID != c.cfg.OwnerUID {
		return c.planResponse(PlanResult{}, refusePlan(PlanReasonUnauthorized))
	}
	return c.planResponse(c.approve(ctx, req))
}

func parseApproval(req ControlRequest) (planDecisionCommand, error) {
	return parsePlanDecision(req, l1.PlanOperationApprove, false)
}

// replayApproval returns the first stored success for the same run and plan digest.
func (c *PlanController) replayApproval(
	ctx context.Context, command planDecisionCommand, stored l1.PlanApprovalState,
) (PlanResult, error) {
	if stored.RunID != command.runID || stored.PlanDigest != command.digest {
		return PlanResult{}, refusePlan(PlanReasonStateConflict)
	}
	state, err := c.currentRunState(ctx, command.runID)
	if err != nil {
		return PlanResult{}, err
	}
	if state != leaf.RunStateCompleted && c.cfg.OnApproved != nil {
		c.invokeApproved(ctx, command.runID)
		if state, err = c.currentRunState(ctx, command.runID); err != nil {
			return PlanResult{}, err
		}
	}
	return approvalResult(stored, state), nil
}

// invokeApproved runs the post-commit hook and logs a bounded refusal without failing the approval.
func (c *PlanController) invokeApproved(ctx context.Context, runID leaf.RunID) {
	if c.cfg.OnApproved == nil {
		return
	}
	err := c.cfg.OnApproved(ctx, runID)
	if err == nil {
		return
	}
	c.cfg.Logger.Warn(RecordExecutionHandoffFailed,
		fieldRunID, string(runID), fieldReasonCode, handoffFailureReason(err))
}

func handoffFailureReason(err error) string {
	if refusal, ok := errors.AsType[*HandoffRefusal](err); ok && refusal.Reason != "" {
		return refusal.Reason
	}
	switch {
	case errors.Is(err, context.Canceled):
		return PlanViewReasonCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return PlanViewReasonDeadline
	default:
		return "handoff_failed"
	}
}

func (c *PlanController) currentRunState(ctx context.Context, runID leaf.RunID) (leaf.RunState, error) {
	events, err := c.cfg.Store.RunEvents(ctx, runID)
	if err != nil {
		return "", err
	}
	state, err := l0.FoldRunState(runID, events)
	if err != nil {
		return "", err
	}
	return state, nil
}

func (c *PlanController) approve(ctx context.Context, req ControlRequest) (PlanResult, error) {
	command, err := parseApproval(req)
	if err != nil {
		return PlanResult{}, err
	}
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
		if decision.Action != EventPlanApproved {
			return PlanResult{}, refusePlan(PlanReasonStateConflict)
		}
		return c.replayApproval(ctx, command, decision.Approval)
	}
	if _, found, err = c.cfg.Store.PlanApprovalByRun(ctx, command.runID); err != nil {
		return PlanResult{}, err
	}
	if found {
		return PlanResult{}, refusePlan(PlanReasonStateConflict)
	}
	return c.approveStored(ctx, command)
}

// approvalResult is the success answer of one committed approval at the folded run state.
func approvalResult(row l1.PlanApprovalState, state leaf.RunState) PlanResult {
	return PlanResult{
		RunID: row.RunID, RequestID: row.RequestID, State: state,
		PlanDigest: row.PlanDigest, ValidationDigest: row.ValidationDigest, RepositoryID: row.RepositoryID,
		PortalGeneration: &row.PortalGeneration, BaseRevision: row.BaseRevision,
		ApprovalGrantID: row.ApprovalGrantID, ApprovedBy: row.ApprovedBy, ApprovedAt: row.ApprovedAt,
		Outcome: row.Outcome, Via: row.Via,
	}
}

func (c *PlanController) approveStored(ctx context.Context, command planDecisionCommand) (PlanResult, error) {
	attempt, events, err := c.checkApproval(ctx, command)
	if err != nil {
		return PlanResult{}, err
	}
	err = c.prepareGrant(ctx, attempt, events)
	if err != nil {
		return PlanResult{}, err
	}
	row, replayed, err := c.commitApproval(ctx, attempt)
	if err != nil {
		c.removeNewGrant(ctx, attempt)
		return PlanResult{}, c.resolveDecisionError(ctx, command, attempt.stored.run, err)
	}
	if replayed {
		c.removeNewGrant(ctx, attempt)
		if attempt.stored.run.Deliverable == leaf.DeliverableCodeChange {
			c.invokeApproved(ctx, command.runID)
		}
		state, stateErr := c.currentRunState(ctx, row.RunID)
		if stateErr != nil {
			return PlanResult{}, stateErr
		}
		return approvalResult(row, state), nil
	}
	if attempt.stored.run.Deliverable == leaf.DeliverableCodeChange {
		c.invokeApproved(ctx, command.runID)
	} else {
		c.logCompletedNonCode(attempt.stored.run, attempt.stored.digest)
	}
	c.publishApproval(ctx, attempt, row)
	state, stateErr := c.currentRunState(ctx, row.RunID)
	if stateErr != nil {
		return PlanResult{}, stateErr
	}
	return approvalResult(row, state), nil
}

// prepareGrant cleans old grant slots and publishes the grant slot of this attempt.
func (c *PlanController) prepareGrant(
	ctx context.Context, attempt *approvalAttempt, events []schemas.FactoryEvent,
) error {
	if err := c.removeUnreferencedGrants(ctx, attempt.stored, events); err != nil {
		return err
	}
	if err := c.buildGrant(attempt); err != nil {
		return err
	}
	return c.publishGrant(ctx, attempt)
}

// checkApproval refuses every plan that cannot be approved, before any write.
func (c *PlanController) checkApproval(
	ctx context.Context, command planDecisionCommand,
) (*approvalAttempt, []schemas.FactoryEvent, error) {
	stored, err := c.loadPlan(ctx, command.runID)
	if err != nil {
		return nil, nil, err
	}
	if stored.digest != command.digest {
		c.recordStaleDigest(ctx, command, stored.run, stored.digest, stored.revision)
		return nil, nil, refusePlan(PlanReasonStaleDigest)
	}
	plan, err := decodeStoredPlan(stored.planBytes)
	if err != nil {
		return nil, nil, err
	}
	events, err := c.cfg.Store.RunEvents(ctx, command.runID)
	if err != nil {
		return nil, nil, err
	}
	err = requireAwaitingPlan(command, events)
	if err != nil {
		return nil, nil, err
	}
	codeChange := stored.run.Deliverable == leaf.DeliverableCodeChange
	var binding portalBinding
	if !codeChange && isWorkspaceRepository(stored.run.Repository) {
		binding = workspaceApprovalBinding(stored, c.cfg.Config())
	} else {
		alias, ok := portalRepositoryAlias(stored.run.Repository)
		if !ok {
			return nil, nil, refusePlan(PlanReasonUnsupportedRepository)
		}
		binding, err = c.bindPortal(ctx, stored.run, alias)
		if err != nil {
			return nil, nil, err
		}
	}
	if codeChange {
		if err := validatePlanActions(plan); err != nil {
			return nil, nil, err
		}
	}
	return &approvalAttempt{command: command, stored: stored, plan: plan, binding: binding}, events, nil
}

// requireAwaitingPlan requires the awaiting state and that the latest state event names this plan.
func requireAwaitingPlan(command planDecisionCommand, events []schemas.FactoryEvent) error {
	state, err := l0.FoldRunState(command.runID, events)
	if err != nil {
		return err
	}
	if state != leaf.RunStateAwaitingPlanApproval {
		status, statusErr := l0.PlanStatusOfRunState(state)
		if statusErr != nil {
			return statusErr
		}
		return &planRefusalError{reason: PlanReasonStateConflict, message: l0.PlanApprovalConflictMessage(status)}
	}
	for _, event := range slices.Backward(events) {
		if event.Type == schemas.FactoryEventRunStateChanged && event.RecordID == string(command.runID) &&
			event.RunState.IsSet() {
			if event.ContentDigest == command.digest {
				return nil
			}
			break
		}
	}
	return refusePlan(PlanReasonStateConflict)
}

// removeUnreferencedGrants removes the grant slots that no committed event or approval row names. A slot
// without a committed row authorizes nothing, so a failed removal does not stop the approval.
func (c *PlanController) removeUnreferencedGrants(
	ctx context.Context, stored storedPlan, events []schemas.FactoryEvent,
) error {
	referenced := map[string]bool{}
	for _, event := range events {
		if event.Type == schemas.FactoryEventGrantStateChanged {
			referenced[event.RecordID] = true
		}
	}
	latest, found, err := c.cfg.Store.PlanApprovalByRun(ctx, stored.run.RunID)
	if err != nil {
		return err
	}
	if found {
		referenced[string(latest.ApprovalGrantID)] = true
	}
	slots, err := stored.directory.ListRunContent(ctx, l1.RunSlotGrant)
	if err != nil {
		return err
	}
	for _, slot := range slots {
		if !referenced[slot.Item] {
			c.removeGrant(ctx, stored, slot)
		}
	}
	return nil
}

func (c *PlanController) removeGrant(ctx context.Context, stored storedPlan, slot l1.RunSlot) {
	if err := stored.directory.RemoveRunContent(ctx, slot); err != nil {
		c.cfg.Logger.Warn(RecordPlanGrantSlotCleanupFailed, fieldRunID, string(stored.run.RunID),
			fieldItem, slot.Item, fieldReasonCode, grantCleanupReason(err))
	}
}

// removeNewGrant removes the slot of a refused approval, also when the request context is done.
func (c *PlanController) removeNewGrant(ctx context.Context, attempt *approvalAttempt) {
	if !attempt.slotCreated {
		return
	}
	detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), planGrantCleanupLimit)
	defer cancel()
	c.removeGrant(detached, attempt.stored, attempt.slot)
}

func grantCleanupReason(err error) string {
	var classified interface{ ReadKind() string }
	switch {
	case errors.Is(err, context.Canceled):
		return PlanViewReasonCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return PlanViewReasonDeadline
	case errors.As(err, &classified):
		return grantCleanupRemoveFailed
	default:
		return grantCleanupWriteFailed
	}
}

// newID returns one canonical lowercase UUID. The grant item shape is the check.
func (c *PlanController) newID() (string, error) {
	id, err := c.cfg.NewID()
	if err != nil {
		return "", err
	}
	if _, err = l1.NewRunSlot(l1.RunSlotGrant, planGrantItemPrefix+id); err != nil {
		return "", err
	}
	return id, nil
}

func (c *PlanController) allocateIDs() (approvalIDs, error) {
	var ids approvalIDs
	for _, target := range []*string{
		&ids.grant, &ids.receipt, &ids.requirement, &ids.approved, &ids.consumed, &ids.row,
	} {
		id, err := c.newID()
		if err != nil {
			return approvalIDs{}, err
		}
		*target = id
	}
	return ids, nil
}

func (c *PlanController) buildGrant(attempt *approvalAttempt) error {
	attempt.approvedAt = c.cfg.Clock().UTC()
	ids, err := c.allocateIDs()
	if err != nil {
		return err
	}
	attempt.ids = ids
	scope := attempt.scope()
	attempt.grant = schemas.ApprovalGrant{
		GrantID: leaf.GrantID(planGrantItemPrefix + ids.grant), OperationID: scope.OperationID,
		ApprovalReceiptID: leaf.ApprovalReceiptID(ids.receipt),
		RequirementID:     leaf.RequirementID(ids.requirement),
		ApproverSubjectID: c.approver(), TenantID: scope.TenantID, ResourceID: scope.ResourceID,
		PolicyRevision: scope.PolicyRevision, ContentDigest: scope.ContentDigest,
		ExpiresAt:  attempt.approvedAt.Add(ApprovalGrantTTL).Format(time.RFC3339),
		PlanDigest: scope.PlanDigest, ValidationDigest: scope.ValidationDigest,
		RepositoryID: scope.RepositoryID, PortalGeneration: scope.PortalGeneration,
		BaseRevision: scope.BaseRevision,
	}
	if attempt.raw, err = schemas.EncodeApprovalGrant(attempt.grant); err != nil {
		return err
	}
	attempt.slot, err = l1.NewRunSlot(l1.RunSlotGrant, string(attempt.grant.GrantID))
	return err
}

func (c *PlanController) approver() leaf.SubjectID {
	return leaf.SubjectID(planApproverPrefix + strconv.FormatUint(uint64(c.cfg.OwnerUID), 10))
}

func (a *approvalAttempt) scope() l0.ExpectedGrantScope {
	return approvalScope(a.stored.run, approvalBinding{
		digest: a.stored.digest, validation: a.binding.validation,
		generation: a.binding.submission.Generation, policyRevision: policyRevisionOf(a.binding.generation),
	})
}

// publishGrant writes the grant slot and reads it back. A failure leaves no new slot.
func (c *PlanController) publishGrant(ctx context.Context, attempt *approvalAttempt) error {
	directory := attempt.stored.directory
	result, err := directory.PublishRunContent(ctx, attempt.slot, attempt.raw)
	if err != nil {
		var runErr *l1.RunDirectoryError
		// A conflict means that the slot belongs to an earlier publication.
		if !errors.As(err, &runErr) || runErr.Category != l1.RunErrorConflict {
			c.removeNewGrant(ctx, attempt)
		}
		return err
	}
	attempt.slotCreated = result.Outcome == l1.RunPublishCreated
	written, err := directory.ReadRunContent(ctx, attempt.slot)
	if err == nil && !bytes.Equal(written, attempt.raw) {
		err = &l1.RunDirectoryError{Category: l1.RunErrorCorrupt}
	}
	if err != nil {
		c.removeNewGrant(ctx, attempt)
	}
	return err
}

func (c *PlanController) logCompletedNonCode(run schemas.Run, digest leaf.Digest) {
	c.cfg.Logger.Info(EventRunCompletedNonCode,
		fieldRunID, string(run.RunID), fieldRequestID, string(run.RequestID),
		fieldPlanDigest, string(digest), "deliverable", string(run.Deliverable))
}
