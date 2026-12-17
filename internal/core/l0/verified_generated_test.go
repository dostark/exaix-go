package l0

import (
	"testing"

	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"

	"github.com/dostark/exaix-go/internal/verified/reachability/ReachabilityImpl"
	"github.com/dostark/exaix-go/internal/verified/reachability/ReachabilityModel"
)

func generatedText(value string) _dafny.Sequence {
	return _dafny.UnicodeSeqOfUtf8Bytes(value)
}

func generatedRecorded(key, digest string) ReachabilityModel.Event {
	return ReachabilityModel.Companion_Event_.Create_Recorded_(generatedText(key), generatedText(digest))
}

func generatedWired(key, digest string) ReachabilityModel.Event {
	return ReachabilityModel.Companion_Event_.Create_Wired_(generatedText(key), generatedText(digest))
}

func generatedExpectedEntry(key, digest string) ReachabilityModel.ExpectedEntry {
	return ReachabilityModel.Companion_ExpectedEntry_.Create_ExpectedEntry_(
		generatedText(key), generatedText(digest),
	)
}

func generatedObserved(runID, key string, wired bool, digest string) ReachabilityModel.ObservedRow {
	opt := ReachabilityModel.Companion_OptDigest_.Create_Absent_()
	if wired {
		opt = ReachabilityModel.Companion_OptDigest_.Create_Present_(generatedText(digest))
	}
	return ReachabilityModel.Companion_ObservedRow_.Create_ObservedRow_(
		generatedText(runID), generatedText(key), opt,
	)
}

func generatedClosure(
	verified bool, expectedRun string, rows, expected []any,
) ReachabilityModel.ClosureResult {
	return ReachabilityImpl.Companion_Default___.CheckClosure(
		verified, generatedText(expectedRun), _dafny.SeqOf(rows...), _dafny.SeqOf(expected...),
	)
}

func TestGeneratedReachabilityRefusals(t *testing.T) {
	t.Parallel()
	t.Run("fold conflict refusal", testGeneratedFoldConflict)
	t.Run("fold wired-before-recorded refusal", testGeneratedFoldWiredFirst)
	t.Run("fold accepts recorded then wired", testGeneratedFoldValid)
	t.Run("closure expected absent refusal", testGeneratedClosureAbsent)
	t.Run("closure duplicate expected refusal", testGeneratedClosureDuplicateExpected)
	t.Run("closure run mismatch refusal", testGeneratedClosureRunMismatch)
	t.Run("closure unexpected key refusal", testGeneratedClosureUnexpectedKey)
	t.Run("closure duplicate row refusal", testGeneratedClosureDuplicateRow)
	t.Run("closure accepts matching row", testGeneratedClosureValid)
}

func testGeneratedFoldConflict(t *testing.T) {
	t.Helper()
	t.Parallel()
	events := _dafny.SeqOf(generatedRecorded("a", "d1"), generatedRecorded("a", "d2"))
	res := ReachabilityImpl.Companion_Default___.FoldLedger(events)
	if !res.Is_FoldErrResult() || !res.Dtor_err().Is_Conflict() {
		t.Fatalf("conflicting record result = %v", res)
	}
}

func testGeneratedFoldWiredFirst(t *testing.T) {
	t.Helper()
	t.Parallel()
	events := _dafny.SeqOf(generatedWired("a", "d2"))
	res := ReachabilityImpl.Companion_Default___.FoldLedger(events)
	if !res.Is_FoldErrResult() || !res.Dtor_err().Is_WiredBeforeRecorded() {
		t.Fatalf("wired-first result = %v", res)
	}
}

func testGeneratedFoldValid(t *testing.T) {
	t.Helper()
	t.Parallel()
	events := _dafny.SeqOf(generatedRecorded("b", "d1"), generatedWired("b", "d2"))
	res := ReachabilityImpl.Companion_Default___.FoldLedger(events)
	if !res.Is_FoldOk() {
		t.Fatalf("valid fold result = %v", res)
	}
}

func testGeneratedClosureAbsent(t *testing.T) {
	t.Helper()
	t.Parallel()
	res := generatedClosure(false, "run-1", nil, nil)
	if !res.Is_ClosureErrResult() || !res.Dtor_err().Is_ExpectedAbsent() {
		t.Fatalf("unverified closure result = %v", res)
	}
}

func testGeneratedClosureDuplicateExpected(t *testing.T) {
	t.Helper()
	t.Parallel()
	expected := []any{
		generatedExpectedEntry("b", "d2"),
		generatedExpectedEntry("b", "d3"),
	}
	res := generatedClosure(true, "run-1", nil, expected)
	if !res.Is_ClosureErrResult() || !res.Dtor_err().Is_DuplicateExpected() {
		t.Fatalf("duplicate expected result = %v", res)
	}
}

func testGeneratedClosureRunMismatch(t *testing.T) {
	t.Helper()
	t.Parallel()
	rows := []any{generatedObserved("run-2", "a", true, "d2")}
	expected := []any{generatedExpectedEntry("a", "d2")}
	res := generatedClosure(true, "run-3", rows, expected)
	if !res.Is_ClosureErrResult() || !res.Dtor_err().Is_RunMismatch() {
		t.Fatalf("run mismatch result = %v", res)
	}
}

func testGeneratedClosureUnexpectedKey(t *testing.T) {
	t.Helper()
	t.Parallel()
	rows := []any{generatedObserved("run-1", "b", true, "d2")}
	expected := []any{generatedExpectedEntry("a", "d2")}
	res := generatedClosure(true, "run-1", rows, expected)
	if !res.Is_ClosureErrResult() || !res.Dtor_err().Is_UnexpectedKey() {
		t.Fatalf("unexpected key result = %v", res)
	}
}

func testGeneratedClosureDuplicateRow(t *testing.T) {
	t.Helper()
	t.Parallel()
	rows := []any{
		generatedObserved("run-1", "a", true, "d2"),
		generatedObserved("run-1", "a", false, ""),
	}
	expected := []any{generatedExpectedEntry("a", "d2")}
	res := generatedClosure(true, "run-1", rows, expected)
	if !res.Is_ClosureErrResult() || !res.Dtor_err().Is_DuplicateRow() {
		t.Fatalf("duplicate row result = %v", res)
	}
}

func testGeneratedClosureValid(t *testing.T) {
	t.Helper()
	t.Parallel()
	rows := []any{generatedObserved("run-1", "a", true, "d2")}
	expected := []any{generatedExpectedEntry("a", "d2")}
	res := generatedClosure(true, "run-1", rows, expected)
	if !res.Is_ClosureOk() {
		t.Fatalf("valid closure result = %v", res)
	}
}
