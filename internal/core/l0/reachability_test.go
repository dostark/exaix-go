package l0

import (
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	reachabilityKeyA = "internal/core/l0/decision.go:ConsumeDecision"
	reachabilityKeyB = "internal/core/l1/journal_record.go:EncodeFactoryJournalEvent"
	reachabilityKeyC = "internal/core/l1/run_directory.go:NewRunSlot"
)

func reachabilityRecorded(t *testing.T, key string, digest leaf.Digest) schemas.FactoryEvent {
	t.Helper()
	event, err := RecordReachability(testRunID, key, digest)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func reachabilityWired(t *testing.T, digest leaf.Digest) schemas.FactoryEvent {
	t.Helper()
	event, err := WireReachability(testRunID, reachabilityKeyA, digest)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func reachabilityRowsEvents(t *testing.T) []schemas.FactoryEvent {
	t.Helper()
	return []schemas.FactoryEvent{
		reachabilityRecorded(t, reachabilityKeyA, testDigest),
		reachabilityWired(t, testOtherDigest),
		reachabilityRecorded(t, reachabilityKeyB, testEscalationDigest),
	}
}

func reachabilityRows(t *testing.T) []ReachabilityRow {
	t.Helper()
	rows, err := FoldReachabilityLedger(testRunID, reachabilityRowsEvents(t))
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestReachabilityFoldAndClosure(t *testing.T) {
	t.Parallel()
	assertReachabilityFold(t)
	assertReachabilityFoldRejections(t)
	assertReachabilityClosure(t)
}

func assertReachabilityFold(t *testing.T) {
	t.Helper()
	rows := reachabilityRows(t)
	if len(rows) != 2 || rows[0].Key != reachabilityKeyA || rows[1].Key != reachabilityKeyB {
		t.Fatalf("rows = %+v, want two rows in key order", rows)
	}
	if rows[0].Open() || rows[0].WiredEvidence.Value != testOtherDigest || !rows[1].Open() {
		t.Errorf("rows = %+v, want A wired and B open", rows)
	}
	if rows[0].RunID != testRunID || rows[1].RunID != testRunID {
		t.Errorf("rows = %+v, want the folded run identity", rows)
	}
	otherRun, err := RecordReachability("run-2", reachabilityKeyA, testDigest)
	if err != nil {
		t.Fatal(err)
	}
	withOther := append([]schemas.FactoryEvent{otherRun}, reachabilityRowsEvents(t)...)
	folded, err := FoldReachabilityLedger(testRunID, withOther)
	if err != nil || len(folded) != 2 {
		t.Errorf("other-run fold = %+v, %v, want the same two rows", folded, err)
	}
	repeat := append(reachabilityRowsEvents(t),
		reachabilityRecorded(t, reachabilityKeyA, testDigest),
		reachabilityWired(t, testOtherDigest),
	)
	folded, err = FoldReachabilityLedger(testRunID, repeat)
	if err != nil || len(folded) != len(rows) {
		t.Errorf("repeat fold = %+v, %v, want an idempotent fold", folded, err)
	}
}

func assertReachabilityFoldRejections(t *testing.T) {
	t.Helper()
	conflictingRecord := []schemas.FactoryEvent{
		reachabilityRecorded(t, reachabilityKeyA, testDigest),
		reachabilityRecorded(t, reachabilityKeyA, testOtherDigest),
	}
	conflictingWiring := []schemas.FactoryEvent{
		reachabilityRecorded(t, reachabilityKeyA, testDigest),
		reachabilityWired(t, testOtherDigest),
		reachabilityWired(t, testEscalationDigest),
	}
	for name, events := range map[string][]schemas.FactoryEvent{
		"conflicting record": conflictingRecord,
		"conflicting wiring": conflictingWiring,
	} {
		if _, err := FoldReachabilityLedger(testRunID, events); !errors.Is(err, ErrReachabilityConflict) {
			t.Errorf("%s: %v, want a conflict", name, err)
		}
	}
	wiredOnly := []schemas.FactoryEvent{reachabilityWired(t, testOtherDigest)}
	if _, err := FoldReachabilityLedger(testRunID, wiredOnly); !errors.Is(err, ErrReachabilityWiredBeforeRecorded) {
		t.Errorf("wired first: %v, want the wiring rule", err)
	}
	malformed := reachabilityRecorded(t, reachabilityKeyA, testDigest)
	malformed.RunID = schemas.Absent[leaf.RunID]()
	if _, err := FoldReachabilityLedger(testRunID, []schemas.FactoryEvent{malformed}); err == nil {
		t.Error("accepted a reachability event with no run")
	}
	badKey := reachabilityRecorded(t, reachabilityKeyA, testDigest)
	badKey.RecordID = "decision.go"
	if _, err := FoldReachabilityLedger(testRunID, []schemas.FactoryEvent{badKey}); err == nil {
		t.Error("accepted a malformed reachability key")
	}
}

func closureExpectation() ExpectedReachability {
	return ExpectedReachability{Verified: true, RunID: testRunID, PlanDigest: testDigest, Wiring: []VerifiedWiring{
		{
			Key: reachabilityKeyA, WiringStep: "Step 8", EvidenceDigest: testOtherDigest,
			ConsumerAssertion: "TestReachabilityFoldAndClosure passes",
		},
		{
			Key: reachabilityKeyB, WiringStep: "Step 12", EvidenceDigest: testDecisionFileDigest,
			ConsumerAssertion: "TestFactoryFoldBinary passes",
		},
	}}
}

func TestReachabilityClosureRequiresMatchingRun(t *testing.T) {
	t.Parallel()
	expected := closureExpectation()
	expected.RunID = "run-2"
	if _, err := CheckVerificationClosure(reachabilityRows(t), expected); !errors.Is(err, ErrReachabilityRunMismatch) {
		t.Errorf("got %v, want a run mismatch", err)
	}
}

func assertReachabilityClosure(t *testing.T) {
	t.Helper()
	rows := reachabilityRows(t)
	expected := closureExpectation()
	unresolved, err := CheckVerificationClosure(rows, expected)
	if err != nil || len(unresolved) != 1 || unresolved[0] != reachabilityKeyB {
		t.Fatalf("closure = %v, %v, want only the open key", unresolved, err)
	}
	substituted := expected
	substituted.Wiring = append([]VerifiedWiring{}, expected.Wiring...)
	substituted.Wiring[0].EvidenceDigest = testDecisionFileDigest
	unresolved, err = CheckVerificationClosure(rows, substituted)
	if err != nil || len(unresolved) != 2 {
		t.Errorf("substituted evidence = %v, %v, want both keys", unresolved, err)
	}
	missing := expected
	missing.Wiring = append([]VerifiedWiring{}, expected.Wiring...)
	missing.Wiring = append(missing.Wiring, VerifiedWiring{
		Key: reachabilityKeyC, WiringStep: "Step 12", EvidenceDigest: testDigest,
		ConsumerAssertion: "TestX passes",
	})
	unresolved, err = CheckVerificationClosure(rows, missing)
	if err != nil || len(unresolved) != 2 || unresolved[0] != reachabilityKeyB ||
		unresolved[1] != reachabilityKeyC {
		t.Errorf("missing key = %v, %v, want B and C", unresolved, err)
	}
	unexpected := ExpectedReachability{
		Verified: true, RunID: testRunID, PlanDigest: testDigest, Wiring: expected.Wiring[:1],
	}
	if _, err := CheckVerificationClosure(rows, unexpected); !errors.Is(err, ErrReachabilityUnexpectedKey) {
		t.Errorf("unexpected row: %v, want the plan rule", err)
	}
	empty := ExpectedReachability{Verified: true, RunID: testRunID, PlanDigest: testDigest}
	if _, err := CheckVerificationClosure(nil, empty); err != nil {
		t.Errorf("a verified empty ledger did not close: %v", err)
	}
	absent := ExpectedReachability{}
	if _, err := CheckVerificationClosure(rows, absent); !errors.Is(err, ErrReachabilityExpectedAbsent) {
		t.Errorf("absent expectations: %v, want a refusal", err)
	}
	assertClosureExpectationRejections(t, expected)
}

func assertClosureExpectationRejections(t *testing.T, expected ExpectedReachability) {
	t.Helper()
	for name, invalid := range map[string]VerifiedWiring{
		"no step":    {Key: reachabilityKeyA, EvidenceDigest: testDigest, ConsumerAssertion: "x"},
		"no proof":   {Key: reachabilityKeyA, WiringStep: "Step 8", EvidenceDigest: testDigest},
		"bad digest": {Key: reachabilityKeyA, WiringStep: "Step 8", EvidenceDigest: "short", ConsumerAssertion: "x"},
		"bad key":    {Key: "decision.go", WiringStep: "Step 8", EvidenceDigest: testDigest, ConsumerAssertion: "x"},
	} {
		invalidExpected := ExpectedReachability{
			Verified: true, RunID: testRunID, PlanDigest: testDigest, Wiring: []VerifiedWiring{invalid},
		}
		if _, err := CheckVerificationClosure(nil, invalidExpected); err == nil {
			t.Errorf("%s: accepted an invalid expectation", name)
		}
	}
	duplicate := ExpectedReachability{
		Verified: true, RunID: testRunID, PlanDigest: testDigest,
		Wiring: []VerifiedWiring{expected.Wiring[0], expected.Wiring[0]},
	}
	if _, err := CheckVerificationClosure(nil, duplicate); err == nil {
		t.Error("accepted a duplicate expected key")
	}
}
