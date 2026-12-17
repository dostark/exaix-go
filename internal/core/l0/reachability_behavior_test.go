package l0

import (
	"errors"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Independent behavior cases for internal/core/l0/reachability.go, kept separate from the
// original reachability_test.go unit conventions.

func TestReachabilityIndependentBehavior(t *testing.T) {
	t.Parallel()
	t.Run("fold_empty_and_non_reachability_events", testReachabilityFoldEmpty)
	t.Run("fold_sorted_and_repeat_after_wired_preserves_wiring", testReachabilityFoldSortedRepeat)
	t.Run("fold_conflicting_record_after_wired_refused", testReachabilityFoldConflict)
	t.Run("fold_other_run_bad_events_ignored_and_malformed_inputs_refused", testReachabilityFoldOtherRun)
	t.Run("closure_full_pass_and_mixed_unresolved_sorted", testReachabilityClosureFull)
	t.Run("closure_malformed_expected_run_and_whitespace_fields", testReachabilityClosureMalformed)
	t.Run("valid_non_ascii_round_trip", testReachabilityNonASCII)
}

func testReachabilityFoldEmpty(t *testing.T) {
	t.Helper()
	t.Parallel()
	rows, err := FoldReachabilityLedger(testRunID, nil)
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty fold = %+v, %v, want empty nil", rows, err)
	}
	unrelated := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventRunStateChanged,
		RecordID: "ignored", ContentDigest: testDigest,
	}
	rows, err = FoldReachabilityLedger(testRunID, []schemas.FactoryEvent{unrelated})
	if err != nil || len(rows) != 0 {
		t.Fatalf("unrelated event fold = %+v, %v, want empty nil", rows, err)
	}
}

func testReachabilityFoldSortedRepeat(t *testing.T) {
	t.Helper()
	t.Parallel()
	events := []schemas.FactoryEvent{
		reachabilityRecorded(t, reachabilityKeyC, testEscalationDigest),
		reachabilityRecorded(t, reachabilityKeyA, testDigest),
		reachabilityRecorded(t, reachabilityKeyB, testOtherDigest),
		reachabilityWired(t, testOtherDigest),
		reachabilityRecorded(t, reachabilityKeyA, testDigest),
	}
	rows, err := FoldReachabilityLedger(testRunID, events)
	if err != nil {
		t.Fatalf("fold error: %v", err)
	}
	wantKeys := []string{reachabilityKeyA, reachabilityKeyB, reachabilityKeyC}
	gotKeys := []string{rows[0].Key, rows[1].Key, rows[2].Key}
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("keys = %v, want %v", gotKeys, wantKeys)
	}
	if rows[0].Open() || rows[0].WiredEvidence.Value != testOtherDigest {
		t.Fatalf("repeat record cleared wiring: %+v", rows[0])
	}
	if !rows[1].Open() || !rows[2].Open() {
		t.Fatalf("B and C should remain open: %+v", rows)
	}
}

func testReachabilityFoldConflict(t *testing.T) {
	t.Helper()
	t.Parallel()
	events := []schemas.FactoryEvent{
		reachabilityRecorded(t, reachabilityKeyA, testDigest),
		reachabilityWired(t, testOtherDigest),
		reachabilityRecorded(t, reachabilityKeyA, testEscalationDigest),
	}
	if _, err := FoldReachabilityLedger(testRunID, events); !errors.Is(err, ErrReachabilityConflict) {
		t.Fatalf("got %v, want ErrReachabilityConflict", err)
	}
}

func testReachabilityFoldOtherRun(t *testing.T) {
	t.Helper()
	t.Parallel()
	otherRunBad := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventReachabilityWired,
		RecordID: "bad-key", ContentDigest: "bad-digest",
		RunID: schemas.Set(leaf.RunID("run-other")),
	}
	rows, err := FoldReachabilityLedger(testRunID, []schemas.FactoryEvent{
		otherRunBad,
		reachabilityRecorded(t, reachabilityKeyA, testDigest),
	})
	if err != nil || len(rows) != 1 || rows[0].Key != reachabilityKeyA {
		t.Fatalf("other-run bad event broke fold: %+v, %v", rows, err)
	}
	if _, err := FoldReachabilityLedger("", nil); err == nil {
		t.Fatal("accepted empty runID")
	}
	badDigest := reachabilityRecorded(t, reachabilityKeyA, testDigest)
	badDigest.ContentDigest = "not-a-digest"
	if _, err := FoldReachabilityLedger(testRunID, []schemas.FactoryEvent{badDigest}); err == nil {
		t.Fatal("accepted malformed digest")
	}
}

func testReachabilityClosureFull(t *testing.T) {
	t.Helper()
	t.Parallel()
	wiredB, err := WireReachability(testRunID, reachabilityKeyB, testDecisionFileDigest)
	if err != nil {
		t.Fatal(err)
	}
	events := append(reachabilityRowsEvents(t), wiredB)
	rows, err := FoldReachabilityLedger(testRunID, events)
	if err != nil {
		t.Fatal(err)
	}
	unresolved, err := CheckVerificationClosure(rows, closureExpectation())
	if err != nil || len(unresolved) != 0 {
		t.Fatalf("full closure = %v, %v, want empty nil", unresolved, err)
	}

	// C missing, B wrong digest, A exact match -> unresolved sorted [B, C].
	mixed := ExpectedReachability{
		Verified: true,
		RunID:    testRunID,
		Wiring: []VerifiedWiring{
			{
				Key: reachabilityKeyC, WiringStep: "Step 9", EvidenceDigest: testDigest,
				ConsumerAssertion: "TestC",
			},
			{
				Key: reachabilityKeyA, WiringStep: "Step 8", EvidenceDigest: testOtherDigest,
				ConsumerAssertion: "TestA",
			},
			{
				Key: reachabilityKeyB, WiringStep: "Step 8", EvidenceDigest: testEscalationDigest,
				ConsumerAssertion: "TestB",
			},
		},
	}
	unresolved, err = CheckVerificationClosure(rows, mixed)
	want := []string{reachabilityKeyB, reachabilityKeyC}
	if err != nil || !slices.Equal(unresolved, want) {
		t.Fatalf("mixed unresolved = %v, %v, want %v", unresolved, err, want)
	}
}

func testReachabilityClosureMalformed(t *testing.T) {
	t.Helper()
	t.Parallel()
	badRun := closureExpectation()
	badRun.RunID = ""
	if _, err := CheckVerificationClosure(nil, badRun); err == nil {
		t.Fatal("accepted empty expected RunID")
	}
	wsStep := ExpectedReachability{
		Verified: true,
		RunID:    testRunID,
		Wiring: []VerifiedWiring{
			{Key: reachabilityKeyA, WiringStep: "   ", EvidenceDigest: testDigest, ConsumerAssertion: "TestA"},
		},
	}
	if _, err := CheckVerificationClosure(nil, wsStep); err == nil {
		t.Fatal("accepted whitespace WiringStep")
	}
}

func testReachabilityNonASCII(t *testing.T) {
	t.Helper()
	t.Parallel()
	key := reachabilityKeyA
	runID := leaf.RunID("run-é-✓")
	recorded, err := RecordReachability(runID, key, testDigest)
	if err != nil {
		t.Fatal(err)
	}
	wired, err := WireReachability(runID, key, testOtherDigest)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := FoldReachabilityLedger(runID, []schemas.FactoryEvent{recorded, wired})
	if err != nil || len(rows) != 1 || rows[0].Key != key || rows[0].RunID != runID {
		t.Fatalf("non-ASCII fold = %+v, %v", rows, err)
	}
	expected := ExpectedReachability{
		Verified: true, RunID: runID,
		Wiring: []VerifiedWiring{{
			Key: key, WiringStep: "Step 8", EvidenceDigest: testOtherDigest,
			ConsumerAssertion: "TestNonASCII",
		}},
	}
	unresolved, err := CheckVerificationClosure(rows, expected)
	if err != nil || len(unresolved) != 0 {
		t.Fatalf("non-ASCII closure = %v, %v", unresolved, err)
	}
}

func TestReachabilityClosureRefusesDuplicateRows(t *testing.T) {
	t.Parallel()
	rows := []ReachabilityRow{
		{
			RunID: testRunID, Key: reachabilityKeyA, AddedEvidence: testDigest,
			WiredEvidence: schemas.Set(testOtherDigest),
		},
		{
			RunID: testRunID, Key: reachabilityKeyA, AddedEvidence: testDigest,
			WiredEvidence: schemas.Set(testEscalationDigest),
		},
	}
	expected := ExpectedReachability{
		Verified: true, RunID: testRunID,
		Wiring: []VerifiedWiring{{
			Key: reachabilityKeyA, WiringStep: "Step 8", EvidenceDigest: testOtherDigest,
			ConsumerAssertion: "TestReachabilityClosureRefusesDuplicateRows",
		}},
	}
	if _, err := CheckVerificationClosure(rows, expected); !errors.Is(err, ErrReachabilityDuplicateRow) {
		t.Fatalf("duplicate rows: %v, want ErrReachabilityDuplicateRow", err)
	}
}

func assertReachabilityInvalidInput(t *testing.T, label string, err error) {
	t.Helper()
	if !errors.Is(err, ErrInvalidFactoryEventInput) {
		t.Errorf("%s: %v, want invalid input", label, err)
	}
}

func TestReachabilityRefusesInvalidUTF8(t *testing.T) {
	t.Parallel()
	const invalid = "\xff"
	badRunID := leaf.RunID("run-" + invalid)
	badKey := "internal/core/l0/" + invalid + ".go:F"

	_, err := RecordReachability(badRunID, reachabilityKeyA, testDigest)
	assertReachabilityInvalidInput(t, "RecordReachability invalid run ID", err)
	_, err = RecordReachability(testRunID, badKey, testDigest)
	assertReachabilityInvalidInput(t, "RecordReachability invalid key", err)

	_, err = FoldReachabilityLedger(badRunID, nil)
	assertReachabilityInvalidInput(t, "FoldReachabilityLedger invalid run ID", err)
	badKeyEvent := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventReachabilityRecorded,
		RecordID: badKey, ContentDigest: testDigest, RunID: schemas.Set(testRunID),
	}
	_, err = FoldReachabilityLedger(testRunID, []schemas.FactoryEvent{badKeyEvent})
	assertReachabilityInvalidInput(t, "FoldReachabilityLedger invalid key", err)

	badExpected := closureExpectation()
	badExpected.RunID = badRunID
	_, err = CheckVerificationClosure(nil, badExpected)
	assertReachabilityInvalidInput(t, "CheckVerificationClosure invalid expected run ID", err)
	badExpectedWiring := closureExpectation()
	badExpectedWiring.Wiring[0].Key = badKey
	_, err = CheckVerificationClosure(nil, badExpectedWiring)
	assertReachabilityInvalidInput(t, "CheckVerificationClosure invalid expected key", err)
	badExpectedDigest := closureExpectation()
	badExpectedDigest.Wiring[0].EvidenceDigest = leaf.Digest(invalid)
	_, err = CheckVerificationClosure(nil, badExpectedDigest)
	assertReachabilityInvalidInput(t, "CheckVerificationClosure invalid expected digest", err)
	badWired := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventReachabilityWired,
		RecordID: reachabilityKeyA, ContentDigest: leaf.Digest(invalid),
		RunID: schemas.Set(testRunID),
	}
	_, err = FoldReachabilityLedger(testRunID, []schemas.FactoryEvent{badWired})
	assertReachabilityInvalidInput(t, "FoldReachabilityLedger invalid wired digest", err)
	badRowKey := ReachabilityRow{RunID: testRunID, Key: badKey, AddedEvidence: testDigest}
	_, err = CheckVerificationClosure([]ReachabilityRow{badRowKey}, closureExpectation())
	assertReachabilityInvalidInput(t, "CheckVerificationClosure invalid row key", err)
	badRowRun := ReachabilityRow{RunID: badRunID, Key: reachabilityKeyA, AddedEvidence: testDigest}
	_, err = CheckVerificationClosure([]ReachabilityRow{badRowRun}, closureExpectation())
	assertReachabilityInvalidInput(t, "CheckVerificationClosure invalid row run ID", err)

	otherRun := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventReachabilityRecorded,
		RecordID: badKey, ContentDigest: leaf.Digest(invalid),
		RunID: schemas.Set(badRunID),
	}
	valid := reachabilityRecorded(t, reachabilityKeyA, testDigest)
	rows, err := FoldReachabilityLedger(testRunID, []schemas.FactoryEvent{otherRun, valid})
	if err != nil || len(rows) != 1 || rows[0].Key != reachabilityKeyA {
		t.Fatalf("other-run invalid UTF-8 event broke fold: %+v, %v", rows, err)
	}
}
