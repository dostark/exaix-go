package daemon

import "context"

// handleAttemptRun runs one attempt on a ready daemon.
// Without attempt seams it refuses with worker_isolation_unavailable.
func (s *service) handleAttemptRun(ctx context.Context, req ControlRequest) ControlResponse {
	if refusal, refused := s.lifecycleRefusal(ctx, req.Op); refused {
		return refusal
	}
	if s.attempts == nil || req.Attempt == nil {
		return attemptControlReply(AttemptRunResponse{
			Category: AttemptCategoryRefused, Reason: AttemptReasonIsolationUnavailable,
		})
	}
	return attemptControlReply(s.attempts.Run(ctx, *req.Attempt))
}

// attemptControlReply is OK only for a completed attempt. The attempt trace goes on the control response.
func attemptControlReply(resp AttemptRunResponse) ControlResponse {
	return ControlResponse{
		Version: ControlProtocolVersion,
		OK:      resp.Category == AttemptCategoryCompleted,
		TraceID: resp.TraceID,
		Attempt: &resp,
	}
}
