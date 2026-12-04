package broker

import (
	"context"
	"maps"
	"math"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// MaxActivePortals bounds the number of active portal roots.
	MaxActivePortals = 32
	// MaxActiveGrants bounds the number of unexpired grants.
	MaxActiveGrants = 64
	// ReasonLimitReached reports a full portal or grant registry.
	ReasonLimitReached Reason = "limit_reached"
	// ReasonActivationFailed reports a root that could not be activated.
	ReasonActivationFailed Reason = "activation_failed"

	activateOp              = "portal.activate"
	grantIssueOp            = "portal.grant.issue"
	grantIDPrefix           = "grant-"
	reasonBadRequest Reason = "bad_request"
)

func portalConfigRefusal(state PortalState) Reason {
	switch {
	case !state.Configured:
		return ReasonUnknownPortal
	case !state.Eligible:
		return ReasonPortalIneligible
	default:
		return ""
	}
}

// Activate opens one eligible configured root and publishes it after the activation row is acknowledged.
func (b *Broker) Activate(ctx context.Context, uid uint32, alias string) Reply {
	audit, err := b.begin(uid, activateOp)
	if err != nil {
		return b.auditUnavailable("", EventPortalActivated)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, state := b.portalState(alias)
	payload := b.scopedPayload(alias, state)
	payload.Op = activateOp
	if ctx.Err() != nil {
		return b.appendDenial(context.WithoutCancel(ctx), audit, EventRequestDenied, payload, ReasonCanceled)
	}
	if reason := portalConfigRefusal(state); reason != "" {
		return b.appendDenial(ctx, audit, EventRequestDenied, payload, reason)
	}
	if (!state.Active && len(b.active) >= MaxActivePortals) || b.generation == math.MaxUint64 {
		return b.appendDenial(ctx, audit, EventRequestDenied, payload, ReasonLimitReached)
	}

	b.generation++
	generation := b.generation
	if err := b.cfg.Roots.Activate(alias, generation, entry.TargetPath); err != nil {
		b.discardActivation(alias)
		return b.appendDenial(ctx, audit, EventRequestDenied, payload, ReasonActivationFailed)
	}
	payload.Generation, payload.TargetDigest, payload.Outcome = generation, digestPath(entry.TargetPath), outcomeOK
	if err := b.appendOutcome(ctx, audit, EventPortalActivated, payload); err != nil {
		b.discardActivation(alias)
		return b.auditUnavailable(audit.traceID, EventPortalActivated)
	}
	b.active[alias] = generation
	return Reply{TraceID: audit.traceID, Portal: alias, Generation: generation}
}

func (b *Broker) discardActivation(alias string) {
	delete(b.active, alias)
	_ = b.cfg.Roots.Deactivate(alias)
}

// IssueGrant binds the peer to the active read generation for the requested lifetime.
func (b *Broker) IssueGrant(ctx context.Context, uid uint32, alias string, seconds *int64) Reply {
	audit, err := b.begin(uid, grantIssueOp)
	if err != nil {
		return b.auditUnavailable("", EventGrantIssued)
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	_, state := b.portalState(alias)
	payload := b.scopedPayload(alias, state)
	payload.Op = grantIssueOp
	if ctx.Err() != nil {
		return b.appendDenial(context.WithoutCancel(ctx), audit, EventRequestDenied, payload, ReasonCanceled)
	}
	ttl, valid := leaf.PortalGrantTTL(seconds)
	if !valid {
		return b.appendDenial(ctx, audit, EventRequestDenied, payload, reasonBadRequest)
	}
	if reason := portalConfigRefusal(state); reason != "" {
		return b.appendDenial(ctx, audit, EventRequestDenied, payload, reason)
	}
	if !state.Active {
		return b.appendDenial(ctx, audit, EventRequestDenied, payload, ReasonPortalInactive)
	}
	now := b.cfg.Clock().UTC()
	maps.DeleteFunc(b.grants, func(_ leaf.GrantID, grant GrantState) bool {
		return !now.Before(grant.Grant.ExpiresAt)
	})
	if len(b.grants) >= MaxActiveGrants {
		return b.appendDenial(ctx, audit, EventRequestDenied, payload, ReasonLimitReached)
	}
	rawID, err := b.cfg.NewID()
	id := leaf.GrantID(grantIDPrefix + rawID)
	if err != nil || rawID == "" || b.grants[id].Found {
		return b.auditUnavailable(audit.traceID, EventGrantIssued)
	}
	grant := Grant{
		ID: id, PrincipalID: audit.principal, TenantID: soloTenant, PolicyRevision: leaf.Digest(payload.PolicyRevision),
		Alias: alias, Generation: state.Generation, Action: leaf.ActionKindRead, ExpiresAt: now.Add(ttl),
	}
	payload.GrantID, payload.ExpiresAt, payload.Outcome = grant.ID, &grant.ExpiresAt, outcomeOK
	if err := b.appendOutcome(ctx, audit, EventGrantIssued, payload); err != nil {
		return b.auditUnavailable(audit.traceID, EventGrantIssued)
	}
	b.grants[grant.ID] = GrantState{Grant: grant, Found: true}
	return Reply{
		TraceID: audit.traceID, Portal: alias, Generation: grant.Generation,
		GrantID: grant.ID, ExpiresAt: grant.ExpiresAt,
	}
}
