package daemon

import "context"

// RejectControl forwards a classified portal rejection from an authenticated endpoint.
func (s *service) RejectControl(ctx context.Context, peer PeerIdentity, op, reason string) ControlResponse {
	if refusal, refused := s.portalStateRefusal(ctx, op); refused {
		return refusal
	}
	return s.startup.Portal.RejectPortal(ctx, peer, op, reason)
}

func (s *service) portalStateRefusal(ctx context.Context, op string) (ControlResponse, bool) {
	if refusal, refused := s.lifecycleRefusal(ctx, op); refused {
		return refusal, true
	}
	if s.startup.Portal == nil {
		return ControlResponse{Version: ControlProtocolVersion, Reason: ControlReasonBadRequest}, true
	}
	return ControlResponse{}, false
}

// lifecycleRefusal refuses an operation before the daemon is ready and while it stops.
func (s *service) lifecycleRefusal(ctx context.Context, op string) (ControlResponse, bool) {
	s.mu.Lock()
	state := s.state
	s.mu.Unlock()

	switch {
	case state == StateStopping:
		return s.refusePortalState(ctx, op, ControlReasonStopping), true
	case state != StateReady:
		return s.refusePortalState(ctx, op, ControlReasonNotReady), true
	default:
		return ControlResponse{}, false
	}
}

func (s *service) refusePortalState(ctx context.Context, op, reason string) ControlResponse {
	resp := ControlResponse{Version: ControlProtocolVersion, Reason: reason}
	if s.startup.NewID == nil {
		return resp
	}
	traceID, err := s.startup.NewID()
	if err != nil {
		s.logger.Error(recordAuditDegraded, fieldAction, EventControlRefused, fieldReason, "trace_unavailable")
		return resp
	}
	resp.TraceID = traceID
	s.recordRefusal(ctx, op, reason, traceID)
	return resp
}
