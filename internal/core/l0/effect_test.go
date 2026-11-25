package l0

import (
	"errors"
	"regexp"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	testEffectID    leaf.EffectID = "eff-1"
	testPolicyRev   string        = "policy-rev-1"
	keyKnownAnswer  string        = "f0ee4070208ef212a487691b177b2823c1f4123b12fe339218c2ed5535872ab0"
	keyShiftedSplit string        = "60d7b7e87169b9d47b0fa58e755ffa3ef42630aa353d6bac2397ebcc9f0ab171"
)

func testIntent() schemas.EffectIntent {
	return schemas.EffectIntent{
		EffectID: testEffectID, RunID: testRunID, OperationID: "op-1", IdempotencyKey: "key-1",
		Kind: leaf.EffectKindRefUpdate,
	}
}

func effectEvent(eventType schemas.FactoryEventType, status leaf.EffectStatus, result string) schemas.FactoryEvent {
	event := schemas.FactoryEvent{
		Version: 1, Type: eventType, RecordID: string(testEffectID), ContentDigest: testDigest,
	}
	if status != "" {
		event.EffectStatus = schemas.Set(status)
		event.ObservedResult = schemas.Set(result)
	}
	return event
}

func intendedEvent() schemas.FactoryEvent {
	return effectEvent(schemas.FactoryEventEffectIntended, "", "")
}

func unknownEvent() schemas.FactoryEvent {
	return effectEvent(schemas.FactoryEventEffectOutcomeUnknown, "", "")
}

func finishedEvent(status leaf.EffectStatus) schemas.FactoryEvent {
	return effectEvent(schemas.FactoryEventEffectFinished, status, "ref moved")
}

func TestIdempotencyKeyIsDeterministicAndCollisionResistant(t *testing.T) {
	derive := func(run, operation string, kind leaf.EffectKind, digest leaf.Digest) string {
		key, err := DeriveIdempotencyKey(leaf.RunID(run), leaf.OperationID(operation), kind, digest)
		if err != nil {
			t.Fatalf("DeriveIdempotencyKey(%q, %q, %q): %v", run, operation, kind, err)
		}
		return key
	}
	key := derive("run-1", "op-1", leaf.EffectKindRefUpdate, testDigest)
	if key != keyKnownAnswer {
		t.Fatalf("known answer: got %s, want %s", key, keyKnownAnswer)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(key) {
		t.Fatalf("not a lowercase hex SHA-256: %q", key)
	}
	if again := derive("run-1", "op-1", leaf.EffectKindRefUpdate, testDigest); again != key {
		t.Fatal("the key is not deterministic")
	}
	split := derive("run-1op", "-1", leaf.EffectKindRefUpdate, testDigest)
	if split != keyShiftedSplit || split == key {
		t.Fatalf("a shifted field boundary collides: %s", split)
	}
	variants := map[string]string{
		"run":       derive("run-2", "op-1", leaf.EffectKindRefUpdate, testDigest),
		"operation": derive("run-1", "op-2", leaf.EffectKindRefUpdate, testDigest),
		"kind":      derive("run-1", "op-1", leaf.EffectKindMerge, testDigest),
		"digest":    derive("run-1", "op-1", leaf.EffectKindRefUpdate, testOtherDigest),
	}
	seen := map[string]string{key: "base"}
	for name, variant := range variants {
		if other, collided := seen[variant]; collided {
			t.Errorf("%s collides with %s", name, other)
		}
		seen[variant] = name
	}
}

func TestIdempotencyKeyRejectsInvalidInputs(t *testing.T) {
	cases := map[string]func() (string, error){
		"empty run": func() (string, error) {
			return DeriveIdempotencyKey("", "op-1", leaf.EffectKindRefUpdate, testDigest)
		},
		"empty operation": func() (string, error) {
			return DeriveIdempotencyKey("run-1", "", leaf.EffectKindRefUpdate, testDigest)
		},
		"unknown kind": func() (string, error) {
			return DeriveIdempotencyKey("run-1", "op-1", "other", testDigest)
		},
		"empty kind": func() (string, error) {
			return DeriveIdempotencyKey("run-1", "op-1", "", testDigest)
		},
		"malformed digest": func() (string, error) {
			return DeriveIdempotencyKey("run-1", "op-1", leaf.EffectKindRefUpdate, "short")
		},
	}
	for name, derive := range cases {
		if key, err := derive(); !errors.Is(err, ErrInvalidFactoryEventInput) || key != "" {
			t.Errorf("%s: got %q %v", name, key, err)
		}
	}
}

func TestEffectFirstDispatchExecutesAndRecordsTheIntent(t *testing.T) {
	plan, err := PlanEffectDispatch(testIntent(), testDigest, nil, testDecisionRef, testPolicyRev)
	if err != nil || plan.Action != EffectActionExecute || plan.Event == nil || plan.Security != nil {
		t.Fatalf("got %+v %v", plan, err)
	}
	if plan.Event.Type != schemas.FactoryEventEffectIntended || plan.Event.RecordID != string(testEffectID) ||
		plan.Event.ContentDigest != testDigest {
		t.Fatalf("unexpected event %+v", plan.Event)
	}
	requireValidFactoryEvent(t, *plan.Event)
}

func TestEffectRetryAfterRecordedResultDoesNotReExecute(t *testing.T) {
	for _, status := range []leaf.EffectStatus{leaf.EffectStatusSucceeded, leaf.EffectStatusFailed} {
		events := []schemas.FactoryEvent{intendedEvent(), finishedEvent(status)}
		plan, err := PlanEffectDispatch(testIntent(), testDigest, events, testDecisionRef, testPolicyRev)
		if err != nil || plan.Action != EffectActionReturnRecorded || plan.Event != nil || plan.Security != nil {
			t.Fatalf("%s: got %+v %v", status, plan, err)
		}
		if plan.Recorded == nil || plan.Recorded.Status != status || plan.Recorded.ObservedResult != "ref moved" {
			t.Fatalf("%s: recorded result %+v", status, plan.Recorded)
		}
	}
	reconciled := []schemas.FactoryEvent{
		intendedEvent(), unknownEvent(),
		effectEvent(schemas.FactoryEventEffectReconciled, leaf.EffectStatusSucceeded, "ref found"),
	}
	plan, err := PlanEffectDispatch(testIntent(), testDigest, reconciled, testDecisionRef, testPolicyRev)
	if err != nil || plan.Action != EffectActionReturnRecorded || plan.Recorded.ObservedResult != "ref found" {
		t.Fatalf("a reconciled effect: got %+v %v", plan, err)
	}
}

func TestEffectAmbiguousOrInterruptedOutcomeParksAcrossRetries(t *testing.T) {
	cases := map[string][]schemas.FactoryEvent{
		"interrupted after the intent": {intendedEvent()},
		"outcome unknown":              {intendedEvent(), unknownEvent()},
	}
	for name, events := range cases {
		for attempt := range 3 {
			plan, err := PlanEffectDispatch(testIntent(), testDigest, events, testDecisionRef, testPolicyRev)
			if err != nil || plan.Action != EffectActionParkReconciliation || plan.Event != nil {
				t.Fatalf("%s attempt %d: got %+v %v", name, attempt, plan, err)
			}
			if plan.Security == nil || plan.Security.Outcome != schemas.SecurityOutcomeUnknown ||
				plan.Security.DecisionRef != testDecisionRef || plan.Security.PolicyRevision != testPolicyRev ||
				!plan.Security.EffectRef.IsSet() || plan.Security.EffectRef.Value != testEffectID {
				t.Fatalf("%s: security event %+v", name, plan.Security)
			}
			requireValidSecurityEvent(t, *plan.Security)
		}
	}
}

func TestEffectNewGrantNeverErasesPriorIntent(t *testing.T) {
	events := []schemas.FactoryEvent{intendedEvent()}
	plan, err := PlanEffectDispatch(testIntent(), testDigest, events, "dec-new-grant", "policy-rev-2")
	if err != nil || plan.Action == EffectActionExecute || plan.Event != nil {
		t.Fatalf("a new grant re-executed an earlier intent: %+v %v", plan, err)
	}
	twice := []schemas.FactoryEvent{intendedEvent(), intendedEvent()}
	if _, foldErr := FoldEffectState(testEffectID, twice); foldErr == nil {
		t.Fatal("a second intent event was accepted")
	}
	other := effectEvent(schemas.FactoryEventEffectIntended, "", "")
	other.RecordID = "eff-2"
	state, err := FoldEffectState(testEffectID, []schemas.FactoryEvent{other})
	if err != nil || state.Known {
		t.Fatalf("the intent of another effect changed this one: %+v %v", state, err)
	}
}

func TestEffectOutcomeUnknownExitsOnlyViaReconciliation(t *testing.T) {
	unknown := []schemas.FactoryEvent{intendedEvent(), unknownEvent()}
	if _, _, err := RecordEffectOutcome(testIntent(), testDigest, unknown, EffectReport{
		Status: leaf.EffectStatusSucceeded, ObservedResult: "late",
	}, testDecisionRef, testPolicyRev); !errors.Is(err, ErrEffectNotIntended) {
		t.Errorf("a result recorded on an unknown outcome: got %v", err)
	}
	event, security, err := ReconcileEffect(testIntent(), testDigest, unknown, EffectReport{
		Status: leaf.EffectStatusSucceeded, ObservedResult: "ref found",
	}, testDecisionRef, testPolicyRev)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if event.Type != schemas.FactoryEventEffectReconciled || event.EffectStatus.Value != leaf.EffectStatusSucceeded ||
		event.ObservedResult.Value != "ref found" || security.Outcome != schemas.SecurityOutcomeApproved {
		t.Fatalf("unexpected reconciliation %+v %+v", event, security)
	}
	requireValidFactoryEvent(t, event)
	requireValidSecurityEvent(t, security)
	state, err := FoldEffectState(testEffectID, append(unknown, event))
	if err != nil || state.Status != leaf.EffectStatusSucceeded {
		t.Fatalf("fold after the reconciliation: %+v %v", state, err)
	}

	failed, denied, err := ReconcileEffect(testIntent(), testDigest, unknown, EffectReport{
		Status: leaf.EffectStatusFailed, ObservedResult: "ref unchanged",
	}, testDecisionRef, testPolicyRev)
	if err != nil || failed.EffectStatus.Value != leaf.EffectStatusFailed ||
		denied.Outcome != schemas.SecurityOutcomeDenied {
		t.Fatalf("a failed reconciliation: %+v %+v %v", failed, denied, err)
	}
}

func TestEffectReconcileRejectsOtherStatesAndBadReceipts(t *testing.T) {
	unknown := []schemas.FactoryEvent{intendedEvent(), unknownEvent()}
	settle := EffectReport{Status: leaf.EffectStatusSucceeded, ObservedResult: "x"}
	for name, events := range map[string][]schemas.FactoryEvent{
		"interrupted":    {intendedEvent()},
		"never intended": nil,
		"finished":       {intendedEvent(), finishedEvent(leaf.EffectStatusFailed)},
	} {
		_, _, err := ReconcileEffect(testIntent(), testDigest, events, settle, testDecisionRef, testPolicyRev)
		if !errors.Is(err, ErrEffectNotUnknown) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	for name, receipt := range map[string]EffectReport{
		"an unknown status":  {Status: leaf.EffectStatusOutcomeUnknown, ObservedResult: "x"},
		"no observed result": {Status: leaf.EffectStatusSucceeded},
	} {
		_, _, err := ReconcileEffect(testIntent(), testDigest, unknown, receipt, testDecisionRef, testPolicyRev)
		if err == nil {
			t.Errorf("a receipt with %s was accepted", name)
		}
	}
}

func TestEffectRecordOutcomeFollowsTheIntent(t *testing.T) {
	intended := []schemas.FactoryEvent{intendedEvent()}
	for _, status := range []leaf.EffectStatus{leaf.EffectStatusSucceeded, leaf.EffectStatusFailed} {
		event, security, err := RecordEffectOutcome(testIntent(), testDigest, intended, EffectReport{
			Status: status, ObservedResult: "ref moved",
		}, testDecisionRef, testPolicyRev)
		if err != nil || security != nil || event.Type != schemas.FactoryEventEffectFinished ||
			event.EffectStatus.Value != status {
			t.Fatalf("%s: got %+v %+v %v", status, event, security, err)
		}
		requireValidFactoryEvent(t, event)
	}
	event, security, err := RecordEffectOutcome(testIntent(), testDigest, intended, EffectReport{
		Status: leaf.EffectStatusOutcomeUnknown,
	}, testDecisionRef, testPolicyRev)
	if err != nil || event.Type != schemas.FactoryEventEffectOutcomeUnknown || security == nil ||
		security.Outcome != schemas.SecurityOutcomeUnknown {
		t.Fatalf("an unknown outcome: got %+v %+v %v", event, security, err)
	}
	requireValidFactoryEvent(t, event)
	requireValidSecurityEvent(t, *security)
	for name, events := range map[string][]schemas.FactoryEvent{
		"never intended": nil,
		"already done":   {intendedEvent(), finishedEvent(leaf.EffectStatusSucceeded)},
	} {
		if _, _, err := RecordEffectOutcome(testIntent(), testDigest, events, EffectReport{
			Status: leaf.EffectStatusSucceeded, ObservedResult: "x",
		}, testDecisionRef, testPolicyRev); !errors.Is(err, ErrEffectNotIntended) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, _, err := RecordEffectOutcome(testIntent(), testDigest, intended, EffectReport{
		Status: leaf.EffectStatusSucceeded,
	}, testDecisionRef, testPolicyRev); err == nil {
		t.Error("a finished effect without an observed result was accepted")
	}
	if _, _, err := RecordEffectOutcome(testIntent(), testDigest, intended, EffectReport{
		Status: leaf.EffectStatusIntended, ObservedResult: "x",
	}, testDecisionRef, testPolicyRev); err == nil {
		t.Error("an intended status was accepted as an outcome")
	}
}

func TestEffectFoldRejectsIllegalSequences(t *testing.T) {
	bad := map[string][]schemas.FactoryEvent{
		"finished before intended": {finishedEvent(leaf.EffectStatusSucceeded)},
		"unknown before intended":  {unknownEvent()},
		"finished twice": {
			intendedEvent(), finishedEvent(leaf.EffectStatusSucceeded), finishedEvent(leaf.EffectStatusFailed),
		},
		"reconciled without unknown": {
			intendedEvent(), effectEvent(schemas.FactoryEventEffectReconciled, leaf.EffectStatusFailed, "x"),
		},
		"finished after unknown": {intendedEvent(), unknownEvent(), finishedEvent(leaf.EffectStatusSucceeded)},
	}
	for name, events := range bad {
		if _, err := FoldEffectState(testEffectID, events); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestEffectReconcileRejectsUnknownStatusAndReturnsZeroOnError(t *testing.T) {
	unknown := []schemas.FactoryEvent{intendedEvent(), unknownEvent()}
	for name, status := range map[string]leaf.EffectStatus{"empty": "", "bogus": "bogus"} {
		event, sec, err := ReconcileEffect(testIntent(), testDigest, unknown, EffectReport{
			Status: status, ObservedResult: "ok",
		}, testDecisionRef, testPolicyRev)
		if !errors.Is(err, ErrInvalidFactoryEventInput) {
			t.Errorf("%s status: want invalid input, got %v (event=%+v sec=%+v)", name, err, event, sec)
		}
		if event != (schemas.FactoryEvent{}) || sec != (schemas.SecurityEvent{}) {
			t.Errorf("%s status: want zero values on error, got %+v %+v", name, event, sec)
		}
	}
	reconcileEvent, reconcileSec, err := ReconcileEffect(testIntent(), testDigest, unknown, EffectReport{
		Status: leaf.EffectStatusSucceeded, ObservedResult: "ok",
	}, "", testPolicyRev)
	if !errors.Is(err, ErrInvalidFactoryEventInput) ||
		reconcileEvent != (schemas.FactoryEvent{}) || reconcileSec != (schemas.SecurityEvent{}) {
		t.Errorf("bad decision ref in reconcile: got %+v %+v %v", reconcileEvent, reconcileSec, err)
	}
	intended := []schemas.FactoryEvent{intendedEvent()}
	recordEvent, recordSec, err := RecordEffectOutcome(testIntent(), testDigest, intended, EffectReport{
		Status: leaf.EffectStatusOutcomeUnknown,
	}, "", testPolicyRev)
	if !errors.Is(err, ErrInvalidFactoryEventInput) ||
		recordEvent != (schemas.FactoryEvent{}) || recordSec != nil {
		t.Errorf("bad decision ref in record outcome: got %+v %+v %v", recordEvent, recordSec, err)
	}
}

func FuzzEffectEventFold(f *testing.F) {
	f.Add([]byte{0, 1})
	f.Add([]byte{0, 2, 3})
	f.Add([]byte{})
	build := []func() schemas.FactoryEvent{
		intendedEvent, unknownEvent,
		func() schemas.FactoryEvent { return finishedEvent(leaf.EffectStatusSucceeded) },
		func() schemas.FactoryEvent { return finishedEvent(leaf.EffectStatusFailed) },
		func() schemas.FactoryEvent {
			return effectEvent(schemas.FactoryEventEffectReconciled, leaf.EffectStatusSucceeded, "found")
		},
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		events := make([]schemas.FactoryEvent, len(raw))
		for i, b := range raw {
			events[i] = build[int(b)%len(build)]()
		}
		state, err := FoldEffectState(testEffectID, events)
		plan, planErr := PlanEffectDispatch(testIntent(), testDigest, events, testDecisionRef, testPolicyRev)
		if (err == nil) != (planErr == nil) {
			t.Fatalf("fold %v and plan %v disagree", err, planErr)
		}
		if err != nil {
			return
		}
		wantExecute := !state.Known
		if (plan.Action == EffectActionExecute) != wantExecute {
			t.Fatalf("status %q gave action %q", state.Status, plan.Action)
		}
		if plan.Action == EffectActionExecute && len(events) > 0 {
			t.Fatal("an effect with prior events was executed again")
		}
	})
}

func TestEffectRejectsEmptyIdempotencyKeyAndPolicyRevision(t *testing.T) {
	noKey := testIntent()
	noKey.IdempotencyKey = ""
	if plan, err := PlanEffectDispatch(noKey, testDigest, nil, testDecisionRef, testPolicyRev); !errors.Is(
		err, ErrInvalidFactoryEventInput) || plan.Event != nil {
		t.Errorf("an empty idempotency key: got %+v %v", plan, err)
	}
	parked := []schemas.FactoryEvent{intendedEvent()}
	if plan, err := PlanEffectDispatch(testIntent(), testDigest, parked, testDecisionRef, ""); !errors.Is(
		err, ErrInvalidFactoryEventInput) || plan.Security != nil {
		t.Errorf("an empty policy revision on a parked effect: got %+v %v", plan, err)
	}
}
