package broker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// EventReadDenied records a refused, decoded portal read.
	EventReadDenied = "broker.portal.read.denied"
	// EventRequestDenied records a rejected portal control line.
	EventRequestDenied = "broker.portal.request.denied"
	// EventPortalActivated records an acknowledged portal activation.
	EventPortalActivated = "broker.portal.activated"
	// EventPortalDeactivated records a portal deactivation.
	EventPortalDeactivated = "broker.portal.deactivated"
	// EventGrantIssued records an acknowledged portal grant.
	EventGrantIssued = "broker.grant.issued"
	// EventGrantRevoked records a grant revocation.
	EventGrantRevoked = "broker.grant.revoked"
	// EventGrantAlertAcknowledged records one acknowledged grant alert batch.
	EventGrantAlertAcknowledged = "broker.grant.alert.acknowledged"
	// EventReadAllowed is the committed permit for one read.
	EventReadAllowed = "broker.portal.read.allowed"
	// EventReadCompleted records the bytes made available after the permit.
	EventReadCompleted = "broker.portal.read.completed"
	// EventReadFailed records a failed effect after a permit.
	EventReadFailed = "broker.portal.read.failed"

	// ReasonAuditUnavailable reports an operation that could not be recorded.
	ReasonAuditUnavailable Reason = "audit_unavailable"

	// MaxPortalJournalWait bounds each portal append.
	MaxPortalJournalWait = 2 * time.Second

	recordBrokerAuditDegraded = "broker.audit.degraded"
	recordBrokerRefused       = "broker.request.refused"
	outcomeDenied             = "denied"
	outcomeOK                 = "ok"
	outcomeUnchanged          = "unchanged"
	outcomeAllowed            = "allowed"
	outcomeCompleted          = "completed"
	outcomeFailed             = "failed"
	fieldTraceID              = "trace_id"
	fieldReason               = "reason"
	fieldAction               = "action"
	fieldOp                   = "op"
	readOp                    = "portal.file.read"
)

var errMissingJournalAck = errors.New("portal append did not acknowledge one row")

type portalPayload struct {
	InstanceID     string         `json:"instance_id"`
	PrincipalID    leaf.SubjectID `json:"principal_id"`
	Reason         Reason         `json:"reason"`
	Outcome        string         `json:"outcome"`
	Portal         string         `json:"portal,omitempty"`
	Generation     uint64         `json:"portal_generation,omitempty"`
	GrantID        leaf.GrantID   `json:"grant_id,omitempty"`
	PolicyRevision string         `json:"policy_revision,omitempty"`
	PathDigest     string         `json:"path_digest,omitempty"`
	TargetDigest   string         `json:"target_digest,omitempty"`
	Size           *int           `json:"size,omitempty"`
	Op             string         `json:"op,omitempty"`
	ExpiresAt      *time.Time     `json:"expires_at,omitempty"`
}

func digestPath(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])
}

func (b *Broker) scopedPayload(alias string, state PortalState) portalPayload {
	payload := portalPayload{PolicyRevision: b.cfg.Policy.Revision()}
	if state.Configured && validPortalAlias(alias) {
		payload.Portal = alias
		payload.Generation = state.Generation
	}
	return payload
}

func (b *Broker) journalInput(audit portalAudit, action string, payload portalPayload) (l1.JournalInput, error) {
	rowID, err := b.cfg.NewID()
	if err != nil {
		return l1.JournalInput{}, err
	}
	return b.journalInputWithID(rowID, audit, action, payload)
}

func (b *Broker) buildJournalInput(
	rowID string, audit portalAudit, action, alias string, body any,
) (l1.JournalInput, error) {
	encoded, err := l1.MarshalJournalPayload(body)
	if err != nil {
		return l1.JournalInput{}, err
	}
	var target *string
	if alias != "" {
		resource := portalResourcePrefix + alias
		target = &resource
	}
	return l1.JournalInput{
		ID: rowID, TraceID: audit.traceID, Actor: string(audit.principal), ActionType: action, Target: target,
		Payload: encoded, Timestamp: b.cfg.Clock().UTC(),
	}, nil
}

func (b *Broker) journalInputWithID(
	rowID string, audit portalAudit, action string, payload portalPayload,
) (l1.JournalInput, error) {
	payload.InstanceID, payload.PrincipalID = b.cfg.InstanceID, audit.principal
	return b.buildJournalInput(rowID, audit, action, payload.Portal, payload)
}

func (b *Broker) appendSingleInput(ctx context.Context, input l1.JournalInput) (l1.JournalAck, error) {
	appendCtx, cancel := context.WithTimeout(ctx, MaxPortalJournalWait)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(appendCtx, []l1.JournalInput{input})
	if err != nil {
		return l1.JournalAck{}, err
	}
	if ack.Rows != 1 {
		return l1.JournalAck{}, errMissingJournalAck
	}
	return ack, nil
}

func (b *Broker) appendOutcome(ctx context.Context, audit portalAudit, action string, payload portalPayload) error {
	_, err := b.appendOutcomeAck(ctx, audit, action, payload)
	return err
}

func (b *Broker) appendOutcomeAck(
	ctx context.Context, audit portalAudit, action string, payload portalPayload,
) (l1.JournalAck, error) {
	input, err := b.journalInput(audit, action, payload)
	if err != nil {
		return l1.JournalAck{}, err
	}
	return b.appendSingleInput(ctx, input)
}

func (b *Broker) beforePermitFailure(
	ctx context.Context, audit portalAudit, deniedAction, allowedAction string, payload portalPayload, err error,
) Reply {
	if denied, ok := errors.AsType[*ReadError](err); ok {
		return b.deny(ctx, audit, deniedAction, payload, denied.Reason)
	}
	if readCanceled(err) {
		return b.appendDenial(context.WithoutCancel(ctx), audit, deniedAction, payload, ReasonCanceled)
	}
	return b.auditUnavailable(audit.traceID, allowedAction)
}

// deny records a refusal. An ended context records ReasonCanceled without its cancellation.
func (b *Broker) deny(
	ctx context.Context, audit portalAudit, action string, payload portalPayload, reason Reason,
) Reply {
	if ctx.Err() != nil {
		return b.appendDenial(context.WithoutCancel(ctx), audit, action, payload, ReasonCanceled)
	}
	return b.appendDenial(ctx, audit, action, payload, reason)
}

func (b *Broker) appendDenial(
	ctx context.Context, audit portalAudit, action string, payload portalPayload, reason Reason,
) Reply {
	payload.Reason, payload.Outcome = reason, outcomeDenied
	if err := b.appendOutcome(ctx, audit, action, payload); err != nil {
		return b.auditUnavailable(audit.traceID, action)
	}
	b.cfg.Logger.WarnContext(ctx, recordBrokerRefused,
		fieldTraceID, audit.traceID, fieldOp, audit.op, fieldReason, reason)
	return Reply{TraceID: audit.traceID, Reason: reason}
}

func (b *Broker) auditUnavailable(traceID, action string) Reply {
	b.cfg.Logger.Error(recordBrokerAuditDegraded,
		fieldTraceID, traceID, fieldAction, action, fieldReason, ReasonAuditUnavailable)
	return Reply{TraceID: traceID, Reason: ReasonAuditUnavailable}
}

type authorizedPortal struct {
	payload   portalPayload
	grant     Grant
	portal    PortalState
	denied    Reason
	permitted bool
	err       error
}

func (b *Broker) prepareAuthorized(
	sc SecurityContext, req ReadRequest, expectedGen uint64,
) (authorizedPortal, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	_, portal := b.portalState(req.Alias)
	grant := b.grants[req.GrantID]
	decision := AuthorizePortalRead(sc, req, grant, portal, b.cfg.Policy, b.cfg.Clock())
	if decision.Allowed && expectedGen != 0 &&
		(grant.Grant.Generation != expectedGen || portal.Generation != expectedGen) {
		decision = ReadDecision{Reason: ReasonStaleGeneration}
	}
	payload := b.scopedPayload(req.Alias, portal)
	if req.Path != "" {
		payload.PathDigest = digestPath(req.Path)
	}
	if grant.Found && grant.Grant.PrincipalID == sc.PrincipalID && grant.Grant.TenantID == sc.TenantID {
		payload.GrantID = grant.Grant.ID
	}
	res := authorizedPortal{payload: payload, grant: grant.Grant, portal: portal}
	if !decision.Allowed {
		res.denied = decision.Reason
		return res, false
	}
	return res, true
}

// executeAuthorized validates the grant once, holds the active root lease, commits the permit
// journal row before invoking apply, and reports whether the permit was committed.
func (b *Broker) executeAuthorized(
	ctx context.Context,
	sc SecurityContext,
	req ReadRequest,
	expectedGen uint64,
	buildPermit func(string, portalPayload, Grant, PortalState) (l1.JournalInput, error),
	apply func(context.Context, PortalFS) error,
) authorizedPortal {
	res, allowed := b.prepareAuthorized(sc, req, expectedGen)
	if !allowed {
		return res
	}
	if err := ctx.Err(); err != nil {
		res.err = err
		return res
	}
	// Allocate permit row ID outside b.mu.RLock so NewID callbacks cannot deadlock with lock writers.
	permitRowID, err := b.cfg.NewID()
	if err != nil {
		res.err = err
		return res
	}
	permitInput, err := buildPermit(permitRowID, res.payload, res.grant, res.portal)
	if err != nil {
		res.err = err
		return res
	}
	return b.holdAndPermit(ctx, req, res, permitInput, apply)
}

func (b *Broker) holdAndPermit(
	ctx context.Context,
	req ReadRequest,
	res authorizedPortal,
	permitInput l1.JournalInput,
	apply func(context.Context, PortalFS) error,
) authorizedPortal {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if reason := b.recheckActiveGrant(req.Alias, req.GrantID, res.grant, res.portal.Generation); reason != "" {
		res.err = &ReadError{Reason: reason}
		return res
	}
	res.err = b.cfg.Roots.Hold(ctx, req.Alias, res.grant.Generation, func(fsys PortalFS) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		appendCtx, cancel := context.WithTimeout(ctx, MaxPortalJournalWait)
		defer cancel()
		ack, appendErr := b.cfg.Journal.AppendInputs(appendCtx, []l1.JournalInput{permitInput})
		if appendErr != nil || ack.Rows != 1 {
			return errMissingJournalAck
		}
		res.permitted = true
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return apply(ctx, fsys)
	})
	return res
}

func (b *Broker) recheckActiveGrant(alias string, grantID leaf.GrantID, expected Grant, gen uint64) Reason {
	cur := b.grants[grantID]
	switch {
	case !cur.Found || cur.Grant.ID == "":
		return ReasonGrantNotFound
	case cur.Revoked:
		return ReasonGrantRevoked
	case !b.cfg.Clock().Before(cur.Grant.ExpiresAt):
		return ReasonGrantExpired
	case cur.Grant != expected:
		return ReasonStaleGeneration
	}
	curGen, active := b.active[alias]
	if !active {
		return ReasonPortalInactive
	}
	if curGen != gen {
		return ReasonStaleGeneration
	}
	return ""
}
