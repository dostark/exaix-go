package broker

import (
	"context"
	"errors"
	"time"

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
	Limits     ToolLimits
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

type toolRunState struct {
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
	limits := clampToolLimits(req.Limits)
	readReq := ReadRequest{Alias: req.Alias, GrantID: req.GrantID, Action: leaf.ActionKindRead}
	state := &toolRunState{}
	res := b.executeAuthorized(ctx, sc, readReq, req.Generation,
		func(rowID string, _ portalPayload, grant Grant, portal PortalState) (l1.JournalInput, error) {
			return b.toolJournalInputWithID(rowID, audit, EventBrokerPortalToolsAllowed, toolPayload{
				PolicyRevision: b.cfg.Policy.Revision(), Portal: req.Alias, Alias: req.Alias,
				Generation: portal.Generation, GrantID: grant.ID, Calls: len(req.Calls),
				Outcome: outcomeAllowed,
			})
		},
		func(ctx context.Context, fsys PortalFS) error {
			state.run(ctx, fsys, req.Calls, limits)
			return nil
		},
	)
	if res.denied != "" {
		reply := b.deny(ctx, audit, EventReadDenied, res.payload, res.denied)
		return nil, &ReadError{Reason: reply.Reason}
	}
	if !res.permitted {
		return nil, b.toolBeforePermitFailure(ctx, audit, res, res.err)
	}
	return b.finishToolRound(ctx, audit, req, res, state, res.err)
}

func (b *Broker) beginTrace(uid uint32, traceID, op string) (portalAudit, error) {
	if traceID != "" {
		return portalAudit{traceID: traceID, principal: contextForPeer(uid).PrincipalID, op: op}, nil
	}
	return b.begin(uid, op)
}

func clampToolLimits(limits ToolLimits) ToolLimits {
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
	return b.toolJournalInputWithID(rowID, audit, action, payload)
}

func (b *Broker) toolJournalInputWithID(
	rowID string, audit portalAudit, action string, payload toolPayload,
) (l1.JournalInput, error) {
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

func (state *toolRunState) run(
	ctx context.Context, fsys PortalFS, calls []l0.ProviderToolCall, limits ToolLimits,
) {
	if fsys == nil {
		state.failure = toolFailureIO
		return
	}
	results := make([]l0.ToolCallResult, 0, len(calls))
	totalBytes := 0
	for _, call := range calls {
		result := ExecuteTool(ctx, fsys, call, limits)
		if result.Error != nil && *result.Error == DeadlineExceededMessage {
			state.failure = toolFailureDeadline
			return
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				state.failure = toolFailureDeadline
			} else {
				state.failure = toolFailureIO
			}
			return
		}
		results = append(results, result)
		totalBytes += toolResultBytes(result)
	}
	state.results, state.totalBytes = results, totalBytes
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
	ctx context.Context, audit portalAudit, auth authorizedPortal, err error,
) error {
	if denied, ok := errors.AsType[*ReadError](err); ok {
		if denied.Reason == ReasonStaleGeneration {
			return b.failToolRound(ctx, audit, auth, "", 0, toolFailureGeneration, denied.Reason)
		}
		reply := b.deny(ctx, audit, EventReadDenied, auth.payload, denied.Reason)
		return &ReadError{Reason: reply.Reason}
	}
	if readCanceled(err) {
		reply := b.appendDenial(context.WithoutCancel(ctx), audit, EventReadDenied, auth.payload, ReasonCanceled)
		return &ReadError{Reason: reply.Reason}
	}
	if errors.Is(err, errMissingJournalAck) {
		return &ReadError{Reason: ReasonAuditUnavailable}
	}
	return b.failToolRound(ctx, audit, auth, "", 0, toolFailureIO, "")
}

func (b *Broker) finishToolRound(
	ctx context.Context, audit portalAudit, req ReadToolsRequest, auth authorizedPortal,
	state *toolRunState, releaseErr error,
) ([]l0.ToolCallResult, error) {
	if state.failure != "" || releaseErr != nil {
		reason := state.failure
		if reason == "" {
			reason = toolFailureIO
		}
		return nil, b.failToolRound(ctx, audit, auth, req.Alias, len(req.Calls), reason, "")
	}
	bytes := state.totalBytes
	payload := toolPayload{
		PolicyRevision: b.cfg.Policy.Revision(), Portal: req.Alias, Alias: req.Alias,
		Generation: auth.portal.Generation, GrantID: auth.grant.ID, Calls: len(req.Calls),
		Bytes: &bytes, Outcome: outcomeCompleted,
	}
	if err := b.appendToolRow(context.WithoutCancel(ctx), audit, EventBrokerPortalToolsCompleted, payload); err != nil {
		return nil, &ReadError{Reason: ReasonAuditUnavailable}
	}
	return state.results, nil
}

func (b *Broker) failToolRound(
	ctx context.Context, audit portalAudit, auth authorizedPortal, alias string, calls int,
	reason string, cause Reason,
) error {
	if alias == "" {
		alias = auth.payload.Portal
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
