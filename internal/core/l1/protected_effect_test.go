//layercheck:host-test writes one real scoped file to prove the released witness

package l1_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const releaseOperation = "publish:plan"

type recordingAuditSink struct {
	order      *[]string
	record     l1.JournalActivity
	receipt    l1.AuditReceipt
	err        error
	calls      int
	cancel     context.CancelFunc
	badReceipt bool
}

func (s *recordingAuditSink) Append(
	_ context.Context, record l1.JournalActivity, operationRef string,
) (l1.AuditReceipt, error) {
	s.calls++
	s.record = record
	if s.order != nil {
		*s.order = append(*s.order, "sink")
	}
	if s.cancel != nil {
		s.cancel()
	}
	if s.err != nil {
		return l1.AuditReceipt{}, s.err
	}
	receipt := l1.AuditReceipt{
		RecordID: record.ID, PrevHash: "", Digest: l1.HashJournalRecord("", record),
		OperationRef: operationRef, Sequence: 1,
	}
	if s.badReceipt {
		receipt.Digest = strings.Repeat("0", 64)
	}
	s.receipt = receipt
	return receipt, nil
}

type recordingLease struct {
	order *[]string
	err   error
}

func (l *recordingLease) Hold(_ context.Context, fn func() error) error {
	if l.order != nil {
		*l.order = append(*l.order, "lease")
	}
	if l.err != nil {
		return l.err
	}
	return fn()
}

type recordingEffect struct {
	order   *[]string
	applied bool
}

func (e *recordingEffect) Apply(context.Context) error {
	e.applied = true
	if e.order != nil {
		*e.order = append(*e.order, "effect")
	}
	return nil
}

func releaseAuthority(revision string) l0.VerifiedAuthority {
	envelope := []byte(`{"schema_version":1,"binding_id":"binding-1","operator_policy_revision":"rev-1"}`)
	digest, err := schemas.EnvelopeDigest(envelope, schemas.AuthorityBindingsDigestSpec())
	if err != nil {
		panic(err)
	}
	return l0.VerifiedAuthority{
		ImmediatePrincipal: "agent-1", TenantID: "tenant-1",
		BindingRecord: schemas.AuthorityBindingRecord{
			AuthorityBindingID: "binding-1", AuthorityBindingDigest: digest,
		},
		RawAuthorityEnvelope: envelope, ExpectedResourceGeneration: 3, ObservedResourceGeneration: 3,
		ExpectedPolicyRevision: revision,
	}
}

func allowRules(action leaf.ActionKind) []schemas.PolicyRule {
	return []schemas.PolicyRule{{
		Namespace: leaf.PolicyNamespaceRepository, Outcome: leaf.PolicyOutcomeAllow,
		Action: action, Resource: "repo/*",
	}}
}

func allowedBinding(t *testing.T, activated l1.ActivatedPolicy) l1.TrustedDispatchBinding {
	t.Helper()
	return l1.TrustedDispatchBinding{
		Tenant: "tenant-1", Resource: "repo/main", ResourceTenant: "tenant-1", RunID: "run-1",
		Attempt: "attempt-1", Generation: 3, PolicyRevision: leaf.Digest(activated.Revision()),
		Authority: releaseAuthority(activated.Revision()), RegisteredActions: map[leaf.ActionKind]bool{
			leaf.ActionKindWrite: true, leaf.ActionKindIntegrate: true,
		},
		Action: leaf.ActionKindWrite, DecisionRef: "dec-1", Profile: l0.DeploymentProfileSolo,
		Gate: leaf.DecisionGateAction, Budget: l0.DispatchBudget{RunningSlots: 0, MaxSlots: 1},
		ExpectedOperation: releaseOperation,
		Deliverable:       leaf.DeliverableCodeChange, Purpose: l0.DispatchPurposeOtherWork,
	}
}

func newReleaseFixture(t *testing.T) (*l1.TrustedDispatch, l1.ActivatedPolicy) {
	t.Helper()
	policy, raw := trustedPolicyFixture(t, allowRules(leaf.ActionKindWrite), []string{"lint"})
	activated, err := l1.LoadTrustedPolicy(policyBinding(policy, raw), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := l1.NewTrustedDispatch(activated, allowedBinding(t, activated))
	if err != nil {
		t.Fatal(err)
	}
	return adapter, activated
}

func effectWith(order *[]string) l1.ProtectedEffect {
	effect := &recordingEffect{order: order}
	return l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: order}, Apply: effect.Apply,
	}
}

func TestProtectedEffectEvaluatesExactDispatch(t *testing.T) {
	adapter, _ := newReleaseFixture(t)
	order := []string{}
	sink := &recordingAuditSink{order: &order}
	result, err := adapter.ReleaseAfterAudit(t.Context(), time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC),
		effectWith(&order), sink)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != l0.DispatchAllowed || !slicesEqual(order, []string{"sink", "lease", "effect"}) {
		t.Errorf("status %q order %v, want an allow with sink before effect", result.Status, order)
	}
	if sink.record.ActionType != l1.SecurityActionType || !strings.Contains(sink.record.Payload, "approved") {
		t.Errorf("record %+v, want the evaluated security event", sink.record)
	}
	if sink.receipt != result.Receipt {
		t.Errorf("got receipt %+v, want the returned one", result.Receipt)
	}
}

func TestProtectedEffectWithholdsChildAndQueuedDispatch(t *testing.T) {
	t.Run("unrelated child approval", checkUnrelatedChild)
	t.Run("full queue", checkFullQueue)
}

func checkUnrelatedChild(t *testing.T) {
	activated := mustActivated(t)
	binding := allowedBinding(t, activated)
	binding.ParentRunID = schemas.Set(leaf.RunID("parent-1"))
	binding.ChildClass = l0.ChildDispatchRepositoryChild
	binding.ChildDecision = &schemas.Decision{
		DecisionID: "dec-child", RunID: "other-run",
		Approver: schemas.DecisionApprover{Kind: schemas.ApproverKindPerson, SubjectID: "user-2"},
	}
	binding.ChildGrant = &l0.GrantClaim{
		Grant: schemas.ApprovalGrant{ResourceID: "repo/main"}, RunID: "run-1",
	}
	child, err := l1.NewTrustedDispatch(activated, binding)
	if err != nil {
		t.Fatal(err)
	}
	order := []string{}
	effect := &recordingEffect{order: &order}
	_, err = child.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order}, Apply: effect.Apply,
	}, &recordingAuditSink{order: &order})
	if category, ok := l1.IsReleaseError(err); !ok || category != l1.ReleaseRejectedDenied {
		t.Fatalf("got %v, want a denied release", err)
	}
	if effect.applied || len(order) != 0 {
		t.Error("a denied child dispatch reached the effect")
	}
}

func checkFullQueue(t *testing.T) {
	activated := mustActivated(t)
	binding := allowedBinding(t, activated)
	binding.Budget = l0.DispatchBudget{RunningSlots: 0, MaxSlots: 0}
	queued, err := l1.NewTrustedDispatch(activated, binding)
	if err != nil {
		t.Fatal(err)
	}
	order := []string{}
	effect := &recordingEffect{order: &order}
	_, err = queued.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order}, Apply: effect.Apply,
	}, &recordingAuditSink{order: &order})
	if category, ok := l1.IsReleaseError(err); !ok || category != l1.ReleaseRejectedDenied {
		t.Fatalf("got %v, want a queued dispatch to withhold", err)
	}
	if effect.applied || len(order) != 0 {
		t.Error("a queued dispatch reached the effect")
	}
}

func mustActivated(t *testing.T) l1.ActivatedPolicy {
	t.Helper()
	policy, raw := trustedPolicyFixture(t, allowRules(leaf.ActionKindWrite), []string{"lint"})
	activated, err := l1.LoadTrustedPolicy(policyBinding(policy, raw), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return activated
}

func slicesEqual(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func TestProtectedEffectRequiresMatchingAuditReceipt(t *testing.T) {
	adapter, _ := newReleaseFixture(t)
	tests := map[string]*recordingAuditSink{
		"sink error":     {err: errors.New("sink down")},
		"receipt digest": {badReceipt: true},
	}
	for name, sink := range tests {
		t.Run(name, func(t *testing.T) {
			order := []string{}
			effect := &recordingEffect{order: &order}
			_, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
				Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order},
				Apply: effect.Apply,
			}, sink)
			if _, ok := l1.IsReleaseError(err); !ok {
				t.Fatalf("got %v, want a withheld release", err)
			}
			if effect.applied {
				t.Error("a rejected receipt reached the effect")
			}
		})
	}
	t.Run("missing sequence", func(t *testing.T) {
		order := []string{}
		effect := &recordingEffect{order: &order}
		if err := releaseWithReceipt(t, adapter, effect, &order, l1.AuditReceipt{Sequence: 0}); err == nil {
			t.Fatal("a receipt without a sequence released the effect")
		}
		if effect.applied {
			t.Error("a receipt without a sequence reached the effect")
		}
	})
}

func releaseTime() time.Time { return time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC) }

func releaseWithReceipt(
	t *testing.T, adapter *l1.TrustedDispatch, effect *recordingEffect, order *[]string, receipt l1.AuditReceipt,
) error {
	t.Helper()
	sink := &fixedReceiptSink{receipt: receipt}
	_, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: order}, Apply: effect.Apply,
	}, sink)
	return err
}

type fixedReceiptSink struct {
	receipt l1.AuditReceipt
	record  l1.JournalActivity
}

func (s *fixedReceiptSink) Append(_ context.Context, record l1.JournalActivity, _ string) (l1.AuditReceipt, error) {
	s.record = record
	return s.receipt, nil
}

func TestProtectedEffectRejectsRevokedGenerationAndCancellation(t *testing.T) {
	adapter, _ := newReleaseFixture(t)
	t.Run("revoked lease", func(t *testing.T) {
		order := []string{}
		effect := &recordingEffect{order: &order}
		_, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
			Operation: releaseOperation, Identity: "effect-1",
			Lease: &recordingLease{order: &order, err: errors.New("stale generation")}, Apply: effect.Apply,
		}, &recordingAuditSink{order: &order})
		if err == nil || effect.applied {
			t.Fatalf("got %v, want a withheld effect", err)
		}
	})
	t.Run("operation mismatch", func(t *testing.T) {
		order := []string{}
		effect := &recordingEffect{order: &order}
		sink := &recordingAuditSink{order: &order}
		_, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
			Operation: "other:operation", Identity: "effect-1", Lease: &recordingLease{order: &order},
			Apply: effect.Apply,
		}, sink)
		if category, ok := l1.IsReleaseError(err); !ok || category != l1.ReleaseRejectedOperation {
			t.Fatalf("got %v, want an operation mismatch", err)
		}
		if sink.calls != 0 || effect.applied {
			t.Error("an operation mismatch reached the sink or effect")
		}
	})
	t.Run("canceled after the acknowledgment", func(t *testing.T) {
		order := []string{}
		effect := &recordingEffect{order: &order}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		sink := &recordingAuditSink{order: &order, cancel: cancel}
		_, err := adapter.ReleaseAfterAudit(ctx, releaseTime(), l1.ProtectedEffect{
			Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order},
			Apply: effect.Apply,
		}, sink)
		if category, ok := l1.IsReleaseError(err); !ok || category != l1.ReleaseRejectedCanceled {
			t.Fatalf("got %v, want a canceled release", err)
		}
		if effect.applied {
			t.Error("a canceled caller reached the effect")
		}
	})
}

func TestProtectedEffectBindsEachDispatchField(t *testing.T) {
	adapter, activated := newReleaseFixture(t)
	baselineOrder := []string{}
	baseline := &recordingAuditSink{order: &baselineOrder}
	baselineEffect := effectWith(&baselineOrder)
	if _, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), baselineEffect, baseline); err != nil {
		t.Fatal(err)
	}
	mutations := map[string]func(*l1.TrustedDispatchBinding){
		"resource":   func(b *l1.TrustedDispatchBinding) { b.Resource = "repo/other" },
		"run":        func(b *l1.TrustedDispatchBinding) { b.RunID = "run-2" },
		"attempt":    func(b *l1.TrustedDispatchBinding) { b.Attempt = "attempt-2" },
		"generation": func(b *l1.TrustedDispatchBinding) { b.Generation = 4 },
		"decision":   func(b *l1.TrustedDispatchBinding) { b.DecisionRef = "dec-2" },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			binding := allowedBinding(t, activated)
			mutate(&binding)
			changed, err := l1.NewTrustedDispatch(activated, binding)
			if err != nil {
				t.Fatal(err)
			}
			order := []string{}
			effect := &recordingEffect{order: &order}
			_, err = changed.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
				Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order},
				Apply: effect.Apply,
			}, &fixedReceiptSink{receipt: baseline.receipt})
			if category, ok := l1.IsReleaseError(err); !ok || category != l1.ReleaseRejectedReceipt {
				t.Fatalf("got %v, want a receipt mismatch", err)
			}
			if effect.applied {
				t.Error("a changed binding reached the effect")
			}
		})
	}
}

func TestProtectedEffectAppliesOneRealScopedFile(t *testing.T) {
	adapter, _ := newReleaseFixture(t)
	dir := t.TempDir()
	roots := platform.NewScopedRoots()
	t.Cleanup(func() { _ = roots.Close() })
	grant := platform.RootGrant{
		Tenant: "tenant-1", Resource: "repo/main", RootID: "root-1",
		Operations: []platform.Operation{platform.OperationRead, platform.OperationPublish},
		Generation: 3, Profile: platform.QualifiedProfile("private-fixture"),
	}
	if err := roots.Activate(grant, dir); err != nil {
		t.Fatal(err)
	}
	publisher, err := roots.Publisher(platform.AccessRequest{
		Tenant: "tenant-1", Resource: "repo/main", Generation: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	order := []string{}
	effect := l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order},
		Apply: func(ctx context.Context) error { return publisher.Write(ctx, "released.txt", []byte("released")) },
	}
	if _, err := adapter.ReleaseAfterAudit(
		t.Context(), releaseTime(), effect, &recordingAuditSink{order: &order},
	); err != nil {
		t.Fatal(err)
	}
	data, readErr := os.ReadFile(filepath.Join(dir, "released.txt"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != "released" {
		t.Errorf("got %q, want the released bytes", data)
	}
}

func TestReleaseAfterAuditRejectsIsolatedReceiptAndChildMismatches(t *testing.T) {
	adapter, _ := newReleaseFixture(t)
	cases := map[string]l1.AuditReceipt{
		"negative sequence": {Sequence: -1},
		"wrong record id":   {RecordID: "wrong-id", Sequence: 1},
		"wrong op ref":      {OperationRef: "wrong-op", Sequence: 1},
	}
	for name, receipt := range cases {
		t.Run(name, func(t *testing.T) {
			order := []string{}
			effect := &recordingEffect{order: &order}
			if err := releaseWithReceipt(t, adapter, effect, &order, receipt); err == nil {
				t.Fatalf("releaseWithReceipt(%s) succeeded; want error", name)
			}
			if effect.applied {
				t.Errorf("%s reached effect", name)
			}
		})
	}
}

func TestProtectedDispatchUsesTrustedWorkPurpose(t *testing.T) {
	_, activated := newReleaseFixture(t)
	for _, test := range []struct {
		name    string
		kind    leaf.DeliverableKind
		purpose l0.DispatchPurpose
		allowed bool
	}{
		{"plan work", leaf.DeliverablePlan, l0.DispatchPurposeOtherWork, true},
		{"code implementer", leaf.DeliverableCodeChange, l0.DispatchPurposeImplementer, true},
		{"plan implementer", leaf.DeliverablePlan, l0.DispatchPurposeImplementer, false},
		{"missing purpose", leaf.DeliverablePlan, "", false},
		{"unknown purpose", leaf.DeliverablePlan, "unregistered", false},
		{"unknown deliverable", "patch", l0.DispatchPurposeOtherWork, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			binding := allowedBinding(t, activated)
			binding.Deliverable = test.kind
			binding.Purpose = test.purpose
			checkProtectedPurpose(t, activated, binding, test.allowed)
		})
	}
}

func checkProtectedPurpose(
	t *testing.T, activated l1.ActivatedPolicy, binding l1.TrustedDispatchBinding, allowed bool,
) {
	t.Helper()
	adapter, err := l1.NewTrustedDispatch(activated, binding)
	if err != nil {
		t.Fatal(err)
	}
	order := []string{}
	sink := &recordingAuditSink{order: &order}
	got, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), effectWith(&order), sink)
	if allowed {
		if err != nil || got.Status != l0.DispatchAllowed || !slicesEqual(order, []string{"sink", "lease", "effect"}) {
			t.Fatalf("allowed work: %+v, %v, order %v", got, err, order)
		}
		return
	}
	refused, ok := errors.AsType[*l1.ReleaseError](err)
	if !ok || refused.Category != l1.ReleaseRejectedDenied || refused.Status != l0.DispatchBlockedPolicy ||
		len(order) != 0 {
		t.Fatalf("refused work: %+v, %v, order %v", got, err, order)
	}
}

func planStepBinding(t *testing.T, activated l1.ActivatedPolicy) l1.TrustedDispatchBinding {
	t.Helper()
	planDigest := leaf.Digest(strings.Repeat("a", 64))
	specDigest := leaf.Digest(strings.Repeat("b", 64))
	policyRevision := leaf.Digest(activated.Revision())
	binding := allowedBinding(t, activated)
	binding.ParentRunID = schemas.Set(leaf.RunID("parent-1"))
	binding.RunID = "run-child"
	binding.ChildClass = l0.ChildDispatchPlanStep
	binding.ChildDecision = nil
	binding.ChildGrant = nil
	binding.ChildStep = &l0.ChildStepDispatch{
		Binding: schemas.ChildDecisionBinding{
			ParentRunID: "parent-1", ParentPlanDigest: planDigest, ChildRequestID: "req-child",
			ChildSpecDigest: specDigest, WorkingBranchRef: "factory/parent-1",
			AllowedPaths: []string{"src/a"}, PolicyRevision: policyRevision,
		},
		Facts: l0.ChildStepFacts{
			ParentRunID: "parent-1", ParentPlanDigest: planDigest, ChildRequestID: "req-child",
			ChildSpecDigest: specDigest, WorkingBranchRef: "factory/parent-1",
			PolicyRevision: policyRevision, Operation: leaf.ActionKindWrite,
			RequestedPaths: []string{"src/a/b.go"},
		},
	}
	return binding
}

func TestProtectedEffectRequiresVerifiedChildBinding(t *testing.T) {
	activated := mustActivated(t)
	checkValidChildStep(t, activated)
	checkRefusedChildSteps(t, activated)
	checkChildStepReceiptMismatch(t, activated)
}

func validChildStep(
	t *testing.T, activated l1.ActivatedPolicy,
) (*l1.TrustedDispatch, *recordingEffect, *recordingAuditSink) {
	t.Helper()
	adapter, err := l1.NewTrustedDispatch(activated, planStepBinding(t, activated))
	if err != nil {
		t.Fatal(err)
	}
	order := []string{}
	return adapter, &recordingEffect{order: &order}, &recordingAuditSink{order: &order}
}

func checkValidChildStep(t *testing.T, activated l1.ActivatedPolicy) {
	t.Helper()
	adapter, effect, sink := validChildStep(t, activated)
	result, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1",
		Lease: &recordingLease{order: effect.order}, Apply: effect.Apply,
	}, sink)
	if err != nil || result.Status != l0.DispatchAllowed || !effect.applied ||
		!slicesEqual(*effect.order, []string{"sink", "lease", "effect"}) {
		t.Fatalf("valid child step: %+v, %v, applied %v, order %v", result, err, effect.applied, *effect.order)
	}
}

func checkRefusedChildSteps(t *testing.T, activated l1.ActivatedPolicy) {
	t.Helper()
	otherDigest := leaf.Digest(strings.Repeat("c", 64))
	for name, change := range map[string]func(*l1.TrustedDispatchBinding){
		"missing binding": func(b *l1.TrustedDispatchBinding) { b.ChildStep = nil },
		"wrong parent plan": func(b *l1.TrustedDispatchBinding) {
			b.ChildStep.Facts.ParentPlanDigest = otherDigest
		},
		"changed operation": func(b *l1.TrustedDispatchBinding) {
			b.ChildStep.Facts.Operation = leaf.ActionKindIntegrate
		},
		"stale scope": func(b *l1.TrustedDispatchBinding) {
			b.ChildStep.Facts.PolicyRevision = otherDigest
		},
		"denied path": func(b *l1.TrustedDispatchBinding) {
			b.ChildStep.Facts.RequestedPaths = []string{"src/b"}
		},
		"privileged binding": func(b *l1.TrustedDispatchBinding) {
			b.ChildStep.Facts.Privileged = true
		},
		"separate approval": func(b *l1.TrustedDispatchBinding) {
			b.ChildDecision = &schemas.Decision{DecisionID: "dec-child", RunID: "run-child"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			binding := planStepBinding(t, activated)
			change(&binding)
			adapter, err := l1.NewTrustedDispatch(activated, binding)
			if err != nil {
				t.Fatal(err)
			}
			order := []string{}
			effect := &recordingEffect{order: &order}
			_, releaseErr := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
				Operation: releaseOperation, Identity: "effect-1",
				Lease: &recordingLease{order: &order}, Apply: effect.Apply,
			}, &recordingAuditSink{order: &order})
			if category, ok := l1.IsReleaseError(releaseErr); !ok || category != l1.ReleaseRejectedDenied {
				t.Fatalf("got %v, want a denied release", releaseErr)
			}
			if effect.applied || len(order) != 0 {
				t.Error("a refused child step reached the effect")
			}
		})
	}
}

func checkChildStepReceiptMismatch(t *testing.T, activated l1.ActivatedPolicy) {
	t.Helper()
	adapter, effect, _ := validChildStep(t, activated)
	_, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1",
		Lease: &recordingLease{order: effect.order}, Apply: effect.Apply,
	}, &recordingAuditSink{order: effect.order, badReceipt: true})
	if category, ok := l1.IsReleaseError(err); !ok || category != l1.ReleaseRejectedReceipt {
		t.Fatalf("got %v, want a receipt refusal", err)
	}
	if effect.applied {
		t.Error("a mismatched receipt reached the effect")
	}
}

type linkingSink struct {
	head    string
	record  l1.JournalActivity
	receipt l1.AuditReceipt
}

func (s *linkingSink) Append(
	_ context.Context, record l1.JournalActivity, operationRef string,
) (l1.AuditReceipt, error) {
	s.record = record
	record.PrevHash = s.head
	s.receipt = l1.AuditReceipt{
		RecordID: record.ID, PrevHash: s.head, Digest: l1.HashJournalRecord(s.head, record),
		OperationRef: operationRef, Sequence: 7,
	}
	return s.receipt, nil
}

func TestReleaseReceiptBindsCommittedLink(t *testing.T) {
	adapter, _ := newReleaseFixture(t)
	head := strings.Repeat("a", 64)
	sink := &linkingSink{head: head}
	order := []string{}
	effect := &recordingEffect{order: &order}
	result, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order}, Apply: effect.Apply,
	}, sink)
	if err != nil {
		t.Fatal(err)
	}
	if !effect.applied || result.Receipt.PrevHash != head || result.Record.PrevHash != head ||
		result.Record.RowHash != result.Receipt.Digest {
		t.Fatalf("released result %+v, record %+v", result, result.Record)
	}
	assertMalformedLinkIsRefused(t, adapter)
	good := sink.receipt
	tests := map[string]func(*l1.AuditReceipt){
		"changed prev hash": func(receipt *l1.AuditReceipt) { receipt.PrevHash = strings.Repeat("b", 64) },
		"changed digest":    func(receipt *l1.AuditReceipt) { receipt.Digest = strings.Repeat("0", 64) },
		"changed operation": func(receipt *l1.AuditReceipt) { receipt.OperationRef = "other" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			receipt := good
			mutate(&receipt)
			effect := &recordingEffect{order: &order}
			_, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
				Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order},
				Apply: effect.Apply,
			}, &fixedReceiptSink{receipt: receipt})
			if category, ok := l1.IsReleaseError(err); !ok || category != l1.ReleaseRejectedReceipt {
				t.Fatalf("got %v, want a receipt mismatch", err)
			}
			if effect.applied {
				t.Error("a mismatched receipt reached the effect")
			}
		})
	}
}

// assertMalformedLinkIsRefused checks a receipt whose link is no digest, although its row hash is consistent.
func assertMalformedLinkIsRefused(t *testing.T, adapter *l1.TrustedDispatch) {
	t.Helper()
	order := []string{}
	effect := &recordingEffect{order: &order}
	_, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order}, Apply: effect.Apply,
	}, &linkingSink{head: "NOTHEX"})
	if category, ok := l1.IsReleaseError(err); !ok || category != l1.ReleaseRejectedReceipt {
		t.Fatalf("got %v, want a receipt mismatch", err)
	}
	if effect.applied {
		t.Error("a malformed link reached the effect")
	}
}

type scopedReleaseLeaseFunc func(context.Context, func() error) error

func (fn scopedReleaseLeaseFunc) Hold(ctx context.Context, apply func() error) error {
	return fn(ctx, apply)
}

func scopedReleaseRecord(t *testing.T) l1.JournalActivity {
	t.Helper()
	record, err := l1.EncodeJournalRecord(l1.JournalInput{
		ID: "permit", TraceID: "trace", Actor: "uid:1", ActionType: "broker.portal.read.allowed",
		Timestamp: releaseTime(),
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestReleaseScopedAfterAuditWithholdsOnReceiptMismatch(t *testing.T) {
	record := scopedReleaseRecord(t)
	cases := []struct {
		name, category string
		sink           recordingAuditSink
		cancelOnAppend bool
	}{
		{"sink failure", l1.ReleaseRejectedSink, recordingAuditSink{err: errors.New("db unavailable")}, false},
		{"digest mismatch", l1.ReleaseRejectedReceipt, recordingAuditSink{badReceipt: true}, false},
		{"canceled after append", l1.ReleaseRejectedCanceled, recordingAuditSink{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelOnAppend {
				tc.sink.cancel = cancel
			}
			receipt, err := l1.ReleaseScopedAfterAudit(ctx, l1.ScopedRelease{
				Record: record, OperationRef: releaseOperation, Lease: &recordingLease{},
				Apply: func(context.Context) error {
					t.Error("a withheld release reached Apply")
					return nil
				},
			}, &tc.sink)
			if category, ok := l1.IsReleaseError(err); !ok || category != tc.category {
				t.Fatalf("got %v, want %q", err, tc.category)
			}
			want := l1.AuditReceipt{}
			if tc.cancelOnAppend {
				want = tc.sink.receipt
			}
			if receipt != want || tc.sink.calls != 1 {
				t.Errorf("got receipt %+v after %d appends, want %+v after one append", receipt, tc.sink.calls, want)
			}
		})
	}
}

func TestScopedReleaseHoldsLeaseAcrossAppendAndApply(t *testing.T) {
	applyErr := errors.New("read failed")
	for _, tc := range []struct {
		name     string
		applyErr error
	}{
		{"success", nil},
		{"apply returns an error", applyErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var order []string
			sink := &recordingAuditSink{order: &order}
			receipt, err := l1.ReleaseScopedAfterAudit(t.Context(), l1.ScopedRelease{
				Record: scopedReleaseRecord(t), OperationRef: releaseOperation,
				Lease: scopedReleaseLeaseFunc(func(_ context.Context, apply func() error) error {
					order = append(order, "hold")
					defer func() { order = append(order, "release") }()
					return apply()
				}),
				Apply: func(context.Context) error {
					order = append(order, "apply")
					return tc.applyErr
				},
			}, sink)
			if !errors.Is(err, tc.applyErr) || receipt != sink.receipt || receipt.Sequence == 0 {
				t.Fatalf("got receipt %+v and %v, want committed receipt and %v", receipt, err, tc.applyErr)
			}
			if !slices.Equal(order, []string{"hold", "sink", "apply", "release"}) {
				t.Errorf("wrong release order: %v", order)
			}
		})
	}
}

func TestScopedReleasePreservesLeaseRefusal(t *testing.T) {
	refusal := errors.New("stale generation")
	sink := &recordingAuditSink{}
	got, err := l1.ReleaseScopedAfterAudit(t.Context(), l1.ScopedRelease{
		Record: scopedReleaseRecord(t), OperationRef: releaseOperation, Lease: &recordingLease{err: refusal},
		Apply: func(context.Context) error {
			t.Error("a revoked lease reached Apply")
			return nil
		},
	}, sink)
	if !errors.Is(err, refusal) || got != (l1.AuditReceipt{}) || sink.calls != 0 {
		t.Errorf("got %+v and %v with %d appends, want lease refusal without a receipt", got, err, sink.calls)
	}
}
