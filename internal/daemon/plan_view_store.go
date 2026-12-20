package daemon

import "github.com/dostark/exaix-go/internal/leaf"

// The bounded reasons of a refused approved plan view publication.
const (
	PlanViewReasonInvalidRequest     = "invalid_request"
	PlanViewReasonSourceUnreadable   = "source_unreadable"
	PlanViewReasonRenderFailed       = "render_failed"
	PlanViewReasonArchiveFailed      = "archive_failed"
	PlanViewReasonActiveFailed       = "active_failed"
	PlanViewReasonSourceRemoveFailed = "source_remove_failed"
	PlanViewReasonCanceled           = "canceled"
	PlanViewReasonDeadline           = "deadline_exceeded"
	PlanViewReasonWriteFailed        = "write_failed"
)

// PlanViewError reports a refused plan view publication. Its text is the bounded reason only.
type PlanViewError struct{ Reason string }

// Error returns the bounded reason. It carries no host path and no authored content.
func (e *PlanViewError) Error() string { return e.Reason }

// planViewWriteFailedPayload is the journal payload of one failed plan view publication.
type planViewWriteFailedPayload struct {
	RunID     leaf.RunID     `json:"run_id"`
	RequestID leaf.RequestID `json:"request_id"`
	Reason    string         `json:"reason"`
}
