package l0

import (
	"slices"
	"testing"

	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
	"github.com/dostark/exaix-go/internal/verified/confinement/ConfinementImpl"
	"github.com/dostark/exaix-go/internal/verified/confinement/ConfinementModel"
	"github.com/dostark/exaix-go/internal/verified/decision/DecisionImpl"
	"github.com/dostark/exaix-go/internal/verified/decision/DecisionModel"
	"github.com/dostark/exaix-go/internal/verified/dispatch/DispatchImpl"
	"github.com/dostark/exaix-go/internal/verified/dispatch/DispatchModel"
	"github.com/dostark/exaix-go/internal/verified/lifecycle/LifecycleImpl"
	"github.com/dostark/exaix-go/internal/verified/lifecycle/LifecycleModel"
	"github.com/dostark/exaix-go/internal/verified/policy/PolicyImpl"
	"github.com/dostark/exaix-go/internal/verified/policy/PolicyModel"
	"github.com/dostark/exaix-go/internal/verified/reachability/ReachabilityImpl"
	"github.com/dostark/exaix-go/internal/verified/reachability/ReachabilityModel"
	"github.com/dostark/exaix-go/internal/verified/tooloffer/ToolOfferImpl"
	"github.com/dostark/exaix-go/internal/verified/tooloffer/ToolOfferModel"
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

func generatedPolicyAuthority(bindingMatches bool) PolicyModel.Authority {
	return PolicyModel.Companion_Authority_.Create_Authority_(
		bindingMatches, true, true, true, true, true,
	)
}

func generatedPolicyRules(outcomes ...PolicyModel.Outcome) []any {
	rules := make([]any, 0, len(outcomes))
	for _, outcome := range outcomes {
		rules = append(rules, PolicyModel.Companion_Rule_.Create_Rule_(true, false, true, outcome))
	}
	return rules
}

func generatedPolicyApprover(kind PolicyModel.ApproverKind, subject string) PolicyModel.Approver {
	return PolicyModel.Companion_Approver_.Create_Approver_(kind, generatedText(subject))
}

type generatedPolicySpec struct {
	authority      PolicyModel.Authority
	rules          []any
	defaultOutcome PolicyModel.Outcome
	gate           PolicyModel.Gate
	profile        PolicyModel.Profile
	privileged     bool
	optIn          bool
	critic         bool
	approver       PolicyModel.Approver
}

func generatedPolicyDefaultSpec() generatedPolicySpec {
	return generatedPolicySpec{
		authority:      generatedPolicyAuthority(true),
		defaultOutcome: PolicyModel.Companion_Outcome_.Create_DenyRule_(),
		gate:           PolicyModel.Companion_Gate_.Create_ActionGate_(),
		profile:        PolicyModel.Companion_Profile_.Create_Solo_(),
		approver: generatedPolicyApprover(
			PolicyModel.Companion_ApproverKind_.Create_NoApprover_(), "",
		),
	}
}

func generatedPolicySpecWithRules(outcomes ...PolicyModel.Outcome) generatedPolicySpec {
	spec := generatedPolicyDefaultSpec()
	spec.rules = generatedPolicyRules(outcomes...)
	return spec
}

func generatedPolicyInput(spec generatedPolicySpec) PolicyModel.Input {
	return PolicyModel.Companion_Input_.Create_Input_(
		spec.authority,
		PolicyModel.Companion_Policy_.Create_Policy_(_dafny.SeqOf(spec.rules...), spec.defaultOutcome),
		spec.gate,
		spec.profile,
		spec.privileged,
		spec.optIn,
		spec.critic,
		generatedText("user-1"),
		spec.approver,
	)
}

func requireGeneratedPolicyOutcome(t *testing.T, got PolicyModel.EvalOutcome, want string) {
	t.Helper()
	switch want {
	case "approved":
		if !got.Is_Approved() {
			t.Fatalf("result = %v, want Approved", got)
		}
	case "approval_required":
		if !got.Is_ApprovalRequired() {
			t.Fatalf("result = %v, want ApprovalRequired", got)
		}
	case "denied":
		if !got.Is_Denied() {
			t.Fatalf("result = %v, want Denied", got)
		}
	default:
		t.Fatalf("unknown expected outcome %q", want)
	}
}

func TestGeneratedPolicyTraces(t *testing.T) {
	t.Parallel()
	allow := PolicyModel.Companion_Outcome_.Create_AllowRule_()
	ask := PolicyModel.Companion_Outcome_.Create_AskRule_()
	deny := PolicyModel.Companion_Outcome_.Create_DenyRule_()
	actionGate := PolicyModel.Companion_Gate_.Create_ActionGate_()
	planGate := PolicyModel.Companion_Gate_.Create_PlanGate_()
	integrationGate := PolicyModel.Companion_Gate_.Create_IntegrationGate_()
	shared := PolicyModel.Companion_Profile_.Create_Shared_()
	person := func(subject string) PolicyModel.Approver {
		return generatedPolicyApprover(PolicyModel.Companion_ApproverKind_.Create_Person_(), subject)
	}
	allowedSpec := generatedPolicySpecWithRules(allow)
	deniedSpec := generatedPolicySpecWithRules(allow, ask, deny)
	authorityDeniedSpec := generatedPolicySpecWithRules(allow)
	authorityDeniedSpec.authority = generatedPolicyAuthority(false)
	defaultAllowSpec := generatedPolicyDefaultSpec()
	defaultAllowSpec.defaultOutcome = allow
	invalidPatternSpec := generatedPolicyDefaultSpec()
	invalidPatternSpec.rules = []any{
		PolicyModel.Companion_Rule_.Create_Rule_(true, true, false, allow),
	}
	askSpec := generatedPolicySpecWithRules(ask)
	planAutoSpec := generatedPolicySpecWithRules(allow)
	planAutoSpec.gate, planAutoSpec.optIn, planAutoSpec.critic = planGate, true, true
	planHumanSpec := generatedPolicySpecWithRules(allow)
	planHumanSpec.gate, planHumanSpec.critic = planGate, true
	privilegedSpec := generatedPolicySpecWithRules(allow)
	privilegedSpec.gate, privilegedSpec.profile, privilegedSpec.privileged = actionGate, shared, true
	integrationApprovedSpec := generatedPolicySpecWithRules(allow)
	integrationApprovedSpec.gate = integrationGate
	integrationApprovedSpec.approver = person("user-2")
	integrationSelfSpec := generatedPolicySpecWithRules(allow)
	integrationSelfSpec.gate = integrationGate
	integrationSelfSpec.approver = person("user-1")
	unknownGateSpec := generatedPolicySpecWithRules(allow)
	unknownGateSpec.gate = PolicyModel.Companion_Gate_.Create_UnknownGate_()
	unknownProfileSpec := generatedPolicySpecWithRules(allow)
	unknownProfileSpec.profile = PolicyModel.Companion_Profile_.Create_UnknownProfile_()
	cases := []struct {
		name    string
		input   PolicyModel.Input
		outcome string
	}{
		{"allowed", generatedPolicyInput(allowedSpec), "approved"},
		{"rule denied", generatedPolicyInput(deniedSpec), "denied"},
		{"authority denied", generatedPolicyInput(authorityDeniedSpec), "denied"},
		{"default allow no match", generatedPolicyInput(defaultAllowSpec), "denied"},
		{"invalid pattern denied", generatedPolicyInput(invalidPatternSpec), "denied"},
		{"ask requires human", generatedPolicyInput(askSpec), "approval_required"},
		{"plan auto approve", generatedPolicyInput(planAutoSpec), "approved"},
		{"plan requires human", generatedPolicyInput(planHumanSpec), "approval_required"},
		{"privileged shared requires human", generatedPolicyInput(privilegedSpec), "approval_required"},
		{"integration independent human", generatedPolicyInput(integrationApprovedSpec), "approved"},
		{"integration self approval", generatedPolicyInput(integrationSelfSpec), "approval_required"},
		{"unknown gate denied", generatedPolicyInput(unknownGateSpec), "denied"},
		{"unknown profile denied", generatedPolicyInput(unknownProfileSpec), "denied"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := PolicyImpl.Companion_Default___.Decide(tc.input)
			requireGeneratedPolicyOutcome(t, got, tc.outcome)
		})
	}
	t.Run("repeat determinism", func(t *testing.T) {
		t.Parallel()
		input := generatedPolicyInput(askSpec)
		first := PolicyImpl.Companion_Default___.Decide(input)
		second := PolicyImpl.Companion_Default___.Decide(input)
		if !first.Equals(second) || !first.Is_ApprovalRequired() {
			t.Fatalf("repeat results = %v and %v, want equal ApprovalRequired", first, second)
		}
	})
}

type generatedDispatchBudgetSpec struct {
	runSpend, runCap       int64
	repoSpend, repoCap     int64
	dailySpend, dailyCap   int64
	estimate               int64
	runCapSet, repoCapSet  bool
	dailyCapSet            bool
	runSpendInvalid        bool
	estimateInvalid        bool
	runningSlots, maxSlots int64
}

func generatedDispatchAmount(invalid bool, value int64) DispatchModel.Amount {
	if invalid {
		return DispatchModel.Companion_Amount_.Create_Invalid_()
	}
	return DispatchModel.Companion_Amount_.Create_Valid_(_dafny.IntOfInt64(value))
}

func generatedDispatchCap(set bool, value int64) DispatchModel.OptionalCap {
	if !set {
		return DispatchModel.Companion_OptionalCap_.Create_NoCap_()
	}
	return DispatchModel.Companion_OptionalCap_.Create_Cap_(_dafny.IntOfInt64(value))
}

func generatedDispatchBudget(spec generatedDispatchBudgetSpec) DispatchModel.Budget {
	return DispatchModel.Companion_Budget_.Create_Budget_(
		generatedDispatchAmount(spec.runSpendInvalid, spec.runSpend),
		generatedDispatchCap(spec.runCapSet, spec.runCap),
		generatedDispatchAmount(false, spec.repoSpend),
		generatedDispatchCap(spec.repoCapSet, spec.repoCap),
		generatedDispatchAmount(false, spec.dailySpend),
		generatedDispatchCap(spec.dailyCapSet, spec.dailyCap),
		generatedDispatchAmount(spec.estimateInvalid, spec.estimate),
		_dafny.IntOfInt64(spec.runningSlots),
		_dafny.IntOfInt64(spec.maxSlots),
	)
}

func generatedDispatchRun(
	deliverable DispatchModel.Deliverable, parentSet, hasChildClass bool,
) DispatchModel.Run {
	return DispatchModel.Companion_Run_.Create_Run_(
		generatedText("run-1"), generatedText("repo-1"), deliverable, parentSet, hasChildClass,
	)
}

func generatedDispatchRequest(
	run DispatchModel.Run, purpose DispatchModel.Purpose, policy DispatchModel.PolicyEval,
	decision DispatchModel.DecisionRef, grant DispatchModel.GrantRef, budget DispatchModel.Budget,
) DispatchModel.Request {
	return DispatchModel.Companion_Request_.Create_Request_(run, purpose, policy, decision, grant, budget)
}

func requireGeneratedDispatchBudgetScope(
	t *testing.T, got DispatchModel.DispatchStatus, scope string,
) {
	t.Helper()
	if !got.Is_BlockedBudget() {
		t.Fatalf("result = %v, want BlockedBudget(%s)", got, scope)
	}
	scopeValue := got.Dtor_scope()
	matched := (scope == "run" && scopeValue.Is_RunScope()) ||
		(scope == "repo" && scopeValue.Is_RepoScope()) ||
		(scope == "daily" && scopeValue.Is_DailyScope())
	if !matched {
		t.Fatalf("result = %v, want BlockedBudget(%s)", got, scope)
	}
}

func requireGeneratedDispatchOutcome(t *testing.T, got DispatchModel.DispatchStatus, want string) {
	t.Helper()
	switch want {
	case "allowed":
		if !got.Is_Allowed() {
			t.Fatalf("result = %v, want Allowed", got)
		}
	case "queued":
		if !got.Is_Queued() {
			t.Fatalf("result = %v, want Queued", got)
		}
	case "blocked_policy":
		if !got.Is_BlockedPolicy() {
			t.Fatalf("result = %v, want BlockedPolicy", got)
		}
	case "blocked_grant":
		if !got.Is_BlockedGrant() {
			t.Fatalf("result = %v, want BlockedGrant", got)
		}
	case "blocked_budget_run":
		requireGeneratedDispatchBudgetScope(t, got, "run")
	case "blocked_budget_repo":
		requireGeneratedDispatchBudgetScope(t, got, "repo")
	case "blocked_budget_daily":
		requireGeneratedDispatchBudgetScope(t, got, "daily")
	default:
		t.Fatalf("unknown expected outcome %q", want)
	}
}

func TestGeneratedDispatchTraces(t *testing.T) {
	t.Parallel()
	codeChange := DispatchModel.Companion_Deliverable_.Create_CodeChange_()
	otherDeliverable := DispatchModel.Companion_Deliverable_.Create_OtherDeliverable_()
	invalidDeliverable := DispatchModel.Companion_Deliverable_.Create_InvalidDeliverable_()
	approved := DispatchModel.Companion_PolicyEval_.Create_PApproved_()
	denied := DispatchModel.Companion_PolicyEval_.Create_PDenied_()
	approvalRequired := DispatchModel.Companion_PolicyEval_.Create_PApprovalRequired_()
	implementer := DispatchModel.Companion_Purpose_.Create_Implementer_()
	otherWork := DispatchModel.Companion_Purpose_.Create_OtherWork_()
	noDecision := DispatchModel.Companion_DecisionRef_.Create_NoDecision_()
	noGrant := DispatchModel.Companion_GrantRef_.Create_NoGrant_()
	baseRun := generatedDispatchRun(codeChange, false, false)
	childRun := generatedDispatchRun(codeChange, true, false)
	baseSpec := generatedDispatchBudgetSpec{maxSlots: 1}
	baseBudget := generatedDispatchBudget(baseSpec)
	queuedSpec := baseSpec
	queuedSpec.runningSlots = 1
	runOverSpec := baseSpec
	runOverSpec.runCapSet, runOverSpec.runCap, runOverSpec.runSpend, runOverSpec.estimate = true, 10, 9, 2
	repoOverSpec := baseSpec
	repoOverSpec.repoCapSet, repoOverSpec.repoCap, repoOverSpec.repoSpend, repoOverSpec.estimate = true, 10, 5, 6
	dailyOverSpec := baseSpec
	dailyOverSpec.dailyCapSet, dailyOverSpec.dailyCap, dailyOverSpec.dailySpend, dailyOverSpec.estimate = true, 5, 3, 3
	negativeSpendSpec := baseSpec
	negativeSpendSpec.runCapSet, negativeSpendSpec.runCap, negativeSpendSpec.runSpend = true, 100, -1
	invalidEstimateSpec := baseSpec
	invalidEstimateSpec.dailyCapSet, invalidEstimateSpec.dailyCap, invalidEstimateSpec.estimateInvalid = true, 10, true
	allowedRequest := generatedDispatchRequest(
		baseRun, implementer, approved, noDecision, noGrant, baseBudget,
	)
	decisionWrongRun := DispatchModel.Companion_DecisionRef_.Create_Decision_(
		generatedText("run-2"), generatedText("repo-1"), false,
	)
	decisionWrongRepo := DispatchModel.Companion_DecisionRef_.Create_Decision_(
		generatedText("run-1"), generatedText("repo-2"), true,
	)
	grantWrongRun := DispatchModel.Companion_GrantRef_.Create_Grant_(
		generatedText("run-2"), generatedText("repo-1"),
	)
	grantWrongRepo := DispatchModel.Companion_GrantRef_.Create_Grant_(
		generatedText("run-1"), generatedText("repo-2"),
	)
	cases := []struct {
		name    string
		input   DispatchModel.Request
		outcome string
	}{
		{"allowed", allowedRequest, "allowed"},
		{"queued at slot boundary", generatedDispatchRequest(
			baseRun, implementer, approved, noDecision, noGrant, generatedDispatchBudget(queuedSpec),
		), "queued"},
		{"queued when max slots zero", generatedDispatchRequest(
			baseRun, implementer, approved, noDecision, noGrant, generatedDispatchBudget(generatedDispatchBudgetSpec{}),
		), "queued"},
		{"blocked policy denied", generatedDispatchRequest(
			baseRun, implementer, denied, noDecision, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy approval required", generatedDispatchRequest(
			baseRun, implementer, approvalRequired, noDecision, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy work denied", generatedDispatchRequest(
			generatedDispatchRun(otherDeliverable, false, false),
			implementer, approved, noDecision, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy invalid deliverable", generatedDispatchRequest(
			generatedDispatchRun(invalidDeliverable, false, false),
			otherWork, approved, noDecision, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked grant root child", generatedDispatchRequest(
			generatedDispatchRun(codeChange, false, true),
			implementer, approved, noDecision, noGrant, baseBudget,
		), "blocked_grant"},
		{"blocked grant child decision wrong run", generatedDispatchRequest(
			childRun, implementer, approved, decisionWrongRun, noGrant, baseBudget,
		), "blocked_grant"},
		{"blocked grant child decision wrong integration repo", generatedDispatchRequest(
			childRun, implementer, approved, decisionWrongRepo, noGrant, baseBudget,
		), "blocked_grant"},
		{"blocked grant child grant wrong run", generatedDispatchRequest(
			childRun, implementer, approved, noDecision, grantWrongRun, baseBudget,
		), "blocked_grant"},
		{"blocked grant child grant wrong repo", generatedDispatchRequest(
			childRun, implementer, approved, noDecision, grantWrongRepo, baseBudget,
		), "blocked_grant"},
		{"blocked budget run scope", generatedDispatchRequest(
			baseRun, implementer, approved, noDecision, noGrant, generatedDispatchBudget(runOverSpec),
		), "blocked_budget_run"},
		{"blocked budget repo scope", generatedDispatchRequest(
			baseRun, implementer, approved, noDecision, noGrant, generatedDispatchBudget(repoOverSpec),
		), "blocked_budget_repo"},
		{"blocked budget daily scope", generatedDispatchRequest(
			baseRun, implementer, approved, noDecision, noGrant, generatedDispatchBudget(dailyOverSpec),
		), "blocked_budget_daily"},
		{"blocked budget negative spend", generatedDispatchRequest(
			baseRun, implementer, approved, noDecision, noGrant, generatedDispatchBudget(negativeSpendSpec),
		), "blocked_budget_run"},
		{"blocked budget invalid estimate", generatedDispatchRequest(
			baseRun, implementer, approved, noDecision, noGrant, generatedDispatchBudget(invalidEstimateSpec),
		), "blocked_budget_daily"},
		{"blocked policy denied with invalid work deliverable", generatedDispatchRequest(
			generatedDispatchRun(invalidDeliverable, false, false),
			otherWork, denied, noDecision, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy denied with implementer on other deliverable", generatedDispatchRequest(
			generatedDispatchRun(otherDeliverable, false, false),
			implementer, denied, noDecision, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy denied with root child class", generatedDispatchRequest(
			generatedDispatchRun(codeChange, false, true),
			implementer, denied, noDecision, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy denied with child decision wrong run", generatedDispatchRequest(
			childRun, implementer, denied, decisionWrongRun, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy denied with child grant wrong run", generatedDispatchRequest(
			childRun, implementer, denied, noDecision, grantWrongRun, baseBudget,
		), "blocked_policy"},
		{"blocked policy denied with over-cap budget", generatedDispatchRequest(
			baseRun, implementer, denied, noDecision, noGrant, generatedDispatchBudget(runOverSpec),
		), "blocked_policy"},
		{"blocked policy denied with full queue", generatedDispatchRequest(
			baseRun, implementer, denied, noDecision, noGrant, generatedDispatchBudget(queuedSpec),
		), "blocked_policy"},
		{"blocked policy approval required with invalid work deliverable", generatedDispatchRequest(
			generatedDispatchRun(invalidDeliverable, false, false),
			otherWork, approvalRequired, noDecision, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy approval required with implementer on other deliverable", generatedDispatchRequest(
			generatedDispatchRun(otherDeliverable, false, false),
			implementer, approvalRequired, noDecision, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy approval required with root child class", generatedDispatchRequest(
			generatedDispatchRun(codeChange, false, true),
			implementer, approvalRequired, noDecision, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy approval required with child decision wrong run", generatedDispatchRequest(
			childRun, implementer, approvalRequired, decisionWrongRun, noGrant, baseBudget,
		), "blocked_policy"},
		{"blocked policy approval required with child grant wrong run", generatedDispatchRequest(
			childRun, implementer, approvalRequired, noDecision, grantWrongRun, baseBudget,
		), "blocked_policy"},
		{"blocked policy approval required with over-cap budget", generatedDispatchRequest(
			baseRun, implementer, approvalRequired, noDecision, noGrant, generatedDispatchBudget(runOverSpec),
		), "blocked_policy"},
		{"blocked policy approval required with full queue", generatedDispatchRequest(
			baseRun, implementer, approvalRequired, noDecision, noGrant, generatedDispatchBudget(queuedSpec),
		), "blocked_policy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := DispatchImpl.Companion_Default___.Evaluate(tc.input)
			requireGeneratedDispatchOutcome(t, got, tc.outcome)
		})
	}
	t.Run("repeat determinism", func(t *testing.T) {
		t.Parallel()
		first := DispatchImpl.Companion_Default___.Evaluate(allowedRequest)
		second := DispatchImpl.Companion_Default___.Evaluate(allowedRequest)
		if !first.Equals(second) || !first.Is_Allowed() {
			t.Fatalf("repeat results = %v and %v, want equal Allowed", first, second)
		}
	})
}

func generatedStringSet(values []string) _dafny.Set {
	converted := make([]any, 0, len(values))
	for _, value := range values {
		converted = append(converted, generatedText(value))
	}
	return _dafny.SetOf(converted...)
}

func generatedOptStringSet(values []string) ToolOfferModel.OptStringSet {
	if values == nil {
		return ToolOfferModel.Companion_OptStringSet_.Create_NoSet_()
	}
	return ToolOfferModel.Companion_OptStringSet_.Create_SomeSet_(generatedStringSet(values))
}

func generatedPortal(alias string, agents, operations []string) ToolOfferModel.Portal {
	return ToolOfferModel.Companion_Portal_.Create_Portal_(
		generatedText(alias),
		generatedOptStringSet(agents),
		generatedOptStringSet(operations),
	)
}

func generatedOffer(
	catalog, access, skillTools, ported []string,
) ToolOfferModel.Offer {
	return ToolOfferImpl.Companion_Default___.ResolveOffer(
		generatedStringSet(catalog),
		generatedStringSet(access),
		generatedStringSet(skillTools),
		generatedStringSet(ported),
	)
}

func generatedOfferValues(t *testing.T, set _dafny.Set) []string {
	t.Helper()
	values := make([]string, 0, int(set.Cardinality().Uint32()))
	for iter := _dafny.Iterate(set.Elements()); ; {
		value, ok := iter()
		if !ok {
			break
		}
		text, ok := value.(_dafny.Sequence)
		if !ok {
			t.Fatalf("set member %v is not a Dafny string", value)
		}
		values = append(values, text.VerbatimString(false))
	}
	slices.Sort(values)
	return values
}

func generatedPortalAllowed(portals []ToolOfferModel.Portal, alias, role, op string) bool {
	items := make([]any, 0, len(portals))
	for _, portal := range portals {
		items = append(items, portal)
	}
	return ToolOfferImpl.Companion_Default___.CheckPortalOperation(
		_dafny.SeqOf(items...), generatedText(alias), generatedText(role), generatedText(op),
	)
}

func generatedToolOfferCatalog() []string {
	return []string{"read_file", "list_directory", "git_info", "search_memory"}
}

func TestGeneratedToolOfferTraces(t *testing.T) {
	t.Parallel()
	t.Run("narrowing leaves nonempty unported set", testGeneratedToolOfferNarrowing)
	t.Run("skill-only narrowing", testGeneratedToolOfferSkillNarrowing)
	t.Run("default portal wildcard and default operations", testGeneratedToolOfferDefaultPortal)
	t.Run("unknown portal refusal", testGeneratedToolOfferUnknownPortal)
	t.Run("foreign role refusal", testGeneratedToolOfferForeignRole)
	t.Run("empty restrictions deny", testGeneratedToolOfferEmptyRestrictions)
	t.Run("duplicate alias last match", testGeneratedToolOfferDuplicateAlias)
	t.Run("repeat determinism", testGeneratedToolOfferRepeatDeterminism)
}

func testGeneratedToolOfferNarrowing(t *testing.T) {
	t.Helper()
	t.Parallel()
	catalog := generatedToolOfferCatalog()
	offer := generatedOffer(
		catalog,
		[]string{"read_file", "list_directory", "git_info"},
		nil,
		[]string{"read_file", "list_directory"},
	)
	offered := generatedOfferValues(t, offer.Dtor_offered())
	unported := generatedOfferValues(t, offer.Dtor_unported())
	if !slices.Equal(offered, []string{"list_directory", "read_file"}) {
		t.Fatalf("offered = %v, want [list_directory read_file]", offered)
	}
	if !slices.Equal(unported, []string{"git_info"}) {
		t.Fatalf("unported = %v, want [git_info]", unported)
	}
}

func testGeneratedToolOfferSkillNarrowing(t *testing.T) {
	t.Helper()
	t.Parallel()
	catalog := generatedToolOfferCatalog()
	offer := generatedOffer(
		catalog,
		catalog,
		[]string{"read_file", "git_info"},
		[]string{"git_info"},
	)
	offered := generatedOfferValues(t, offer.Dtor_offered())
	unported := generatedOfferValues(t, offer.Dtor_unported())
	if !slices.Equal(offered, []string{"git_info"}) {
		t.Fatalf("offered = %v, want [git_info]", offered)
	}
	if !slices.Equal(unported, []string{"read_file"}) {
		t.Fatalf("unported = %v, want [read_file]", unported)
	}
}

func testGeneratedToolOfferDefaultPortal(t *testing.T) {
	t.Helper()
	t.Parallel()
	portals := []ToolOfferModel.Portal{generatedPortal("docs", nil, nil)}
	for _, op := range []string{"read", "write", "git"} {
		if !generatedPortalAllowed(portals, "docs", "anyone", op) {
			t.Fatalf("default portal denied role anyone op %q", op)
		}
	}
}

func testGeneratedToolOfferUnknownPortal(t *testing.T) {
	t.Helper()
	t.Parallel()
	portals := []ToolOfferModel.Portal{generatedPortal("docs", nil, nil)}
	if generatedPortalAllowed(portals, "other", "anyone", "read") {
		t.Fatal("unknown portal allowed")
	}
	if generatedPortalAllowed(nil, "docs", "anyone", "read") {
		t.Fatal("empty portal sequence allowed")
	}
	other := []ToolOfferModel.Portal{generatedPortal("other", nil, nil)}
	if !generatedPortalAllowed(other, "other", "anyone", "read") {
		t.Fatal("renamed portal denied")
	}
}

func testGeneratedToolOfferForeignRole(t *testing.T) {
	t.Helper()
	t.Parallel()
	portals := []ToolOfferModel.Portal{
		generatedPortal("docs", []string{"reviewer"}, []string{"read"}),
	}
	if generatedPortalAllowed(portals, "docs", "implementer", "read") {
		t.Fatal("foreign role allowed")
	}
	if !generatedPortalAllowed(portals, "docs", "reviewer", "read") {
		t.Fatal("listed role denied")
	}
}

func testGeneratedToolOfferEmptyRestrictions(t *testing.T) {
	t.Helper()
	t.Parallel()
	emptyAgents := []ToolOfferModel.Portal{generatedPortal("docs", []string{}, nil)}
	if generatedPortalAllowed(emptyAgents, "docs", "reviewer", "read") {
		t.Fatal("empty agents allowed")
	}
	emptyOperations := []ToolOfferModel.Portal{generatedPortal("docs", nil, []string{})}
	for _, op := range []string{"read", "write", "git"} {
		if generatedPortalAllowed(emptyOperations, "docs", "reviewer", op) {
			t.Fatalf("empty operations allowed op %q", op)
		}
	}
	emptyBoth := []ToolOfferModel.Portal{generatedPortal("docs", []string{}, []string{})}
	if generatedPortalAllowed(emptyBoth, "docs", "reviewer", "read") {
		t.Fatal("empty agents and operations allowed")
	}
}

func testGeneratedToolOfferDuplicateAlias(t *testing.T) {
	t.Helper()
	t.Parallel()
	portals := []ToolOfferModel.Portal{
		generatedPortal("docs", nil, []string{"read", "write"}),
		generatedPortal("docs", []string{"reviewer"}, []string{"read"}),
	}
	if !generatedPortalAllowed(portals, "docs", "reviewer", "read") {
		t.Fatal("last matching portal read denied")
	}
	if generatedPortalAllowed(portals, "docs", "reviewer", "write") {
		t.Fatal("shadowed write allowed")
	}
	if generatedPortalAllowed(portals, "docs", "implementer", "read") {
		t.Fatal("shadowed role allowed")
	}
	reversed := []ToolOfferModel.Portal{
		generatedPortal("docs", []string{"reviewer"}, []string{"write"}),
		generatedPortal("docs", nil, nil),
	}
	if !generatedPortalAllowed(reversed, "docs", "implementer", "read") {
		t.Fatal("later default portal did not allow read")
	}
}

func testGeneratedToolOfferRepeatDeterminism(t *testing.T) {
	t.Helper()
	t.Parallel()
	catalog := generatedToolOfferCatalog()
	first := generatedOffer(
		catalog,
		[]string{"read_file", "list_directory", "git_info"},
		nil,
		[]string{"read_file"},
	)
	second := generatedOffer(
		catalog,
		[]string{"read_file", "list_directory", "git_info"},
		nil,
		[]string{"read_file"},
	)
	if !first.Equals(second) {
		t.Fatalf("repeat offers differ: %v and %v", first, second)
	}
	portals := []ToolOfferModel.Portal{generatedPortal("docs", nil, nil)}
	firstAllowed := generatedPortalAllowed(portals, "docs", "anyone", "read")
	secondAllowed := generatedPortalAllowed(portals, "docs", "anyone", "read")
	if firstAllowed != secondAllowed || !firstAllowed {
		t.Fatalf("repeat portal results = %v and %v, want true", firstAllowed, secondAllowed)
	}
}

func generatedConfinementInput(
	absolute bool,
	alias ConfinementModel.OptAlias,
	segments ...ConfinementModel.Segment,
) ConfinementModel.Input {
	items := make([]any, 0, len(segments))
	for _, segment := range segments {
		items = append(items, segment)
	}
	return ConfinementModel.Companion_Input_.Create_Input_(
		absolute, alias, _dafny.SeqOf(items...),
	)
}

func generatedConfinementNamed(text string) ConfinementModel.Segment {
	return ConfinementModel.Companion_Segment_.Create_Name_(generatedText(text))
}

func generatedConfinementNoAlias() ConfinementModel.OptAlias {
	return ConfinementModel.Companion_OptAlias_.Create_NoAlias_()
}

func generatedConfinementSomeAlias(alias string) ConfinementModel.OptAlias {
	return ConfinementModel.Companion_OptAlias_.Create_SomeAlias_(generatedText(alias))
}

const generatedConfinementAlias = "docs"

func generatedConfinementCall(
	input ConfinementModel.Input,
) ConfinementModel.ConfineResult {
	return ConfinementImpl.Companion_Default___.ConfinePath(
		input, generatedText(generatedConfinementAlias),
	)
}

func generatedConfinementPath(t *testing.T, result ConfinementModel.ConfineResult) []string {
	t.Helper()
	path := result.Dtor_path()
	values := make([]string, 0, int(path.Cardinality()))
	for iter := _dafny.Iterate(path.Elements()); ; {
		value, ok := iter()
		if !ok {
			break
		}
		text, ok := value.(_dafny.Sequence)
		if !ok {
			t.Fatalf("confinement path entry %v is not a Dafny string", value)
		}
		values = append(values, text.VerbatimString(false))
	}
	return values
}

func requireGeneratedConfinementRelative(
	t *testing.T, result ConfinementModel.ConfineResult, want []string,
) {
	t.Helper()
	if !result.Is_Relative() || result.Is_Denied() {
		t.Fatalf("confinement result = %v, want Relative(%v)", result, want)
	}
	got := generatedConfinementPath(t, result)
	if !slices.Equal(got, want) {
		t.Fatalf("confinement path = %v, want %v", got, want)
	}
}

func requireGeneratedConfinementDenied(t *testing.T, result ConfinementModel.ConfineResult) {
	t.Helper()
	if !result.Is_Denied() || result.Is_Relative() {
		t.Fatalf("confinement result = %v, want Denied", result)
	}
}

func TestGeneratedConfinementTraces(t *testing.T) {
	t.Parallel()
	t.Run("relative path drops dot segments", testGeneratedConfinementDotNormalization)
	t.Run("trailing slash preserves empty entry", testGeneratedConfinementTrailingSlash)
	t.Run("leading empty segment denied", testGeneratedConfinementLeadingEmpty)
	t.Run("unsafe name segment denied", testGeneratedConfinementUnsafeName)
	t.Run("dotdot traversal denied", testGeneratedConfinementDotDot)
	t.Run("absolute input denied", testGeneratedConfinementAbsolute)
	t.Run("foreign alias denied", testGeneratedConfinementForeignAlias)
	t.Run("repeat determinism", testGeneratedConfinementRepeatDeterminism)
}

func testGeneratedConfinementDotNormalization(t *testing.T) {
	t.Helper()
	t.Parallel()
	input := generatedConfinementInput(
		false,
		generatedConfinementNoAlias(),
		generatedConfinementNamed("src"),
		ConfinementModel.Companion_Segment_.Create_Dot_(),
		generatedConfinementNamed("main.go"),
	)
	requireGeneratedConfinementRelative(
		t,
		generatedConfinementCall(input),
		[]string{"src", "main.go"},
	)
}

func testGeneratedConfinementTrailingSlash(t *testing.T) {
	t.Helper()
	t.Parallel()
	input := generatedConfinementInput(
		false,
		generatedConfinementNoAlias(),
		generatedConfinementNamed("a"),
		ConfinementModel.Companion_Segment_.Create_Empty_(),
	)
	result := generatedConfinementCall(input)
	requireGeneratedConfinementRelative(t, result, []string{"a", ""})
}

func testGeneratedConfinementLeadingEmpty(t *testing.T) {
	t.Helper()
	t.Parallel()
	input := generatedConfinementInput(
		false,
		generatedConfinementNoAlias(),
		ConfinementModel.Companion_Segment_.Create_Empty_(),
		generatedConfinementNamed("a"),
	)
	requireGeneratedConfinementDenied(t, generatedConfinementCall(input))
}

func testGeneratedConfinementUnsafeName(t *testing.T) {
	t.Helper()
	t.Parallel()
	for _, text := range []string{"..", ""} {
		input := generatedConfinementInput(
			false,
			generatedConfinementNoAlias(),
			generatedConfinementNamed(text),
		)
		requireGeneratedConfinementDenied(t, generatedConfinementCall(input))
	}
}

func testGeneratedConfinementDotDot(t *testing.T) {
	t.Helper()
	t.Parallel()
	input := generatedConfinementInput(
		false,
		generatedConfinementNoAlias(),
		ConfinementModel.Companion_Segment_.Create_DotDot_(),
		generatedConfinementNamed("secret"),
	)
	requireGeneratedConfinementDenied(t, generatedConfinementCall(input))
}

func testGeneratedConfinementAbsolute(t *testing.T) {
	t.Helper()
	t.Parallel()
	input := generatedConfinementInput(
		true,
		generatedConfinementNoAlias(),
		generatedConfinementNamed("etc"),
		generatedConfinementNamed("passwd"),
	)
	requireGeneratedConfinementDenied(t, generatedConfinementCall(input))
}

func testGeneratedConfinementForeignAlias(t *testing.T) {
	t.Helper()
	t.Parallel()
	input := generatedConfinementInput(
		false,
		generatedConfinementSomeAlias("other"),
		generatedConfinementNamed("src"),
	)
	requireGeneratedConfinementDenied(t, generatedConfinementCall(input))
}

func testGeneratedConfinementRepeatDeterminism(t *testing.T) {
	t.Helper()
	t.Parallel()
	input := generatedConfinementInput(
		false,
		generatedConfinementNoAlias(),
		generatedConfinementNamed("src"),
		ConfinementModel.Companion_Segment_.Create_Dot_(),
		generatedConfinementNamed("main.go"),
	)
	first := generatedConfinementCall(input)
	second := generatedConfinementCall(input)
	requireGeneratedConfinementRelative(t, first, []string{"src", "main.go"})
	requireGeneratedConfinementRelative(t, second, []string{"src", "main.go"})
	if !first.Equals(second) {
		t.Fatalf("repeat confinement results differ: %v and %v", first, second)
	}
	deniedInput := generatedConfinementInput(
		false,
		generatedConfinementNoAlias(),
		ConfinementModel.Companion_Segment_.Create_DotDot_(),
	)
	firstDenied := generatedConfinementCall(deniedInput)
	secondDenied := generatedConfinementCall(deniedInput)
	requireGeneratedConfinementDenied(t, firstDenied)
	requireGeneratedConfinementDenied(t, secondDenied)
	if !firstDenied.Equals(secondDenied) {
		t.Fatalf("repeat confinement denials differ: %v and %v", firstDenied, secondDenied)
	}
}
