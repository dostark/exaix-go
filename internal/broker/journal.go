package broker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// EventReadDenied records a refused, decoded portal read.
	EventReadDenied = "broker.portal.read.denied"
	// EventRequestDenied records a rejected portal control line.
	EventRequestDenied = "broker.portal.request.denied"
	// ReasonAuditUnavailable reports a refusal that could not be recorded.
	ReasonAuditUnavailable Reason = "audit_unavailable"

	recordBrokerAuditDegraded = "broker.audit.degraded"
	recordBrokerRefused       = "broker.request.refused"
	outcomeDenied             = "denied"
	fieldTraceID              = "trace_id"
	fieldReason               = "reason"
	fieldAction               = "action"
	fieldOp                   = "op"
	maxDenialJournalWait      = 2 * time.Second
	readOp                    = "portal.file.read"
)

type denialPayload struct {
	InstanceID     string         `json:"instance_id"`
	PrincipalID    leaf.SubjectID `json:"principal_id"`
	Reason         Reason         `json:"reason"`
	Outcome        string         `json:"outcome"`
	Portal         string         `json:"portal,omitempty"`
	PolicyRevision string         `json:"policy_revision,omitempty"`
	PathDigest     string         `json:"path_digest,omitempty"`
	Op             string         `json:"op,omitempty"`
}

func digestPath(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])
}

func (b *Broker) newDenial(principal leaf.SubjectID, reason Reason) denialPayload {
	return denialPayload{InstanceID: b.cfg.InstanceID, PrincipalID: principal, Reason: reason, Outcome: outcomeDenied}
}

func (b *Broker) appendDenial(ctx context.Context, action string, target *string, denial denialPayload) Reply {
	traceID, err := b.cfg.NewID()
	if err != nil {
		return b.auditUnavailable("", action)
	}
	rowID, err := b.cfg.NewID()
	if err != nil {
		return b.auditUnavailable(traceID, action)
	}
	payload, err := l1.MarshalJournalPayload(denial)
	if err != nil {
		return b.auditUnavailable(traceID, action)
	}
	appendCtx, cancel := context.WithTimeout(ctx, maxDenialJournalWait)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(appendCtx, []l1.JournalInput{{
		ID: rowID, TraceID: traceID, Actor: string(denial.PrincipalID), ActionType: action, Target: target,
		Payload: payload, Timestamp: b.cfg.Clock().UTC(),
	}})
	if err != nil || ack.Rows != 1 {
		return b.auditUnavailable(traceID, action)
	}
	op := denial.Op
	if op == "" {
		op = readOp
	}
	b.cfg.Logger.WarnContext(ctx, recordBrokerRefused, fieldTraceID, traceID, fieldOp, op, fieldReason, denial.Reason)
	return Reply{TraceID: traceID, Reason: denial.Reason}
}

func (b *Broker) auditUnavailable(traceID, action string) Reply {
	b.cfg.Logger.Error(recordBrokerAuditDegraded,
		fieldTraceID, traceID, fieldAction, action, fieldReason, ReasonAuditUnavailable)
	return Reply{TraceID: traceID, Reason: ReasonAuditUnavailable}
}
