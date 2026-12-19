package l0

import (
	"slices"
	"testing"

	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
	"github.com/dostark/exaix-go/internal/verified/decision/DecisionImpl"
	"github.com/dostark/exaix-go/internal/verified/decision/DecisionModel"
	"github.com/dostark/exaix-go/internal/verified/lifecycle/LifecycleImpl"
	"github.com/dostark/exaix-go/internal/verified/lifecycle/LifecycleModel"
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

func generatedPlanScope(digest string, criteria []string, valid bool) DecisionModel.DecisionScope {
	values := make([]any, 0, len(criteria))
	for _, criterion := range criteria {
		values = append(values, generatedText(criterion))
	}
	return DecisionModel.Companion_DecisionScope_.Create_DecisionScope_(
		true,
		DecisionModel.Companion_PlanScope_.Create_PlanScope_(
			generatedText(digest), _dafny.SetOf(values...), _dafny.SetOf(), valid,
		),
		DecisionModel.ActionScope{},
		DecisionModel.IntegrationScope{},
	)
}

func generatedActionScope(action, resource, operation, digest string) DecisionModel.DecisionScope {
	return DecisionModel.Companion_DecisionScope_.Create_DecisionScope_(
		true,
		DecisionModel.PlanScope{},
		DecisionModel.Companion_ActionScope_.Create_ActionScope_(
			generatedText(action), generatedText(resource), generatedText(operation), generatedText(digest),
		),
		DecisionModel.IntegrationScope{},
	)
}

func generatedIntegrationScope(repo, target, base, tree string) DecisionModel.DecisionScope {
	return DecisionModel.Companion_DecisionScope_.Create_DecisionScope_(
		true,
		DecisionModel.PlanScope{},
		DecisionModel.ActionScope{},
		DecisionModel.Companion_IntegrationScope_.Create_IntegrationScope_(
			generatedText(repo), generatedText(target), generatedText(base), generatedText(tree),
		),
	)
}

type generatedConsumeCall struct {
	alreadyConsumed bool
	decisionID      string
	decisionRun     string
	expectedRun     string
	decisionGate    DecisionModel.Gate
	expectedGate    DecisionModel.Gate
	decisionScope   DecisionModel.DecisionScope
	expectedScope   DecisionModel.DecisionScope
}

func generatedConsume(call generatedConsumeCall) DecisionModel.ConsumeResult {
	return DecisionImpl.Companion_Default___.Consume(
		call.alreadyConsumed, generatedText(call.decisionID), generatedText(call.decisionRun),
		generatedText(call.expectedRun), call.decisionGate, call.expectedGate,
		call.decisionScope, call.expectedScope,
	)
}

func generatedPlanCall() generatedConsumeCall {
	gate := DecisionModel.Companion_Gate_.Create_GatePlan_()
	scope := generatedPlanScope("plan-1", []string{"c1"}, true)
	return generatedConsumeCall{
		decisionID: "dec-1", decisionRun: "run-1", expectedRun: "run-1",
		decisionGate: gate, expectedGate: gate, decisionScope: scope, expectedScope: scope,
	}
}

func TestGeneratedDecisionRefusals(t *testing.T) {
	t.Parallel()
	t.Run("plan allows matching sets", testGeneratedDecisionPlanAllowed)
	t.Run("plan refuses mismatched scope", testGeneratedDecisionPlanRefusals)
	t.Run("plan refuses invalid holdouts or absent scope", testGeneratedDecisionPlanPresence)
	t.Run("action refuses mismatch", testGeneratedDecisionActionRefusal)
	t.Run("integration refuses mismatch", testGeneratedDecisionIntegrationRefusal)
	t.Run("run gate and ID refusals", testGeneratedDecisionRunAndGateRefusals)
	t.Run("replay refusal", testGeneratedDecisionReplayRefusal)
}

func testGeneratedDecisionPlanAllowed(t *testing.T) {
	t.Helper()
	t.Parallel()
	call := generatedPlanCall()
	gate := call.decisionGate
	call.decisionScope = generatedPlanScope("plan-1", []string{"c1", "c2"}, true)
	call.expectedScope = generatedPlanScope("plan-1", []string{"c2", "c1"}, true)
	call.decisionGate, call.expectedGate = gate, gate
	res := generatedConsume(call)
	if !res.Is_ConsumeAllowed() {
		t.Fatalf("matching plan scope result = %v", res)
	}
}

func testGeneratedDecisionPlanRefusals(t *testing.T) {
	t.Helper()
	t.Parallel()
	base := generatedPlanCall()
	base.decisionScope = generatedPlanScope("plan-1", []string{"c1", "c2"}, true)
	base.expectedScope = base.decisionScope
	cases := []struct {
		name     string
		decision DecisionModel.DecisionScope
		expected DecisionModel.DecisionScope
	}{
		{"digest", generatedPlanScope("plan-2", []string{"c1", "c2"}, true), base.expectedScope},
		{"criteria", generatedPlanScope("plan-1", []string{"c1"}, true), base.expectedScope},
	}
	for _, tc := range cases {
		call := base
		call.decisionScope, call.expectedScope = tc.decision, tc.expected
		res := generatedConsume(call)
		if !res.Is_ScopeMismatch() {
			t.Errorf("%s mismatch result = %v", tc.name, res)
		}
	}
}

func testGeneratedDecisionPlanPresence(t *testing.T) {
	t.Helper()
	t.Parallel()
	valid := generatedPlanScope("plan-1", []string{"c1"}, true)
	invalid := generatedPlanScope("plan-1", []string{"c1"}, false)
	absent := DecisionModel.Companion_DecisionScope_.Create_DecisionScope_(
		false,
		DecisionModel.Companion_PlanScope_.Create_PlanScope_(
			generatedText("plan-1"), _dafny.SetOf(), _dafny.SetOf(), true,
		),
		DecisionModel.ActionScope{},
		DecisionModel.IntegrationScope{},
	)
	for name, pair := range map[string][2]DecisionModel.DecisionScope{
		"invalid holdouts": {invalid, valid},
		"absent decision":  {absent, valid},
		"absent expected":  {valid, absent},
	} {
		call := generatedPlanCall()
		call.decisionScope, call.expectedScope = pair[0], pair[1]
		res := generatedConsume(call)
		if !res.Is_ScopeMismatch() {
			t.Errorf("%s result = %v", name, res)
		}
	}
}

func testGeneratedDecisionActionRefusal(t *testing.T) {
	t.Helper()
	t.Parallel()
	call := generatedPlanCall()
	call.decisionGate = DecisionModel.Companion_Gate_.Create_GateAction_()
	call.expectedGate = call.decisionGate
	call.decisionScope = generatedActionScope("write", "res-1", "op-1", "d1")
	call.expectedScope = generatedActionScope("write", "res-2", "op-1", "d1")
	res := generatedConsume(call)
	if !res.Is_ScopeMismatch() {
		t.Fatalf("action mismatch result = %v", res)
	}
}

func testGeneratedDecisionIntegrationRefusal(t *testing.T) {
	t.Helper()
	t.Parallel()
	call := generatedPlanCall()
	call.decisionGate = DecisionModel.Companion_Gate_.Create_GateIntegration_()
	call.expectedGate = call.decisionGate
	call.decisionScope = generatedIntegrationScope("repo-1", "refs/heads/main", "base-1", "tree-1")
	call.expectedScope = generatedIntegrationScope("repo-1", "refs/heads/other", "base-1", "tree-1")
	res := generatedConsume(call)
	if !res.Is_ScopeMismatch() {
		t.Fatalf("integration mismatch result = %v", res)
	}
}

func testGeneratedDecisionRunAndGateRefusals(t *testing.T) {
	t.Helper()
	t.Parallel()
	call := generatedPlanCall()
	actionGate := DecisionModel.Companion_Gate_.Create_GateAction_()
	cases := []struct {
		name         string
		decisionID   string
		decisionRun  string
		expectedRun  string
		expectedGate DecisionModel.Gate
	}{
		{"empty decision ID", "", "run-1", "run-1", call.expectedGate},
		{"empty expected run", "dec-1", "run-1", "", call.expectedGate},
		{"run mismatch", "dec-1", "run-1", "run-2", call.expectedGate},
		{"gate mismatch", "dec-1", "run-1", "run-1", actionGate},
	}
	for _, tc := range cases {
		current := call
		current.decisionID, current.decisionRun, current.expectedRun = tc.decisionID, tc.decisionRun, tc.expectedRun
		current.expectedGate = tc.expectedGate
		res := generatedConsume(current)
		if !res.Is_ScopeMismatch() {
			t.Errorf("%s result = %v", tc.name, res)
		}
	}
}

func testGeneratedDecisionReplayRefusal(t *testing.T) {
	t.Helper()
	t.Parallel()
	call := generatedPlanCall()
	call.alreadyConsumed = true
	res := generatedConsume(call)
	if !res.Is_AlreadyConsumed() {
		t.Fatalf("replay result = %v", res)
	}
}

func generatedGrantScope(revision, digest string) DecisionModel.GrantScope {
	return DecisionModel.Companion_GrantScope_.Create_GrantScope_(
		generatedText("op"), generatedText("t"), generatedText("r"),
		generatedText(revision), generatedText(digest),
	)
}

func generatedGrantFold(events []any, expired bool) DecisionModel.GrantFoldResult {
	return DecisionImpl.Companion_Default___.FoldGrant(_dafny.SeqOf(events...), expired)
}

func generatedGrantEventValue(state DecisionModel.GrantState) DecisionModel.GrantEvent {
	return DecisionModel.Companion_GrantEvent_.Create_GrantStateValue_(state)
}

func generatedGrantCheck(
	state DecisionModel.GrantState, grantScope, expectedScope DecisionModel.GrantScope,
) DecisionModel.GrantCheckResult {
	return DecisionImpl.Companion_Default___.CheckGrant(state, grantScope, expectedScope)
}

func TestGeneratedGrantRefusals(t *testing.T) {
	t.Parallel()
	t.Run("fold allows approved state", testGeneratedGrantFoldAllowed)
	t.Run("fold refuses illegal and unknown events", testGeneratedGrantFoldIllegal)
	t.Run("fold refuses unset state", testGeneratedGrantFoldUnset)
	t.Run("fold applies expiry", testGeneratedGrantFoldExpiry)
	t.Run("check grant state results", testGeneratedGrantCheckStates)
	t.Run("check grant scope results", testGeneratedGrantCheckScope)
	t.Run("transition predicate", testGeneratedGrantTransitionPredicate)
}

func testGeneratedGrantFoldAllowed(t *testing.T) {
	t.Helper()
	t.Parallel()
	approved := DecisionModel.Companion_GrantState_.Create_GrantApproved_()
	res := generatedGrantFold([]any{generatedGrantEventValue(approved)}, false)
	if !res.Is_GrantFoldOk() || !res.Dtor_state().Is_GrantApproved() {
		t.Fatalf("approved fold result = %v", res)
	}
}

func testGeneratedGrantFoldIllegal(t *testing.T) {
	t.Helper()
	t.Parallel()
	approved := DecisionModel.Companion_GrantState_.Create_GrantApproved_()
	consumed := DecisionModel.Companion_GrantState_.Create_GrantConsumed_()
	events := []any{
		generatedGrantEventValue(approved),
		generatedGrantEventValue(consumed),
		generatedGrantEventValue(approved),
	}
	res := generatedGrantFold(events, false)
	if !res.Is_GrantIllegalMove() || res.Dtor_index().Int() != 2 ||
		!res.Dtor_fromState().Is_GrantConsumed() {
		t.Fatalf("illegal move result = %v", res)
	}
	unknownEvent := DecisionModel.Companion_GrantEvent_.Create_GrantUnknown_()
	unknown := generatedGrantFold([]any{unknownEvent}, false)
	if !unknown.Is_GrantIllegalMove() || unknown.Dtor_index().Int() != 0 ||
		!unknown.Dtor_fromState().Is_GrantPending() {
		t.Fatalf("unknown event result = %v", unknown)
	}
}

func testGeneratedGrantFoldUnset(t *testing.T) {
	t.Helper()
	t.Parallel()
	unset := DecisionModel.Companion_GrantEvent_.Create_GrantUnset_()
	res := generatedGrantFold([]any{unset}, false)
	if !res.Is_GrantMissingState() || res.Dtor_index().Int() != 0 {
		t.Fatalf("unset state result = %v", res)
	}
}

func testGeneratedGrantFoldExpiry(t *testing.T) {
	t.Helper()
	t.Parallel()
	res := generatedGrantFold(nil, true)
	if !res.Is_GrantFoldOk() || !res.Dtor_state().Is_GrantExpired() {
		t.Fatalf("empty expired result = %v", res)
	}
	approved := DecisionModel.Companion_GrantState_.Create_GrantApproved_()
	res = generatedGrantFold([]any{generatedGrantEventValue(approved)}, true)
	if !res.Is_GrantFoldOk() || !res.Dtor_state().Is_GrantExpired() {
		t.Fatalf("approved expired result = %v", res)
	}
	consumed := DecisionModel.Companion_GrantState_.Create_GrantConsumed_()
	res = generatedGrantFold([]any{
		generatedGrantEventValue(approved), generatedGrantEventValue(consumed),
	}, true)
	if !res.Is_GrantFoldOk() || !res.Dtor_state().Is_GrantConsumed() {
		t.Fatalf("consumed expiry result = %v", res)
	}
}

func testGeneratedGrantCheckStates(t *testing.T) {
	t.Helper()
	t.Parallel()
	scope := generatedGrantScope("rev", "d")
	other := generatedGrantScope("rev2", "d")
	cases := []struct {
		name    string
		check   func(DecisionModel.GrantCheckResult) bool
		pending DecisionModel.GrantState
	}{
		{
			"pending", func(res DecisionModel.GrantCheckResult) bool { return res.Is_CheckNotApproved() },
			DecisionModel.Companion_GrantState_.Create_GrantPending_(),
		},
		{
			"consumed", func(res DecisionModel.GrantCheckResult) bool { return res.Is_CheckConsumed() },
			DecisionModel.Companion_GrantState_.Create_GrantConsumed_(),
		},
		{
			"revoked", func(res DecisionModel.GrantCheckResult) bool { return res.Is_CheckRevoked() },
			DecisionModel.Companion_GrantState_.Create_GrantRevoked_(),
		},
		{
			"expired", func(res DecisionModel.GrantCheckResult) bool { return res.Is_CheckExpired() },
			DecisionModel.Companion_GrantState_.Create_GrantExpired_(),
		},
	}
	for _, tc := range cases {
		res := generatedGrantCheck(tc.pending, scope, other)
		if !tc.check(res) {
			t.Errorf("%s result = %v", tc.name, res)
		}
	}
}

func testGeneratedGrantCheckScope(t *testing.T) {
	t.Helper()
	t.Parallel()
	approved := DecisionModel.Companion_GrantState_.Create_GrantApproved_()
	scope := generatedGrantScope("rev", "d")
	if res := generatedGrantCheck(approved, scope, scope); !res.Is_CheckUsable() {
		t.Fatalf("usable result = %v", res)
	}
	for _, mismatched := range []DecisionModel.GrantScope{
		generatedGrantScope("rev2", "d"),
		generatedGrantScope("rev", "d2"),
	} {
		if res := generatedGrantCheck(approved, scope, mismatched); !res.Is_CheckScopeMismatch() {
			t.Fatalf("scope mismatch result = %v", res)
		}
	}
}

func testGeneratedGrantTransitionPredicate(t *testing.T) {
	t.Helper()
	t.Parallel()
	pending := DecisionModel.Companion_GrantState_.Create_GrantPending_()
	approved := DecisionModel.Companion_GrantState_.Create_GrantApproved_()
	consumed := DecisionModel.Companion_GrantState_.Create_GrantConsumed_()
	if !DecisionModel.Companion_Default___.IsLegalGrantMove(pending, approved) {
		t.Fatal("pending to approved refused")
	}
	if DecisionModel.Companion_Default___.IsLegalGrantMove(pending, consumed) {
		t.Fatal("pending to consumed accepted")
	}
}

func generatedLifecycleState(state leaf.RunState) LifecycleModel.RunState {
	switch state {
	case leaf.RunStateQueued:
		return LifecycleModel.Companion_RunState_.Create_Queued_()
	case leaf.RunStatePlanning:
		return LifecycleModel.Companion_RunState_.Create_Planning_()
	case leaf.RunStateAwaitingPlanApproval:
		return LifecycleModel.Companion_RunState_.Create_AwaitingPlanApproval_()
	case leaf.RunStateExecuting:
		return LifecycleModel.Companion_RunState_.Create_Executing_()
	case leaf.RunStateVerifying:
		return LifecycleModel.Companion_RunState_.Create_Verifying_()
	case leaf.RunStateAwaitingIntegrationApproval:
		return LifecycleModel.Companion_RunState_.Create_AwaitingIntegrationApproval_()
	case leaf.RunStateIntegrating:
		return LifecycleModel.Companion_RunState_.Create_Integrating_()
	case leaf.RunStateIntegrated:
		return LifecycleModel.Companion_RunState_.Create_Integrated_()
	case leaf.RunStateParked:
		return LifecycleModel.Companion_RunState_.Create_Parked_()
	case leaf.RunStateEscalated:
		return LifecycleModel.Companion_RunState_.Create_Escalated_()
	case leaf.RunStateFailed:
		return LifecycleModel.Companion_RunState_.Create_Failed_()
	case leaf.RunStateCancelled:
		return LifecycleModel.Companion_RunState_.Create_Cancelled_()
	case leaf.RunStateCompleted:
		return LifecycleModel.Companion_RunState_.Create_Completed_()
	}
	return LifecycleModel.RunState{}
}

func generatedLifecycleStateChanged(runID string, optState LifecycleModel.OptState) LifecycleModel.Event {
	return LifecycleModel.Companion_Event_.Create_StateChanged_(generatedText(runID), optState)
}

func generatedLifecyclePresent(runID string, state leaf.RunState) LifecycleModel.Event {
	return generatedLifecycleStateChanged(runID,
		LifecycleModel.Companion_OptState_.Create_Present_(generatedLifecycleState(state)))
}

func generatedLifecycleAbsent(runID string) LifecycleModel.Event {
	return generatedLifecycleStateChanged(runID, LifecycleModel.Companion_OptState_.Create_Absent_())
}

func generatedLifecycleFold(events []LifecycleModel.Event) LifecycleModel.FoldResult {
	values := make([]any, len(events))
	for i, event := range events {
		values[i] = event
	}
	return LifecycleImpl.Companion_Default___.FoldRun(generatedText("run-1"), _dafny.SeqOf(values...))
}

func TestGeneratedLifecycleTraces(t *testing.T) {
	t.Parallel()
	t.Run("allowed trace reaches integrated", testGeneratedLifecycleAllowedTrace)
	t.Run("unrelated and other-run events ignored", testGeneratedLifecycleIgnoredEvents)
	t.Run("target absent state rejected", testGeneratedLifecycleAbsentState)
	t.Run("absent state after legal prefix rejected", testGeneratedLifecycleAbsentAfterPrefix)
	t.Run("illegal move rejected", testGeneratedLifecycleIllegalMove)
	t.Run("terminal states absorbed", testGeneratedLifecycleTerminalAbsorption)
	t.Run("repeat fold matches", testGeneratedLifecycleRepeatFold)
	t.Run("fold run matches all legal moves", testGeneratedLifecycleLegalMoveFold)
	t.Run("check transition matches schema table", testGeneratedLifecycleTransitionTable)
}

func testGeneratedLifecycleAllowedTrace(t *testing.T) {
	t.Helper()
	t.Parallel()
	events := make([]LifecycleModel.Event, 0, 7)
	for _, state := range []leaf.RunState{
		leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
		leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating,
		leaf.RunStateIntegrated,
	} {
		events = append(events, generatedLifecyclePresent("run-1", state))
	}
	res := generatedLifecycleFold(events)
	if !res.Is_FoldOk() || !res.Dtor_state().Is_Integrated() {
		t.Fatalf("allowed trace result = %v", res)
	}
}

func testGeneratedLifecycleIgnoredEvents(t *testing.T) {
	t.Helper()
	t.Parallel()
	res := generatedLifecycleFold([]LifecycleModel.Event{
		LifecycleModel.Companion_Event_.Create_Unrelated_(),
		generatedLifecyclePresent("run-2", leaf.RunStatePlanning),
		generatedLifecycleAbsent("run-2"),
	})
	if !res.Is_FoldOk() || !res.Dtor_state().Is_Queued() {
		t.Fatalf("ignored events result = %v", res)
	}
}

func testGeneratedLifecycleAbsentState(t *testing.T) {
	t.Helper()
	t.Parallel()
	res := generatedLifecycleFold([]LifecycleModel.Event{generatedLifecycleAbsent("run-1")})
	if !res.Is_FoldInvalidState() || res.Dtor_runId().VerbatimString(false) != "run-1" {
		t.Fatalf("absent state result = %v", res)
	}
}

func testGeneratedLifecycleAbsentAfterPrefix(t *testing.T) {
	t.Helper()
	t.Parallel()
	res := generatedLifecycleFold([]LifecycleModel.Event{
		generatedLifecyclePresent("run-1", leaf.RunStatePlanning),
		generatedLifecyclePresent("run-1", leaf.RunStateAwaitingPlanApproval),
		generatedLifecycleAbsent("run-1"),
	})
	if !res.Is_FoldInvalidState() || res.Dtor_runId().VerbatimString(false) != "run-1" {
		t.Fatalf("absent after legal prefix result = %v", res)
	}
}

func testGeneratedLifecycleIllegalMove(t *testing.T) {
	t.Helper()
	t.Parallel()
	res := generatedLifecycleFold([]LifecycleModel.Event{
		generatedLifecyclePresent("run-1", leaf.RunStatePlanning),
		generatedLifecyclePresent("run-1", leaf.RunStateExecuting),
	})
	if !res.Is_FoldIllegalMove() || !res.Dtor_from().Is_Planning() || !res.Dtor_to().Is_Executing() {
		t.Fatalf("illegal move result = %v", res)
	}
}

func testGeneratedLifecycleTerminalAbsorption(t *testing.T) {
	t.Helper()
	t.Parallel()
	paths := map[leaf.RunState][]leaf.RunState{
		leaf.RunStateIntegrated: {
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
			leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating,
			leaf.RunStateIntegrated,
		},
		leaf.RunStateEscalated: {leaf.RunStatePlanning, leaf.RunStateParked, leaf.RunStateEscalated},
		leaf.RunStateFailed:    {leaf.RunStatePlanning, leaf.RunStateFailed},
		leaf.RunStateCancelled: {leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateCancelled},
		leaf.RunStateCompleted: {leaf.RunStatePlanning, leaf.RunStateCompleted},
	}
	for terminal, path := range paths {
		events := make([]LifecycleModel.Event, 0, len(path)+1)
		for _, state := range path {
			events = append(events, generatedLifecyclePresent("run-1", state))
		}
		events = append(events, generatedLifecyclePresent("run-1", leaf.RunStateExecuting))
		res := generatedLifecycleFold(events)
		if !res.Is_FoldIllegalMove() || !res.Dtor_from().Equals(generatedLifecycleState(terminal)) ||
			!res.Dtor_to().Is_Executing() {
			t.Fatalf("%s absorption result = %v", terminal, res)
		}
	}
}

func testGeneratedLifecycleRepeatFold(t *testing.T) {
	t.Helper()
	t.Parallel()
	events := []LifecycleModel.Event{
		generatedLifecyclePresent("run-1", leaf.RunStatePlanning),
		generatedLifecyclePresent("run-1", leaf.RunStateCompleted),
	}
	first := generatedLifecycleFold(events)
	second := generatedLifecycleFold(events)
	if !first.Is_FoldOk() || !first.Dtor_state().Is_Completed() || !first.Equals(second) {
		t.Fatalf("repeat fold = %v and %v", first, second)
	}
}

func testGeneratedLifecycleLegalMoveFold(t *testing.T) {
	t.Helper()
	t.Parallel()
	for _, move := range schemas.RunStateTransitions() {
		path, ok := legalPathTo(move.From)
		if !ok {
			t.Fatalf("%s is not reachable from queued", move.From)
		}
		events := make([]LifecycleModel.Event, 0, len(path)+1)
		for _, state := range append(path, move.To) {
			events = append(events, generatedLifecyclePresent("run-1", state))
		}
		res := generatedLifecycleFold(events)
		if !res.Is_FoldOk() || !res.Dtor_state().Equals(generatedLifecycleState(move.To)) {
			t.Fatalf("%s -> %s fold result = %v", move.From, move.To, res)
		}
	}
}

func testGeneratedLifecycleTransitionTable(t *testing.T) {
	t.Helper()
	t.Parallel()
	legalCount := 0
	for _, from := range leaf.RunStates() {
		for _, to := range leaf.RunStates() {
			result := LifecycleImpl.Companion_Default___.CheckTransition(
				generatedLifecycleState(from), generatedLifecycleState(to),
			)
			legal := slices.Contains(schemas.RunStateTransitions(), schemas.RunTransition{From: from, To: to})
			if result.Is_TransitionLegal() != legal {
				t.Fatalf("%s -> %s legal = %v, want %v", from, to, result.Is_TransitionLegal(), legal)
			}
			if legal {
				legalCount++
				continue
			}
			if !result.Is_TransitionIllegal() || !result.Dtor_from().Equals(generatedLifecycleState(from)) ||
				!result.Dtor_to().Equals(generatedLifecycleState(to)) {
				t.Fatalf("illegal transition result for %s -> %s = %v", from, to, result)
			}
		}
	}
	if legalCount != len(schemas.RunStateTransitions()) {
		t.Fatalf("legal transition count = %d, want %d", legalCount, len(schemas.RunStateTransitions()))
	}
}
