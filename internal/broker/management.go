package broker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l1"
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
	deactivateOp            = "portal.deactivate"
	grantIssueOp            = "portal.grant.issue"
	grantRevokeOp           = "portal.grant.revoke"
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
	repositoryID := leaf.ResourceID(portalResourcePrefix + alias)
	if err := b.cfg.Roots.Activate(alias, generation, repositoryID, entry.TargetPath); err != nil {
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
	ack, err := b.appendOutcomeAck(ctx, audit, EventGrantIssued, payload)
	if err != nil {
		return b.auditUnavailable(audit.traceID, EventGrantIssued)
	}
	b.grantAlerts++
	b.grantAlertHead = ack.HeadHash
	b.grants[grant.ID] = GrantState{Grant: grant, Found: true}
	return Reply{
		TraceID: audit.traceID, Portal: alias, Generation: grant.Generation,
		GrantID: grant.ID, ExpiresAt: grant.ExpiresAt,
	}
}

// BindingRefusal reports why a stored portal binding no longer authorizes a read, or "" when it is live.
// It applies the read binding rule of Read and List, and refuses a grant from another activation.
// It writes no journal row and does not open the portal root.
func (b *Broker) BindingRefusal(uid uint32, grantID leaf.GrantID, alias string, generation uint64) Reason {
	b.mu.RLock()
	defer b.mu.RUnlock()
	_, portal := b.portalState(alias)
	grant := b.grants[grantID]
	req := ReadRequest{Alias: alias, Action: leaf.ActionKindRead, GrantID: grantID}
	if reason := bindingRefusal(contextForPeer(uid), req, grant, portal, b.cfg.Clock()); reason != "" {
		return reason
	}
	if grant.Grant.Generation != generation {
		return ReasonStaleGeneration
	}
	return ""
}

// Deactivate retires an active portal root first and then records the deactivation row.
func (b *Broker) Deactivate(ctx context.Context, uid uint32, alias string) Reply {
	audit, err := b.begin(uid, deactivateOp)
	if err != nil {
		return b.auditUnavailable("", EventPortalDeactivated)
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	_, state := b.portalState(alias)
	payload := b.scopedPayload(alias, state)
	payload.Op = deactivateOp
	if reason := portalConfigRefusal(state); reason != "" {
		return b.deny(ctx, audit, EventRequestDenied, payload, reason)
	}
	if state.Active {
		b.discardActivation(alias)
		payload.Outcome = outcomeOK
	} else {
		payload.Outcome = outcomeUnchanged
	}
	if err := b.appendOutcome(ctx, audit, EventPortalDeactivated, payload); err != nil {
		return b.auditUnavailable(audit.traceID, EventPortalDeactivated)
	}
	return Reply{TraceID: audit.traceID, Portal: alias, Generation: state.Generation}
}

// RevokeGrant marks a live peer-owned grant revoked first and then records the revocation row.
func (b *Broker) RevokeGrant(ctx context.Context, uid uint32, grantID leaf.GrantID) Reply {
	audit, err := b.begin(uid, grantRevokeOp)
	if err != nil {
		return b.auditUnavailable("", EventGrantRevoked)
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	sc := contextForPeer(uid)
	payload := portalPayload{PolicyRevision: b.cfg.Policy.Revision(), Op: grantRevokeOp}
	grant := b.grants[grantID]
	if !grant.Found || grant.Grant.ID == "" || grant.Grant.ID != grantID {
		return b.deny(ctx, audit, EventRequestDenied, payload, ReasonGrantNotFound)
	}
	if grant.Grant.PrincipalID != sc.PrincipalID || grant.Grant.TenantID != sc.TenantID {
		return b.deny(ctx, audit, EventRequestDenied, payload, ReasonPrincipalMismatch)
	}
	payload.Portal, payload.Generation, payload.GrantID = grant.Grant.Alias, grant.Grant.Generation, grant.Grant.ID
	if grant.Revoked {
		payload.Outcome = outcomeUnchanged
	} else {
		if !b.cfg.Clock().UTC().Before(grant.Grant.ExpiresAt) {
			return b.deny(ctx, audit, EventRequestDenied, payload, ReasonGrantExpired)
		}
		grant.Revoked = true
		b.grants[grantID] = grant
		payload.Outcome = outcomeOK
	}
	if err := b.appendOutcome(ctx, audit, EventGrantRevoked, payload); err != nil {
		return b.auditUnavailable(audit.traceID, EventGrantRevoked)
	}
	return Reply{TraceID: audit.traceID, GrantID: grant.Grant.ID}
}

type grantAlertAckPayload struct {
	Count       int    `json:"count"`
	Actor       string `json:"actor,omitempty"`
	CoveredHead string `json:"covered_head,omitempty"`
}

var errInvalidGrantAlertAck = errors.New("invalid grant alert acknowledgement")

// GrantAlerts reports the count of unacknowledged grant issues.
func (b *Broker) GrantAlerts() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.grantAlerts
}

// RebuildGrantAlerts rebuilds the alert count from journal rows after the last acknowledgement.
func (b *Broker) RebuildGrantAlerts(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	rows, err := b.cfg.Journal.ChainRows(ctx)
	if err != nil {
		return err
	}
	count, head, err := replayGrantAlerts(rows)
	if err != nil {
		return err
	}
	b.grantAlerts, b.grantAlertHead = count, head
	return nil
}

func decodeGrantAlertAck(raw string) (grantAlertAckPayload, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var payload grantAlertAckPayload
	if err := decoder.Decode(&payload); err != nil {
		return grantAlertAckPayload{}, errInvalidGrantAlertAck
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return grantAlertAckPayload{}, errInvalidGrantAlertAck
	}
	return payload, nil
}

func replayGrantAlerts(rows []l1.JournalChainRow) (count int, head string, err error) {
	start := 0
	haveAck := false
	coveredHead := ""
	for index, row := range rows {
		if row.ActionType != EventGrantAlertAcknowledged {
			continue
		}
		payload, err := decodeGrantAlertAck(row.Payload)
		if err != nil {
			return 0, "", err
		}
		next, err := resolveGrantAlertAck(rows[:index], payload, index)
		if err != nil {
			return 0, "", err
		}
		start, haveAck, coveredHead = next, true, payload.CoveredHead
	}
	count, head = countGrantAlerts(rows[start:])
	if haveAck && count == 0 {
		head = coveredHead
	}
	return count, head, nil
}

func resolveGrantAlertAck(
	earlier []l1.JournalChainRow, payload grantAlertAckPayload, ackIndex int,
) (int, error) {
	if payload.Count < 0 || payload.Actor == "" {
		return 0, errInvalidGrantAlertAck
	}
	if payload.CoveredHead == "" {
		if payload.Count != 0 || hasGrantRow(earlier) {
			return 0, errInvalidGrantAlertAck
		}
		return ackIndex + 1, nil
	}
	if _, err := leaf.ParseDigest(payload.CoveredHead); err != nil {
		return 0, errInvalidGrantAlertAck
	}
	for index, row := range earlier {
		if row.RowHash != nil && *row.RowHash == payload.CoveredHead {
			return index + 1, nil
		}
	}
	return 0, errInvalidGrantAlertAck
}

func hasGrantRow(rows []l1.JournalChainRow) bool {
	for _, row := range rows {
		if row.ActionType == EventGrantIssued {
			return true
		}
	}
	return false
}

func countGrantAlerts(rows []l1.JournalChainRow) (count int, head string) {
	for _, row := range rows {
		if row.ActionType != EventGrantIssued {
			continue
		}
		count++
		if row.RowHash != nil {
			head = *row.RowHash
		}
	}
	return count, head
}

// AcknowledgeGrantAlerts journals the current alert count and resets it only after acknowledgement.
func (b *Broker) AcknowledgeGrantAlerts(ctx context.Context, uid uint32) Reply {
	audit, err := b.begin(uid, "portal.grant.ack")
	if err != nil {
		return b.auditUnavailable("", EventGrantAlertAcknowledged)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	count := b.grantAlerts
	covered := b.grantAlertHead
	rowID, err := b.cfg.NewID()
	if err != nil {
		return b.auditUnavailable(audit.traceID, EventGrantAlertAcknowledged)
	}
	payload, err := l1.MarshalJournalPayload(grantAlertAckPayload{
		Count: count, Actor: string(audit.principal), CoveredHead: covered,
	})
	if err != nil {
		return b.auditUnavailable(audit.traceID, EventGrantAlertAcknowledged)
	}
	target := portalResourcePrefix + "portal"
	input := l1.JournalInput{
		ID: rowID, TraceID: audit.traceID, Actor: string(audit.principal),
		ActionType: EventGrantAlertAcknowledged, Target: &target, Payload: payload,
		Timestamp: b.cfg.Clock().UTC(),
	}
	appendCtx, cancel := context.WithTimeout(ctx, MaxPortalJournalWait)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(appendCtx, []l1.JournalInput{input})
	if err != nil || ack.Rows != 1 {
		return b.auditUnavailable(audit.traceID, EventGrantAlertAcknowledged)
	}
	b.grantAlerts = 0
	return Reply{TraceID: audit.traceID, Generation: b.generation}
}
