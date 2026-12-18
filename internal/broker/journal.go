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
	payload.InstanceID, payload.PrincipalID = b.cfg.InstanceID, audit.principal
	encoded, err := l1.MarshalJournalPayload(payload)
	if err != nil {
		return l1.JournalInput{}, err
	}
	var target *string
	if payload.Portal != "" {
		resource := portalResourcePrefix + payload.Portal
		target = &resource
	}
	return l1.JournalInput{
		ID: rowID, TraceID: audit.traceID, Actor: string(audit.principal), ActionType: action, Target: target,
		Payload: encoded, Timestamp: b.cfg.Clock().UTC(),
	}, nil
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

type portalPermitSink struct{ sink l1.AuditSink }

func (s portalPermitSink) Append(ctx context.Context, row l1.JournalActivity, op string) (l1.AuditReceipt, error) {
	appendCtx, cancel := context.WithTimeout(ctx, MaxPortalJournalWait)
	defer cancel()
	return s.sink.Append(appendCtx, row, op)
}
