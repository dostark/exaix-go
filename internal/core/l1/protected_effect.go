package l1

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// SecurityActionType is the journal action of one evaluated security decision.
	SecurityActionType = "factory.security.evaluated"

	// ReleaseRejectedDenied reports a dispatch that the evaluator did not allow.
	ReleaseRejectedDenied = "not_allowed"
	// ReleaseRejectedPolicy reports a policy revision that differs from the activation.
	ReleaseRejectedPolicy = "policy_mismatch"
	// ReleaseRejectedSink reports a failed audit sink.
	ReleaseRejectedSink = "sink_failed"
	// ReleaseRejectedReceipt reports a receipt that does not bind the record.
	ReleaseRejectedReceipt = "receipt_mismatch"
	// ReleaseRejectedEffect reports an invalid effect or lease.
	ReleaseRejectedEffect = "invalid_effect"
	// ReleaseRejectedOperation reports an effect for another operation.
	ReleaseRejectedOperation = "operation_mismatch"
	// ReleaseRejectedCanceled reports a canceled caller before the effect.
	ReleaseRejectedCanceled = "canceled"
)

// ReleaseError reports a withheld effect with a bounded category.
type ReleaseError struct {
	Category string
	Status   l0.DispatchStatus
}

// Error returns the category and the dispatch status and no record content.
func (e *ReleaseError) Error() string {
	return "release withheld: " + e.Category + " (" + string(e.Status) + ")"
}

// AuditReceipt is the acknowledgment of one committed record.
type AuditReceipt struct {
	RecordID     string
	PrevHash     string // head that the sink linked the record to
	Digest       string // committed row hash
	OperationRef string
	Sequence     int64 // SQLite rowid
}

// AuditSink links the record to the current head, commits it durably and returns its receipt.
type AuditSink interface {
	Append(ctx context.Context, record JournalActivity, operationRef string) (AuditReceipt, error)
}

// EffectLease holds the active scoped operation for the effect callback.
type EffectLease interface {
	Hold(ctx context.Context, fn func() error) error
}

// ScopedRelease binds an already-authorized effect to its permit and lease.
// Record is encoded with an empty previous hash. Lease checks the current authority.
type ScopedRelease struct {
	Record       JournalActivity
	OperationRef string
	Lease        EffectLease
	Apply        func(ctx context.Context) error
}

// ReleaseScopedAfterAudit checks the committed receipt before it applies the effect.
// The lease covers the append and the effect. An error after receipt validation returns that receipt.
func ReleaseScopedAfterAudit(ctx context.Context, release ScopedRelease, sink AuditSink) (AuditReceipt, error) {
	if release.Lease == nil || release.Apply == nil || release.OperationRef == "" ||
		release.Record.PrevHash != JournalChainGenesis || ValidateJournalActivity(release.Record) != nil {
		return AuditReceipt{}, &ReleaseError{Category: ReleaseRejectedEffect}
	}
	if sink == nil {
		return AuditReceipt{}, &ReleaseError{Category: ReleaseRejectedSink}
	}
	if ctx.Err() != nil {
		return AuditReceipt{}, &ReleaseError{Category: ReleaseRejectedCanceled}
	}
	var committed AuditReceipt
	err := release.Lease.Hold(ctx, func() error {
		if ctx.Err() != nil {
			return &ReleaseError{Category: ReleaseRejectedCanceled}
		}
		receipt, err := sink.Append(ctx, release.Record, release.OperationRef)
		if err != nil {
			return &ReleaseError{Category: ReleaseRejectedSink}
		}
		if !receiptMatches(receipt, release.Record, release.OperationRef) {
			return &ReleaseError{Category: ReleaseRejectedReceipt}
		}
		committed = receipt
		if ctx.Err() != nil {
			return &ReleaseError{Category: ReleaseRejectedCanceled}
		}
		return release.Apply(ctx)
	})
	if err != nil {
		return committed, fmt.Errorf("release scoped effect: %w", err)
	}
	if committed.Sequence == 0 {
		return AuditReceipt{}, &ReleaseError{Category: ReleaseRejectedEffect}
	}
	return committed, nil
}

// ProtectedEffect is one scoped effect with its exact operation identity.
type ProtectedEffect struct {
	Operation string
	Identity  string
	Lease     EffectLease
	Apply     func(ctx context.Context) error
}

// TrustedDispatchBinding is the host-verified identity of one protected dispatch.
type TrustedDispatchBinding struct {
	Tenant         leaf.TenantID
	Resource       leaf.ResourceID
	ResourceTenant leaf.TenantID
	RunID          leaf.RunID
	ParentRunID    schemas.Field[leaf.RunID]
	// Deliverable comes from the admitted run. Purpose comes from the registration of ExpectedOperation.
	Deliverable        leaf.DeliverableKind
	Purpose            l0.DispatchPurpose
	Attempt            string
	Generation         uint64
	PolicyRevision     leaf.Digest
	Authority          l0.VerifiedAuthority
	RegisteredActions  map[leaf.ActionKind]bool
	Action             leaf.ActionKind
	DecisionRef        leaf.DecisionID
	EffectRef          schemas.Field[leaf.EffectID]
	Profile            l0.DeploymentProfile
	PlanAutoApprove    bool
	CriticReviewPassed bool
	Gate               leaf.DecisionGate
	RunRequester       leaf.SubjectID
	Approver           schemas.Field[schemas.DecisionApprover]
	ChildDecision      *schemas.Decision
	ChildGrant         *l0.GrantClaim
	ChildClass         l0.ChildDispatchClass
	ChildStep          *l0.ChildStepDispatch
	Budget             l0.DispatchBudget
	ExpectedOperation  string
}

// TrustedDispatch evaluates and releases one exact scoped dispatch.
type TrustedDispatch struct {
	policy  ActivatedPolicy
	binding TrustedDispatchBinding
}

// ReleaseResult is the applied dispatch with its record and receipt.
type ReleaseResult struct {
	Status  l0.DispatchStatus
	Record  JournalActivity
	Receipt AuditReceipt
}

// NewTrustedDispatch binds the activated policy to the host-verified dispatch identity.
func NewTrustedDispatch(policy ActivatedPolicy, binding TrustedDispatchBinding) (*TrustedDispatch, error) {
	if binding.Tenant == "" || binding.Resource == "" || binding.RunID == "" || binding.DecisionRef == "" {
		return nil, &ReleaseError{Category: ReleaseRejectedPolicy}
	}
	if policy.Tenant() != binding.Tenant || policy.Revision() != string(binding.PolicyRevision) {
		return nil, &ReleaseError{Category: ReleaseRejectedPolicy}
	}
	return &TrustedDispatch{policy: policy, binding: binding}, nil
}

// ReleaseAfterAudit evaluates the exact dispatch, appends its record and calls the effect only with a matching receipt.
func (d *TrustedDispatch) ReleaseAfterAudit(
	ctx context.Context, now time.Time, effect ProtectedEffect, sink AuditSink,
) (ReleaseResult, error) {
	if effect.Lease == nil || effect.Apply == nil || effect.Operation == "" {
		return ReleaseResult{}, &ReleaseError{Category: ReleaseRejectedEffect}
	}
	if effect.Operation != d.binding.ExpectedOperation {
		return ReleaseResult{}, &ReleaseError{Category: ReleaseRejectedOperation}
	}
	if sink == nil {
		return ReleaseResult{}, &ReleaseError{Category: ReleaseRejectedSink}
	}
	decision, err := d.evaluate()
	if err != nil {
		return ReleaseResult{}, err
	}
	if decision.Status != l0.DispatchAllowed {
		return ReleaseResult{}, &ReleaseError{Category: ReleaseRejectedDenied, Status: decision.Status}
	}
	record, operationRef, err := d.encodeRecord(decision, effect, now)
	if err != nil {
		return ReleaseResult{}, err
	}
	receipt, err := sink.Append(ctx, record, operationRef)
	if err != nil {
		return ReleaseResult{}, &ReleaseError{Category: ReleaseRejectedSink}
	}
	if !receiptMatches(receipt, record, operationRef) {
		return ReleaseResult{}, &ReleaseError{Category: ReleaseRejectedReceipt}
	}
	record.PrevHash = receipt.PrevHash
	record.RowHash = receipt.Digest
	if err := ctx.Err(); err != nil {
		return ReleaseResult{}, &ReleaseError{Category: ReleaseRejectedCanceled}
	}
	if err := effect.Lease.Hold(ctx, func() error { return effect.Apply(ctx) }); err != nil {
		return ReleaseResult{}, fmt.Errorf("release effect: %w", err)
	}
	return ReleaseResult{Status: decision.Status, Record: record, Receipt: receipt}, nil
}

func (d *TrustedDispatch) evaluate() (l0.DispatchDecision, error) {
	policy := d.policy.Snapshot()
	input := l0.PolicyEvalInput{
		Authority: d.binding.Authority, Action: d.binding.Action, ResourceID: d.binding.Resource,
		ResourceTenantID: d.binding.ResourceTenant, RegisteredActions: d.binding.RegisteredActions,
		Policy: policy, DecisionRef: d.binding.DecisionRef, EffectRef: d.binding.EffectRef,
		Profile: d.binding.Profile, PlanAutoApproveOptIn: d.binding.PlanAutoApprove,
		CriticReviewPassed: d.binding.CriticReviewPassed, Gate: d.binding.Gate,
		RunRequester: d.binding.RunRequester, Approver: d.binding.Approver,
	}
	input.Authority.ExpectedPolicyRevision = d.policy.Revision()
	if d.binding.ParentRunID.IsSet() {
		if err := d.applyChildDecision(&input); err != nil {
			return l0.DispatchDecision{}, err
		}
	}
	run := schemas.Run{
		RunID: d.binding.RunID, ParentRunID: d.binding.ParentRunID, Deliverable: d.binding.Deliverable,
		Repository: schemas.RunRepository{ID: d.binding.Resource},
	}
	if d.binding.ChildStep != nil {
		run.RequestID = d.binding.ChildStep.Facts.ChildRequestID
		run.WorkingBranch = d.binding.ChildStep.Facts.WorkingBranchRef
	}
	return l0.EvaluateDispatch(l0.DispatchRequest{
		Run: run, Purpose: d.binding.Purpose, Decision: d.binding.ChildDecision, Grant: d.binding.ChildGrant,
		ChildClass: d.binding.ChildClass, ChildStep: d.binding.ChildStep,
		Policy: input, Budget: d.binding.Budget,
	}), nil
}

func (d *TrustedDispatch) applyChildDecision(input *l0.PolicyEvalInput) error {
	if d.binding.ChildClass == l0.ChildDispatchPlanStep {
		if d.binding.ChildDecision != nil || d.binding.ChildGrant != nil {
			return &ReleaseError{Category: ReleaseRejectedDenied, Status: l0.DispatchBlockedGrant}
		}
		return nil
	}
	decision := d.binding.ChildDecision
	if decision == nil || d.binding.ChildGrant == nil {
		return &ReleaseError{Category: ReleaseRejectedDenied, Status: l0.DispatchBlockedGrant}
	}
	if decision.RunID != d.binding.RunID || d.binding.ChildGrant.RunID != d.binding.RunID {
		return &ReleaseError{Category: ReleaseRejectedDenied, Status: l0.DispatchBlockedGrant}
	}
	input.DecisionRef = decision.DecisionID
	input.Approver = schemas.Set(decision.Approver)
	return nil
}

func (d *TrustedDispatch) encodeRecord(
	decision l0.DispatchDecision, effect ProtectedEffect, now time.Time,
) (JournalActivity, string, error) {
	operationRef := d.operationRef(effect)
	envelope := JournalEnvelope{
		ID: "security:" + operationRef, TraceID: d.binding.Attempt,
		Actor: string(d.binding.Authority.ImmediatePrincipal), Target: targetOf(d.binding.Resource),
		Timestamp: now,
	}
	record, err := EncodeSecurityJournalEvent(decision.Security, envelope, "")
	if err != nil {
		return JournalActivity{}, "", &ReleaseError{Category: ReleaseRejectedReceipt}
	}
	return record, operationRef, nil
}

func (d *TrustedDispatch) operationRef(effect ProtectedEffect) string {
	return strings.Join([]string{
		string(d.binding.Tenant), string(d.binding.Resource), string(d.binding.RunID), d.binding.Attempt,
		strconv.FormatUint(d.binding.Generation, 10), string(d.binding.PolicyRevision),
		string(d.binding.DecisionRef), effect.Identity, effect.Operation,
	}, "|")
}

func targetOf(resource leaf.ResourceID) *string {
	text := string(resource)
	return &text
}

// ValidateAuditReceipt checks that one audit receipt matches its committed journal record and operation.
func ValidateAuditReceipt(receipt AuditReceipt, record JournalActivity, operationRef string) error {
	if receipt.RecordID != record.ID || receipt.OperationRef != operationRef || receipt.Sequence <= 0 {
		return errors.New("audit receipt does not match its row")
	}
	if !validJournalHash(receipt.PrevHash) {
		return errors.New("audit receipt previous hash is invalid")
	}
	if receipt.Digest != HashJournalRecord(receipt.PrevHash, record) {
		return errors.New("audit receipt digest does not match its record")
	}
	return nil
}

func receiptMatches(receipt AuditReceipt, record JournalActivity, operationRef string) bool {
	return ValidateAuditReceipt(receipt, record, operationRef) == nil
}

// IsReleaseError reports a withheld effect and returns its category.
func IsReleaseError(err error) (string, bool) {
	rejected, ok := errors.AsType[*ReleaseError](err)
	if !ok {
		return "", false
	}
	return rejected.Category, true
}
