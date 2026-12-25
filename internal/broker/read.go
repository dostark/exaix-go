package broker

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// ReasonCanceled reports a read interrupted by its request context.
	ReasonCanceled Reason = "canceled"
	// ReasonPathTraversal reports a path outside the allowed relative syntax.
	ReasonPathTraversal Reason = "path_traversal"
	// ReasonSymlinkRefused reports a symlink encountered in the portal path.
	ReasonSymlinkRefused Reason = "symlink_refused"
	// ReasonNotRegular reports a path whose file type cannot be read.
	ReasonNotRegular Reason = "not_regular"
	// ReasonFileMissing reports a missing portal entry.
	ReasonFileMissing Reason = "file_missing"
	// ReasonFileTooLarge reports a read beyond the configured bound.
	ReasonFileTooLarge Reason = "file_too_large"
	// ReasonFileUnreadable reports a file that cannot be read.
	ReasonFileUnreadable Reason = "file_unreadable"
	// ReasonUnsupported reports a platform without the scoped file identity.
	ReasonUnsupported Reason = "unsupported"
)

// ReadError carries a bounded refusal from the root adapter.
type ReadError struct{ Reason Reason }

// Error returns the bounded refusal reason.
func (e *ReadError) Error() string { return string(e.Reason) }

// Read authorizes the peer, commits the permit under the lease, and acknowledges the outcome.
func (b *Broker) Read(ctx context.Context, uid uint32, req ReadRequest) Reply {
	audit, err := b.begin(uid, readOp)
	if err != nil {
		return b.auditUnavailable("", EventReadDenied)
	}
	req.TraceID = audit.traceID
	sc := contextForPeer(uid)
	payload, decision, grant := b.prepareRead(sc, req)
	if !decision.Allowed {
		return b.deny(ctx, audit, EventReadDenied, payload, decision.Reason)
	}
	return b.releaseRead(ctx, audit, sc, req, payload, grant)
}

func (b *Broker) prepareRead(sc SecurityContext, req ReadRequest) (portalPayload, ReadDecision, Grant) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	_, portal := b.portalState(req.Alias)
	grant := b.grants[req.GrantID]
	decision := AuthorizePortalRead(sc, req, grant, portal, b.cfg.Policy, b.cfg.Clock())
	payload := b.scopedPayload(req.Alias, portal)
	payload.PathDigest = digestPath(req.Path)
	if grant.Found && grant.Grant.PrincipalID == sc.PrincipalID && grant.Grant.TenantID == sc.TenantID {
		payload.GrantID = grant.Grant.ID
	}
	return payload, decision, grant.Grant
}

func (b *Broker) releaseRead(
	ctx context.Context, audit portalAudit, sc SecurityContext, req ReadRequest, payload portalPayload, grant Grant,
) Reply {
	payload.Outcome = outcomeAllowed
	input, err := b.journalInput(audit, EventReadAllowed, payload)
	if err != nil {
		return b.auditUnavailable(audit.traceID, EventReadAllowed)
	}
	record, err := l1.EncodeJournalRecord(input, l1.JournalChainGenesis)
	if err != nil {
		return b.auditUnavailable(audit.traceID, EventReadAllowed)
	}

	lease := &portalReadLease{broker: b, security: sc, req: req, grant: grant}
	var content []byte
	receipt, err := l1.ReleaseScopedAfterAudit(ctx, l1.ScopedRelease{
		Record: record, OperationRef: readOperationRef(audit, payload, sc), Lease: lease,
		Apply: func(ctx context.Context) error {
			var readErr error
			content, readErr = lease.fsys.Read(ctx, req.Path, leaf.MaxPortalReadBytes)
			return readErr
		},
	}, portalPermitSink{sink: b.cfg.Journal})
	if receipt.Sequence == 0 {
		return b.readBeforePermitFailure(ctx, audit, payload, err)
	}
	return b.finishRead(ctx, audit, payload, content, err)
}

func readOperationRef(audit portalAudit, payload portalPayload, sc SecurityContext) string {
	return strings.Join([]string{
		string(sc.TenantID), portalResourcePrefix + payload.Portal, audit.traceID,
		strconv.FormatUint(payload.Generation, 10), payload.PolicyRevision, string(payload.GrantID), payload.PathDigest,
		readOp,
	}, "|")
}

type portalReadLease struct {
	broker   *Broker
	security SecurityContext
	req      ReadRequest
	grant    Grant
	fsys     PortalFS
}

func (lease *portalReadLease) Hold(ctx context.Context, fn func() error) error {
	b := lease.broker
	b.mu.RLock()
	defer b.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	_, portal := b.portalState(lease.req.Alias)
	grant := b.grants[lease.req.GrantID]
	decision := AuthorizePortalRead(lease.security, lease.req, grant, portal, b.cfg.Policy, b.cfg.Clock())
	if !decision.Allowed {
		return &ReadError{Reason: decision.Reason}
	}
	if grant.Grant != lease.grant {
		return &ReadError{Reason: ReasonStaleGeneration}
	}
	return b.cfg.Roots.Hold(ctx, lease.req.Alias, grant.Grant.Generation, func(fsys PortalFS) error {
		lease.fsys = fsys
		return fn()
	})
}

func (b *Broker) readBeforePermitFailure(
	ctx context.Context, audit portalAudit, payload portalPayload, err error,
) Reply {
	if denied, ok := errors.AsType[*ReadError](err); ok {
		return b.deny(ctx, audit, EventReadDenied, payload, denied.Reason)
	}
	if readCanceled(err) {
		return b.appendDenial(context.WithoutCancel(ctx), audit, EventReadDenied, payload, ReasonCanceled)
	}
	return b.auditUnavailable(audit.traceID, EventReadAllowed)
}

func (b *Broker) finishRead(
	ctx context.Context, audit portalAudit, payload portalPayload, content []byte, readErr error,
) Reply {
	if readErr != nil {
		payload.Outcome, payload.Reason = outcomeFailed, readFailureReason(readErr)
		if err := b.appendOutcome(context.WithoutCancel(ctx), audit, EventReadFailed, payload); err != nil {
			return b.auditUnavailable(audit.traceID, EventReadFailed)
		}
		return Reply{TraceID: audit.traceID, Reason: payload.Reason}
	}
	size := len(content)
	payload.Outcome, payload.Size = outcomeCompleted, &size
	if err := b.appendOutcome(context.WithoutCancel(ctx), audit, EventReadCompleted, payload); err != nil {
		return b.auditUnavailable(audit.traceID, EventReadCompleted)
	}
	return Reply{
		TraceID: audit.traceID, Portal: payload.Portal, Generation: payload.Generation,
		GrantID: payload.GrantID, Content: content,
	}
}

func readFailureReason(err error) Reason {
	if denied, ok := errors.AsType[*ReadError](err); ok {
		return denied.Reason
	}
	if readCanceled(err) {
		return ReasonCanceled
	}
	return ReasonFileUnreadable
}

func readCanceled(err error) bool {
	category, _ := l1.IsReleaseError(err)
	return category == l1.ReleaseRejectedCanceled ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
