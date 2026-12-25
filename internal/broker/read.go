package broker

import (
	"context"
	"errors"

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
	var content []byte
	res := b.executeAuthorized(ctx, sc, req, 0,
		func(rowID string, payload portalPayload, _ Grant, _ PortalState) (l1.JournalInput, error) {
			payload.PathDigest = digestPath(req.Path)
			payload.Outcome = outcomeAllowed
			return b.journalInputWithID(rowID, audit, EventReadAllowed, payload)
		},
		func(ctx context.Context, fsys PortalFS) error {
			var readErr error
			content, readErr = fsys.Read(ctx, req.Path, leaf.MaxPortalReadBytes)
			return readErr
		},
	)
	res.payload.PathDigest = digestPath(req.Path)
	if res.denied != "" {
		return b.deny(ctx, audit, EventReadDenied, res.payload, res.denied)
	}
	if !res.permitted {
		return b.readBeforePermitFailure(ctx, audit, res.payload, res.err)
	}
	return b.finishRead(ctx, audit, res.payload, content, res.err)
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
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
