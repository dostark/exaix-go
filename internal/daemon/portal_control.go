package daemon

import (
	"context"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/leaf"
)

func (s *service) handlePortal(ctx context.Context, req ControlRequest) ControlResponse {
	var reply broker.Reply
	switch req.Op {
	case ControlOpPortalActivate:
		reply = s.startup.Portal.Activate(ctx, req.Peer.UID, req.Portal)
		if reply.Reason == "" {
			s.startup.ExecutionScheduler.PortalActivated(req.Portal)
		}
	case ControlOpPortalDeactivate:
		reply = s.startup.Portal.Deactivate(ctx, req.Peer.UID, req.Portal)
	case ControlOpPortalGrantIssue:
		reply = s.startup.Portal.IssueGrant(ctx, req.Peer.UID, req.Portal, req.TTLSeconds)
	case ControlOpPortalGrantRevoke:
		reply = s.startup.Portal.RevokeGrant(ctx, req.Peer.UID, leaf.GrantID(req.GrantID))
	case ControlOpPortalGrantAck:
		reply = s.startup.Portal.AcknowledgeGrantAlerts(ctx, req.Peer.UID)
	case ControlOpPortalRead:
		reply = s.startup.Portal.Read(ctx, req.Peer.UID, broker.ReadRequest{
			Alias: req.Portal, GrantID: leaf.GrantID(req.GrantID), Path: req.Path, Action: leaf.ActionKindRead,
		})
	default:
		return s.rejectPortal(ctx, req.Peer, ControlOpUnknownPortal, ControlReasonUnregisteredAction)
	}
	return portalControlReply(req.Op, reply)
}

func (s *service) rejectPortal(ctx context.Context, peer PeerIdentity, op, reason string) ControlResponse {
	return portalControlReply(op, s.startup.Portal.RejectRequest(ctx, peer.UID, op, broker.Reason(reason)))
}

func portalControlReply(op string, reply broker.Reply) ControlResponse {
	resp := ControlResponse{
		Version: ControlProtocolVersion, TraceID: reply.TraceID, Reason: string(reply.Reason),
	}
	if reply.Reason != "" {
		return resp
	}
	resp.OK = true
	if op == ControlOpPortalGrantRevoke {
		resp.Result = &PortalResult{GrantID: string(reply.GrantID)}
		return resp
	}
	if op == ControlOpPortalGrantAck {
		resp.Result = &PortalResult{Outcome: "acknowledged"}
		return resp
	}
	gen := reply.Generation
	resp.Result = &PortalResult{
		Portal: reply.Portal, Generation: &gen, GrantID: string(reply.GrantID),
	}
	switch op {
	case ControlOpPortalGrantIssue:
		resp.Result.ExpiresAt = reply.ExpiresAt.Format(time.RFC3339Nano)
	case ControlOpPortalRead:
		content := reply.Content
		if content == nil {
			content = []byte{}
		}
		size := len(content)
		resp.Result.Content, resp.Result.Size = &content, &size
	}
	return resp
}

// RejectControl forwards a classified portal rejection from an authenticated endpoint.
func (s *service) RejectControl(ctx context.Context, peer PeerIdentity, op, reason string) ControlResponse {
	if refusal, refused := s.portalStateRefusal(ctx, op); refused {
		return refusal
	}
	return s.rejectPortal(ctx, peer, op, reason)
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
