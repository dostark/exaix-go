package broker

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/broker/readtools"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// EventBrokerPortalToolsAllowed is the Go-only action of an acknowledged tool-read permit.
	EventBrokerPortalToolsAllowed = "broker.portal.tools.allowed"
	// EventBrokerPortalToolsCompleted is the Go-only action of a completed tool-read round.
	EventBrokerPortalToolsCompleted = "broker.portal.tools.completed"
	// EventBrokerPortalToolsFailed is the Go-only action of a failed tool-read round.
	EventBrokerPortalToolsFailed = "broker.portal.tools.failed"

	toolsOp                = "portal.tools.read"
	toolFailureGeneration  = "generation_changed"
	toolFailureIO          = "io_error"
	toolFailureDeadline    = "deadline_exceeded"
	toolCallDeadline       = 5 * time.Second
	maxToolResultBytes     = leaf.DefaultToolsMaxRoundReplayBytes
	defaultToolGrepResults = 50
	maxToolGrepResults     = 200
)

// ReadToolsRequest asks the broker to execute one planning tool round.
type ReadToolsRequest struct {
	TraceID    string
	Alias      string
	GrantID    leaf.GrantID
	Generation uint64
	Limits     readtools.Limits
	Calls      []l0.ProviderToolCall
}

type toolPayload struct {
	InstanceID     string         `json:"instance_id"`
	PrincipalID    leaf.SubjectID `json:"principal_id"`
	PolicyRevision string         `json:"policy_revision"`
	Portal         string         `json:"portal,omitempty"`
	Alias          string         `json:"alias"`
	Generation     uint64         `json:"generation"`
	GrantID        leaf.GrantID   `json:"grant_id,omitempty"`
	Calls          int            `json:"calls"`
	Bytes          *int           `json:"bytes,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	Outcome        string         `json:"outcome"`
}

type toolAuthorization struct {
	payload  portalPayload
	decision ReadDecision
	grant    Grant
	portal   PortalState
}

type portalToolLease struct {
	broker     *Broker
	security   SecurityContext
	req        ReadToolsRequest
	grant      Grant
	fsys       readtools.FS
	results    []l0.ToolCallResult
	totalBytes int
	failure    string
}

// ExecuteReadTools authorizes the grant, holds one portal lease, and runs the tool calls in order.
func (b *Broker) ExecuteReadTools(
	ctx context.Context, uid uint32, req ReadToolsRequest,
) ([]l0.ToolCallResult, error) {
	audit, err := b.beginTrace(uid, req.TraceID, toolsOp)
	if err != nil {
		return nil, &ReadError{Reason: ReasonAuditUnavailable}
	}
	sc := contextForPeer(uid)
	auth := b.prepareToolRead(req, sc)
	if !auth.decision.Allowed {
		reply := b.deny(ctx, audit, EventReadDenied, auth.payload, auth.decision.Reason)
		return nil, &ReadError{Reason: reply.Reason}
	}
	limits := clampToolLimits(req.Limits)
	permit, err := b.toolJournalInput(audit, EventBrokerPortalToolsAllowed, toolPayload{
		PolicyRevision: b.cfg.Policy.Revision(), Portal: req.Alias, Alias: req.Alias,
		Generation: auth.portal.Generation, GrantID: auth.grant.ID, Calls: len(req.Calls),
		Outcome: outcomeAllowed,
	})
	if err != nil {
		return nil, &ReadError{Reason: ReasonAuditUnavailable}
	}
	record, err := l1.EncodeJournalRecord(permit, l1.JournalChainGenesis)
	if err != nil {
		return nil, &ReadError{Reason: ReasonAuditUnavailable}
	}
	lease := &portalToolLease{broker: b, security: sc, req: req, grant: auth.grant}
	receipt, releaseErr := l1.ReleaseScopedAfterAudit(ctx, l1.ScopedRelease{
		Record: record, OperationRef: toolOperationRef(b, audit, req, sc), Lease: lease,
		Apply: func(ctx context.Context) error {
			lease.run(ctx, limits)
			return nil
		},
	}, portalPermitSink{sink: b.cfg.Journal})
	if receipt.Sequence == 0 {
		return nil, b.toolBeforePermitFailure(ctx, audit, auth, releaseErr)
	}
	return b.finishToolRound(ctx, audit, auth, lease, releaseErr)
}

func (b *Broker) beginTrace(uid uint32, traceID, op string) (portalAudit, error) {
	if traceID != "" {
		return portalAudit{traceID: traceID, principal: contextForPeer(uid).PrincipalID, op: op}, nil
	}
	return b.begin(uid, op)
}

func (b *Broker) prepareToolRead(req ReadToolsRequest, sc SecurityContext) toolAuthorization {
	b.mu.RLock()
	defer b.mu.RUnlock()
	_, portal := b.portalState(req.Alias)
	grant := b.grants[req.GrantID]
	decision := AuthorizePortalRead(sc, ReadRequest{
		Alias: req.Alias, GrantID: req.GrantID, Action: leaf.ActionKindRead,
	}, grant, portal, b.cfg.Policy, b.cfg.Clock())
	if decision.Allowed && (grant.Grant.Generation != req.Generation || portal.Generation != req.Generation) {
		decision = ReadDecision{Reason: ReasonStaleGeneration}
	}
	payload := b.scopedPayload(req.Alias, portal)
	if grant.Found && grant.Grant.PrincipalID == sc.PrincipalID && grant.Grant.TenantID == sc.TenantID {
		payload.GrantID = grant.Grant.ID
	}
	return toolAuthorization{payload: payload, decision: decision, grant: grant.Grant, portal: portal}
}

func clampToolLimits(limits readtools.Limits) readtools.Limits {
	clamped := limits
	if clamped.MaxResultBytes <= 0 || clamped.MaxResultBytes > maxToolResultBytes {
		clamped.MaxResultBytes = maxToolResultBytes
	}
	if clamped.GrepMaxResults <= 0 {
		clamped.GrepMaxResults = defaultToolGrepResults
	}
	if clamped.GrepMaxResults > maxToolGrepResults {
		clamped.GrepMaxResults = maxToolGrepResults
	}
	clamped.GrepExcludeDirs = append([]string(nil), limits.GrepExcludeDirs...)
	clamped.CallDeadline = toolCallDeadline
	return clamped
}

func (b *Broker) toolJournalInput(audit portalAudit, action string, payload toolPayload) (l1.JournalInput, error) {
	rowID, err := b.cfg.NewID()
	if err != nil {
		return l1.JournalInput{}, err
	}
	payload.InstanceID, payload.PrincipalID = b.cfg.InstanceID, audit.principal
	if payload.PolicyRevision == "" {
		payload.PolicyRevision = b.cfg.Policy.Revision()
	}
	encoded, err := l1.MarshalJournalPayload(payload)
	if err != nil {
		return l1.JournalInput{}, err
	}
	var target *string
	if payload.Alias != "" {
		resource := portalResourcePrefix + payload.Alias
		target = &resource
	}
	return l1.JournalInput{
		ID: rowID, TraceID: audit.traceID, Actor: string(audit.principal), ActionType: action, Target: target,
		Payload: encoded, Timestamp: b.cfg.Clock().UTC(),
	}, nil
}

func (b *Broker) appendToolRow(
	ctx context.Context, audit portalAudit, action string, payload toolPayload,
) error {
	input, err := b.toolJournalInput(audit, action, payload)
	if err != nil {
		return err
	}
	appendCtx, cancel := context.WithTimeout(ctx, MaxPortalJournalWait)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(appendCtx, []l1.JournalInput{input})
	if err != nil || ack.Rows != 1 {
		return errMissingJournalAck
	}
	return nil
}

func toolOperationRef(b *Broker, audit portalAudit, req ReadToolsRequest, sc SecurityContext) string {
	return strings.Join([]string{
		string(sc.TenantID), portalResourcePrefix + req.Alias, audit.traceID,
		strconv.FormatUint(req.Generation, 10), b.cfg.Policy.Revision(),
		string(req.GrantID), toolsOp,
	}, "|")
}

func (lease *portalToolLease) Hold(ctx context.Context, fn func() error) error {
	b := lease.broker
	b.mu.RLock()
	defer b.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	_, portal := b.portalState(lease.req.Alias)
	grant := b.grants[lease.req.GrantID]
	decision := AuthorizePortalRead(lease.security, ReadRequest{
		Alias: lease.req.Alias, GrantID: lease.req.GrantID, Action: leaf.ActionKindRead,
	}, grant, portal, b.cfg.Policy, b.cfg.Clock())
	if !decision.Allowed {
		return &ReadError{Reason: decision.Reason}
	}
	if grant.Grant != lease.grant || grant.Grant.Generation != lease.req.Generation {
		return &ReadError{Reason: ReasonStaleGeneration}
	}
	reader, err := b.cfg.Roots.Reader(lease.req.Alias, grant.Grant.Generation)
	if err != nil {
		return err
	}
	return reader.HoldTools(ctx, func(fsys readtools.FS) error {
		lease.fsys = fsys
		return fn()
	})
}

func (lease *portalToolLease) run(ctx context.Context, limits readtools.Limits) {
	if lease.fsys == nil {
		lease.failure = toolFailureIO
		return
	}
	results := make([]l0.ToolCallResult, 0, len(lease.req.Calls))
	totalBytes := 0
	for _, call := range lease.req.Calls {
		result := readtools.Execute(ctx, lease.fsys, call, limits)
		if result.Error != nil && *result.Error == readtools.DeadlineExceededMessage {
			lease.failure = toolFailureDeadline
			return
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				lease.failure = toolFailureDeadline
			} else {
				lease.failure = toolFailureIO
			}
			return
		}
		results = append(results, result)
		totalBytes += toolResultBytes(result)
	}
	lease.results, lease.totalBytes = results, totalBytes
}

func toolResultBytes(result l0.ToolCallResult) int {
	if len(result.Data) > 0 {
		return len(result.Data)
	}
	if result.Error != nil {
		return len(*result.Error)
	}
	return 0
}

func (b *Broker) toolBeforePermitFailure(
	ctx context.Context, audit portalAudit, auth toolAuthorization, err error,
) error {
	if denied, ok := errors.AsType[*ReadError](err); ok {
		if denied.Reason == ReasonStaleGeneration {
			return b.failToolRound(ctx, audit, auth, nil, toolFailureGeneration, denied.Reason)
		}
		reply := b.deny(ctx, audit, EventReadDenied, auth.payload, denied.Reason)
		return &ReadError{Reason: reply.Reason}
	}
	if readCanceled(err) {
		reply := b.appendDenial(context.WithoutCancel(ctx), audit, EventReadDenied, auth.payload, ReasonCanceled)
		return &ReadError{Reason: reply.Reason}
	}
	if _, isRelease := l1.IsReleaseError(err); isRelease {
		return &ReadError{Reason: ReasonAuditUnavailable}
	}
	return b.failToolRound(ctx, audit, auth, nil, toolFailureIO, "")
}

func (b *Broker) finishToolRound(
	ctx context.Context, audit portalAudit, auth toolAuthorization, lease *portalToolLease, releaseErr error,
) ([]l0.ToolCallResult, error) {
	if lease.failure != "" || releaseErr != nil {
		reason := lease.failure
		if reason == "" {
			reason = toolFailureIO
		}
		return nil, b.failToolRound(ctx, audit, auth, lease, reason, "")
	}
	bytes := lease.totalBytes
	payload := toolPayload{
		PolicyRevision: b.cfg.Policy.Revision(), Portal: lease.req.Alias, Alias: lease.req.Alias,
		Generation: auth.portal.Generation, GrantID: auth.grant.ID, Calls: len(lease.req.Calls),
		Bytes: &bytes, Outcome: outcomeCompleted,
	}
	if err := b.appendToolRow(context.WithoutCancel(ctx), audit, EventBrokerPortalToolsCompleted, payload); err != nil {
		return nil, &ReadError{Reason: ReasonAuditUnavailable}
	}
	return lease.results, nil
}

func (b *Broker) failToolRound(
	ctx context.Context, audit portalAudit, auth toolAuthorization, lease *portalToolLease,
	reason string, cause Reason,
) error {
	calls := 0
	alias := auth.payload.Portal
	if lease != nil {
		calls = len(lease.req.Calls)
		alias = lease.req.Alias
	}
	payload := toolPayload{
		PolicyRevision: b.cfg.Policy.Revision(), Portal: alias, Alias: alias,
		Generation: auth.portal.Generation, GrantID: auth.payload.GrantID,
		Calls: calls, Reason: reason, Outcome: outcomeFailed,
	}
	if err := b.appendToolRow(context.WithoutCancel(ctx), audit, EventBrokerPortalToolsFailed, payload); err != nil {
		return &ReadError{Reason: ReasonAuditUnavailable}
	}
	switch reason {
	case toolFailureDeadline, toolFailureIO:
		return errors.New(reason)
	default:
		if cause == "" {
			cause = ReasonStaleGeneration
		}
		return &ReadError{Reason: cause}
	}
}
