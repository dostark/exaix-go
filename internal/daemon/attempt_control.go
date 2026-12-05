package daemon

import "context"

// handleAttemptRun runs one attempt on a ready daemon.
// Without attempt seams it refuses with worker_isolation_unavailable.
func (s *service) handleAttemptRun(ctx context.Context, req ControlRequest) ControlResponse {
	if refusal, refused := s.lifecycleRefusal(ctx, req.Op); refused {
		return refusal
	}
	if s.attempts == nil || req.Attempt == nil {
		return attemptControlReply(s.refuseWithoutSeams(ctx, req.Attempt))
	}
	return attemptControlReply(s.attempts.Run(ctx, *req.Attempt))
}

// refuseWithoutSeams journals attempt.refused under a new trace when the journal exists.
func (s *service) refuseWithoutSeams(ctx context.Context, req *AttemptRunRequest) AttemptRunResponse {
	resp := AttemptRunResponse{Category: AttemptCategoryRefused, Reason: AttemptReasonIsolationUnavailable}
	if s.startup.Journal == nil {
		return resp
	}
	traceID, err := s.startup.NewID()
	if err != nil {
		return resp
	}
	resp.TraceID = traceID
	image := ""
	if req != nil {
		image = req.Image
	}
	err = appendDaemonRow(ctx, s.startup, EventAttemptRefused, attemptTarget, traceID,
		refusedPayload(image, resp.Reason))
	if err != nil {
		s.logger.Error(RecordAttemptJournalFailed, fieldTraceID, traceID, fieldAttemptAction, EventAttemptRefused)
	}
	return resp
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
