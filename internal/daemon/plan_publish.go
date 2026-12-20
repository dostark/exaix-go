package daemon

import (
	"context"
	"errors"

	"github.com/dostark/exaix-go/internal/core/l1"
)

// publishApproval logs the committed approval and publishes the approved view. The view is a copy, so
// its failure is recorded and does not change the decision.
func (c *planController) publishApproval(ctx context.Context, attempt *approvalAttempt, row l1.PlanApprovalState) {
	c.cfg.Logger.Info(RecordPlanApproved, fieldRunID, string(row.RunID),
		fieldRequestID, string(row.RequestID), fieldPlanDigest, string(row.PlanDigest),
		fieldApprovedBy, string(row.ApprovedBy), fieldApprovalGrantID, string(row.ApprovalGrantID))
	err := c.cfg.Views.PublishApproved(ctx, row.RequestID, row.ApprovedBy, attempt.approvedAt)
	if err == nil {
		return
	}
	reason := planViewFailureReason(err)
	if appendErr := c.appendViewFailure(ctx, attempt, row, reason); appendErr != nil {
		c.cfg.Logger.Error(recordAuditDegraded, fieldAction, EventPlanViewWriteFailed)
	}
	c.cfg.Logger.Error(RecordPlanViewWriteFailed, fieldRunID, string(row.RunID),
		fieldRequestID, string(row.RequestID), fieldReasonCode, reason)
}

// appendViewFailure records the failure even when the request context is done.
func (c *planController) appendViewFailure(
	ctx context.Context, attempt *approvalAttempt, row l1.PlanApprovalState, reason string,
) error {
	id, err := c.newID()
	if err != nil {
		return err
	}
	input, err := approvalInput(id, EventPlanViewWriteFailed, row.RunID, attempt.approvedAt,
		planViewWriteFailedPayload{RunID: row.RunID, RequestID: row.RequestID, Reason: reason})
	if err != nil {
		return err
	}
	detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), planViewFailureTimeout)
	defer cancel()
	_, err = c.cfg.Journal.AppendInputs(detached, []l1.JournalInput{input})
	return err
}

// planViewFailureReason bounds the reason, so no host path or authored content reaches the journal.
func planViewFailureReason(err error) string {
	if view, ok := errors.AsType[*PlanViewError](err); ok {
		switch view.Reason {
		case PlanViewReasonInvalidRequest, PlanViewReasonSourceUnreadable, PlanViewReasonRenderFailed,
			PlanViewReasonArchiveFailed, PlanViewReasonActiveFailed, PlanViewReasonSourceRemoveFailed,
			PlanViewReasonCanceled, PlanViewReasonDeadline, PlanViewReasonWriteFailed:
			return view.Reason
		}
		return PlanViewReasonWriteFailed
	}
	switch {
	case errors.Is(err, context.Canceled):
		return PlanViewReasonCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return PlanViewReasonDeadline
	default:
		return PlanViewReasonWriteFailed
	}
}
