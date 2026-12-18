package l0

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Independent behavior cases for the decision consumption half of internal/core/l0/decision.go.

func TestDecisionIndependentBehavior(t *testing.T) {
	t.Parallel()
	t.Run("replay refusal", testDecisionReplayRefusal)
	t.Run("scope mismatch per gate", testDecisionScopeMismatchPerGate)
	t.Run("digest-set order and duplicate independence", testDecisionDigestSetIndependence)
	t.Run("missing decision", testDecisionMissingDecision)
	t.Run("non-approved outcome", testDecisionNonApprovedOutcome)
	t.Run("any outcome through consumeDecision", testDecisionAnyOutcome)
}

func testDecisionReplayRefusal(t *testing.T) {
	t.Helper()
	t.Parallel()
	decision, expected := planDecision()
	event, err := ConsumeDecision(decision, testDigest, expected, nil)
	if err != nil {
		t.Fatalf("first consumption: %v", err)
	}
	if _, err := ConsumeDecision(decision, testDigest, expected, []schemas.FactoryEvent{event}); !errors.Is(
		err, ErrDecisionAlreadyConsumed,
	) {
		t.Fatalf("second consumption: %v, want ErrDecisionAlreadyConsumed", err)
	}
}

func testDecisionScopeMismatchPerGate(t *testing.T) {
	t.Helper()
	t.Parallel()
	plan, planExpected := planDecision()
	planExpected.Plan = &schemas.PlanScope{
		PlanDigest: testOtherDigest, CriteriaDigests: planExpected.Plan.CriteriaDigests,
	}
	action, actionExpected := actionDecision()
	changedAction := *actionExpected.Action
	changedAction.Action = "integrate"
	actionExpected.Action = &changedAction
	integration, integrationExpected := integrationDecision()
	changedIntegration := *integrationExpected.Integration
	changedIntegration.CandidateTree = "tree-2"
	integrationExpected.Integration = &changedIntegration
	cases := []struct {
		name     string
		decision schemas.Decision
		expected ExpectedDecisionScope
	}{
		{"plan", plan, planExpected},
		{"action", action, actionExpected},
		{"integration", integration, integrationExpected},
	}
	for _, tc := range cases {
		if _, err := ConsumeDecision(tc.decision, testDigest, tc.expected, nil); !errors.Is(
			err, ErrDecisionScopeMismatch,
		) {
			t.Errorf("%s: %v, want ErrDecisionScopeMismatch", tc.name, err)
		}
	}
}

func testDecisionDigestSetIndependence(t *testing.T) {
	t.Helper()
	t.Parallel()
	decision, expected := planDecision()
	decision.Scope.Plan.Value.CriteriaDigests = []leaf.Digest{testDigest, testOtherDigest, testDigest}
	decision.Scope.Plan.Value.HoldoutDigests = []leaf.Digest{testDigest, testOtherDigest}
	expected.Plan.CriteriaDigests = []leaf.Digest{testOtherDigest, testDigest}
	expected.Plan.HoldoutDigests = []leaf.Digest{testOtherDigest, testDigest}
	if _, err := ConsumeDecision(decision, testDigest, expected, nil); err != nil {
		t.Fatalf("reordered and duplicated digests: %v", err)
	}
}

func testDecisionMissingDecision(t *testing.T) {
	t.Helper()
	t.Parallel()
	_, expected := planDecision()
	event, err := ConsumeDecision(schemas.Decision{}, testDigest, expected, nil)
	if !errors.Is(err, ErrMissingDecision) || event != (schemas.FactoryEvent{}) {
		t.Fatalf("missing decision gave %+v, %v", event, err)
	}
}

func testDecisionNonApprovedOutcome(t *testing.T) {
	t.Helper()
	t.Parallel()
	decision, expected := planDecision()
	decision.Outcome = leaf.DecisionOutcomeRejected
	if _, err := ConsumeDecision(decision, testDigest, expected, nil); !errors.Is(err, ErrDecisionNotApproved) {
		t.Fatalf("rejected outcome: %v, want ErrDecisionNotApproved", err)
	}
}

func testDecisionAnyOutcome(t *testing.T) {
	t.Helper()
	t.Parallel()
	for _, outcome := range []leaf.DecisionOutcome{
		leaf.DecisionOutcomeRejected, leaf.DecisionOutcomeAmendmentRequested,
	} {
		decision, expected := planDecision()
		decision.Outcome = outcome
		event, err := consumeDecision(decision, testDigest, expected, nil)
		if err != nil {
			t.Fatalf("outcome %q: %v", outcome, err)
		}
		if event.Type != schemas.FactoryEventDecisionConsumed || event.RecordID != testDecisionID.String() ||
			event.ContentDigest != testDigest {
			t.Fatalf("outcome %q: event %+v", outcome, event)
		}
	}
}

func TestDecisionRefusesInvalidUTF8(t *testing.T) {
	t.Parallel()
	build := func(decisionRef, expectedRef string) (schemas.Decision, ExpectedDecisionScope) {
		decision, expected := integrationDecision()
		decisionScope := *expected.Integration
		decisionScope.TargetRef = decisionRef
		decision.Scope.Integration = schemas.Set(decisionScope)
		expectedScope := decisionScope
		expectedScope.TargetRef = expectedRef
		expected.Integration = &expectedScope
		return decision, expected
	}
	cases := []struct {
		name        string
		decisionRef string
		expectedRef string
	}{
		{"equal invalid bytes", "refs/heads/\xff", "refs/heads/\xff"},
		{"differing invalid bytes", "refs/heads/\xff", "refs/heads/\xfe"},
	}
	for _, tc := range cases {
		decision, expected := build(tc.decisionRef, tc.expectedRef)
		_, err := ConsumeDecision(decision, testDigest, expected, nil)
		if !errors.Is(err, ErrInvalidFactoryEventInput) {
			t.Errorf("%s: %v, want invalid input", tc.name, err)
		}
	}
	expectedCases := []struct {
		name   string
		build  func() (schemas.Decision, ExpectedDecisionScope)
		mutate func(*ExpectedDecisionScope)
	}{
		{"expected run ID", planDecision, func(e *ExpectedDecisionScope) {
			e.RunID = leaf.RunID("run-\xff")
		}},
		{"expected plan digest", planDecision, func(e *ExpectedDecisionScope) {
			e.Plan.PlanDigest = leaf.Digest("\xff")
		}},
		{"expected action resource", actionDecision, func(e *ExpectedDecisionScope) {
			e.Action.ResourceID = "res-\xff"
		}},
		{"expected integration target", integrationDecision, func(e *ExpectedDecisionScope) {
			e.Integration.TargetRef = "refs/heads/\xff"
		}},
	}
	for _, tc := range expectedCases {
		decision, expected := tc.build()
		tc.mutate(&expected)
		_, err := ConsumeDecision(decision, testDigest, expected, nil)
		if !errors.Is(err, ErrInvalidFactoryEventInput) {
			t.Errorf("%s: %v, want invalid input", tc.name, err)
		}
	}
}

func allScopeDecision(
	decisionGate, expectedGate leaf.DecisionGate,
) (schemas.Decision, ExpectedDecisionScope) {
	planScope := schemas.PlanScope{
		PlanDigest: testDigest, CriteriaDigests: []leaf.Digest{testDigest},
		HoldoutDigests: []leaf.Digest{testOtherDigest},
	}
	actionScope := schemas.ActionScope{
		Action: "git_write", ResourceID: "res-1", OperationID: "op-1", ArgumentsDigest: testDigest,
	}
	integrationScope := schemas.IntegrationScope{
		RepositoryID: "repo-1", TargetRef: "refs/heads/main", BaseRevision: "base-1", CandidateTree: "tree-1",
	}
	decision := schemas.Decision{
		DecisionID: testDecisionID, RunID: testRunID, Gate: decisionGate,
		Scope: schemas.DecisionScope{
			Plan:        schemas.Set(planScope),
			Action:      schemas.Set(actionScope),
			Integration: schemas.Set(integrationScope),
		},
		Outcome: leaf.DecisionOutcomeApproved, Approver: testApprover(), DecidedAt: "2026-01-01T00:00:00Z",
	}
	expected := ExpectedDecisionScope{
		RunID: testRunID, Gate: expectedGate,
		Plan: &planScope, Action: &actionScope, Integration: &integrationScope,
	}
	return decision, expected
}

func TestDecisionRefusalOrder(t *testing.T) {
	t.Parallel()
	t.Run("non-approved decision with invalid digest", testDecisionNotApprovedFirst)
	t.Run("missing ID with invalid digest", testDecisionMissingIDFirst)
	t.Run("consumed and out-of-scope decision", testDecisionScopeBeforeConsumed)
	t.Run("unrelated prior event invalid UTF-8", testDecisionUnrelatedPriorEvent)
	t.Run("out-of-set gate cases", testDecisionOutOfSetGates)
}

func testDecisionNotApprovedFirst(t *testing.T) {
	t.Helper()
	t.Parallel()
	decision, expected := planDecision()
	decision.Outcome = leaf.DecisionOutcomeRejected
	if _, err := ConsumeDecision(decision, "not-a-digest", expected, nil); !errors.Is(
		err, ErrDecisionNotApproved,
	) {
		t.Fatalf("got %v, want ErrDecisionNotApproved", err)
	}
}

func testDecisionMissingIDFirst(t *testing.T) {
	t.Helper()
	t.Parallel()
	decision, expected := planDecision()
	decision.DecisionID = ""
	if _, err := ConsumeDecision(decision, "not-a-digest", expected, nil); !errors.Is(
		err, ErrMissingDecision,
	) {
		t.Fatalf("got %v, want ErrMissingDecision", err)
	}
}

func testDecisionScopeBeforeConsumed(t *testing.T) {
	t.Helper()
	t.Parallel()
	decision, expected := planDecision()
	expected.Plan = &schemas.PlanScope{
		PlanDigest: testOtherDigest, CriteriaDigests: expected.Plan.CriteriaDigests,
	}
	prior := []schemas.FactoryEvent{{
		Version: 1, Type: schemas.FactoryEventDecisionConsumed,
		RecordID: string(decision.DecisionID), ContentDigest: testDigest,
	}}
	if _, err := ConsumeDecision(decision, testDigest, expected, prior); !errors.Is(
		err, ErrDecisionScopeMismatch,
	) {
		t.Fatalf("got %v, want ErrDecisionScopeMismatch", err)
	}
}

func testDecisionUnrelatedPriorEvent(t *testing.T) {
	t.Helper()
	t.Parallel()
	decision, expected := planDecision()
	prior := []schemas.FactoryEvent{{
		Version: 1, Type: schemas.FactoryEventDecisionConsumed,
		RecordID: "dec-\xff", ContentDigest: testDigest,
	}}
	event, err := ConsumeDecision(decision, testDigest, expected, prior)
	if err != nil || event.Type != schemas.FactoryEventDecisionConsumed {
		t.Fatalf("unrelated prior event = %+v, %v", event, err)
	}
}

func testDecisionOutOfSetGates(t *testing.T) {
	t.Helper()
	t.Parallel()
	bogus := leaf.DecisionGate("bogus")
	cases := []struct {
		name         string
		decisionGate leaf.DecisionGate
		expectedGate leaf.DecisionGate
	}{
		{"both bogus", bogus, bogus},
		{"decision bogus", bogus, leaf.DecisionGatePlan},
		{"expected bogus", leaf.DecisionGatePlan, bogus},
	}
	for _, tc := range cases {
		decision, expected := allScopeDecision(tc.decisionGate, tc.expectedGate)
		if _, err := ConsumeDecision(decision, testDigest, expected, nil); !errors.Is(
			err, ErrDecisionScopeMismatch,
		) {
			t.Errorf("%s: %v, want ErrDecisionScopeMismatch", tc.name, err)
		}
	}
}

func TestDecisionScopeBindsEveryField(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		typ    reflect.Type
		build  func() (schemas.Decision, ExpectedDecisionScope)
		target func(*schemas.Decision) reflect.Value
	}{
		{
			name:  "PlanScope",
			typ:   reflect.TypeFor[schemas.PlanScope](),
			build: planDecision,
			target: func(decision *schemas.Decision) reflect.Value {
				return reflect.ValueOf(&decision.Scope.Plan.Value).Elem()
			},
		},
		{
			name:  "ActionScope",
			typ:   reflect.TypeFor[schemas.ActionScope](),
			build: actionDecision,
			target: func(decision *schemas.Decision) reflect.Value {
				return reflect.ValueOf(&decision.Scope.Action.Value).Elem()
			},
		},
		{
			name:  "IntegrationScope",
			typ:   reflect.TypeFor[schemas.IntegrationScope](),
			build: integrationDecision,
			target: func(decision *schemas.Decision) reflect.Value {
				return reflect.ValueOf(&decision.Scope.Integration.Value).Elem()
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertScopeBindsEveryField(t, tc.typ, tc.build, tc.target)
		})
	}
}

func assertScopeBindsEveryField(
	t *testing.T,
	scopeType reflect.Type,
	build func() (schemas.Decision, ExpectedDecisionScope),
	target func(*schemas.Decision) reflect.Value,
) {
	t.Helper()
	for field := range scopeType.Fields() {
		decision, expected := build()
		mutateScopeField(t, scopeType, field, target(&decision).FieldByIndex(field.Index))
		event, err := ConsumeDecision(decision, testDigest, expected, nil)
		if !errors.Is(err, ErrDecisionScopeMismatch) || event != (schemas.FactoryEvent{}) {
			t.Errorf("%s.%s: got %+v, %v, want ErrDecisionScopeMismatch", scopeType.Name(), field.Name, event, err)
		}
	}
}

func mutateScopeField(t *testing.T, scopeType reflect.Type, field reflect.StructField, value reflect.Value) {
	t.Helper()
	digestType := reflect.TypeFor[leaf.Digest]()
	digestSliceType := reflect.TypeFor[[]leaf.Digest]()
	switch {
	case field.Type == digestType:
		value.SetString(string(differingDigest(leaf.Digest(value.String()), nil)))
	case field.Type == digestSliceType:
		existing, ok := reflect.TypeAssert[[]leaf.Digest](value)
		if !ok {
			t.Fatalf("%s.%s is not a digest slice", scopeType.Name(), field.Name)
		}
		changed := append(slices.Clone(existing), differingDigest("", existing))
		value.Set(reflect.ValueOf(changed))
	case field.Type.Kind() == reflect.String:
		value.SetString(value.String() + "-changed")
	default:
		t.Fatalf("%s.%s has unsupported kind %s", scopeType.Name(), field.Name, field.Type.Kind())
	}
}

func differingDigest(current leaf.Digest, existing []leaf.Digest) leaf.Digest {
	for _, candidate := range []leaf.Digest{testDigest, testOtherDigest, testEscalationDigest, testDecisionFileDigest} {
		if candidate == current || slices.Contains(existing, candidate) {
			continue
		}
		return candidate
	}
	return leaf.Digest("0000000000000000000000000000000000000000000000000000000000000000")
}

func grantEventNoState(grantID leaf.GrantID) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventGrantStateChanged,
		RecordID: string(grantID), ContentDigest: testDigest,
	}
}

func grantStates() []leaf.ApprovalGrantState {
	return []leaf.ApprovalGrantState{
		leaf.ApprovalGrantPending, leaf.ApprovalGrantApproved, leaf.ApprovalGrantConsumed,
		leaf.ApprovalGrantRevoked, leaf.ApprovalGrantExpired,
	}
}

func grantEventsTo(state leaf.ApprovalGrantState) []schemas.FactoryEvent {
	switch state {
	case leaf.ApprovalGrantPending:
		return nil
	case leaf.ApprovalGrantApproved:
		return []schemas.FactoryEvent{grantEvent(testGrantID, leaf.ApprovalGrantApproved)}
	case leaf.ApprovalGrantConsumed:
		return []schemas.FactoryEvent{
			grantEvent(testGrantID, leaf.ApprovalGrantApproved),
			grantEvent(testGrantID, leaf.ApprovalGrantConsumed),
		}
	default:
		return []schemas.FactoryEvent{grantEvent(testGrantID, state)}
	}
}

func expectedGrantMoves() map[[2]leaf.ApprovalGrantState]bool {
	return map[[2]leaf.ApprovalGrantState]bool{
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantApproved}:  true,
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantRevoked}:   true,
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantExpired}:   true,
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantConsumed}: true,
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantRevoked}:  true,
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantExpired}:  true,
	}
}

func TestApprovalGrantIndependentBehavior(t *testing.T) {
	t.Parallel()
	t.Run("every transition table move", testApprovalGrantTransitionMoves)
	t.Run("expiry boundary", testApprovalGrantExpiryBoundary)
	t.Run("terminal states", testApprovalGrantTerminalStates)
	t.Run("out-of-scope use", testApprovalGrantOutOfScopeUse)
	t.Run("second consumption", testApprovalGrantSecondConsumption)
}

func testApprovalGrantTransitionMoves(t *testing.T) {
	t.Helper()
	t.Parallel()
	grant, _ := testGrant()
	now := grantNow(t, -time.Hour)
	legal := expectedGrantMoves()
	for _, from := range grantStates() {
		for _, to := range grantStates() {
			events := append(grantEventsTo(from), grantEvent(testGrantID, to))
			got, err := FoldApprovalGrant(grant, events, now)
			if legal[[2]leaf.ApprovalGrantState{from, to}] {
				if err != nil || got != to {
					t.Errorf("%s -> %s: got %q %v, want %q", from, to, got, err, to)
				}
				continue
			}
			if !errors.Is(err, ErrIllegalGrantTransition) {
				t.Errorf("%s -> %s: got %q %v, want ErrIllegalGrantTransition", from, to, got, err)
			}
		}
	}
}

func testApprovalGrantExpiryBoundary(t *testing.T) {
	t.Helper()
	t.Parallel()
	grant, _ := testGrant()
	approved := []schemas.FactoryEvent{grantEvent(testGrantID, leaf.ApprovalGrantApproved)}
	got, err := FoldApprovalGrant(grant, approved, grantNow(t, 0))
	if err != nil || got != leaf.ApprovalGrantExpired {
		t.Errorf("at expiry: got %q %v, want expired", got, err)
	}
	got, err = FoldApprovalGrant(grant, approved, grantNow(t, -time.Nanosecond))
	if err != nil || got != leaf.ApprovalGrantApproved {
		t.Errorf("just before expiry: got %q %v, want approved", got, err)
	}
	got, err = FoldApprovalGrant(grant, nil, grantNow(t, 0))
	if err != nil || got != leaf.ApprovalGrantExpired {
		t.Errorf("pending at expiry: got %q %v, want expired", got, err)
	}
}

func testApprovalGrantTerminalStates(t *testing.T) {
	t.Helper()
	t.Parallel()
	grant, expected := testGrant()
	now := grantNow(t, -time.Hour)
	cases := []struct {
		state leaf.ApprovalGrantState
		want  error
	}{
		{leaf.ApprovalGrantConsumed, ErrGrantConsumed},
		{leaf.ApprovalGrantRevoked, ErrGrantRevoked},
		{leaf.ApprovalGrantExpired, ErrGrantExpired},
	}
	for _, tc := range cases {
		events := grantEventsTo(tc.state)
		got, err := FoldApprovalGrant(grant, events, now)
		if err != nil || got != tc.state {
			t.Errorf("fold %s: got %q %v", tc.state, got, err)
		}
		if _, err := ConsumeApprovalGrant(grant, expected, events, now); !errors.Is(err, tc.want) {
			t.Errorf("consume %s: got %v, want %v", tc.state, err, tc.want)
		}
	}
}

func testApprovalGrantOutOfScopeUse(t *testing.T) {
	t.Helper()
	t.Parallel()
	grant, expected := testGrant()
	approved := []schemas.FactoryEvent{grantEvent(testGrantID, leaf.ApprovalGrantApproved)}
	now := grantNow(t, -time.Hour)
	changes := map[string]func(*ExpectedGrantScope){
		"operation": func(scope *ExpectedGrantScope) { scope.OperationID = "op-2" },
		"tenant":    func(scope *ExpectedGrantScope) { scope.TenantID = "tenant-2" },
		"resource":  func(scope *ExpectedGrantScope) { scope.ResourceID = "res-2" },
		"policy":    func(scope *ExpectedGrantScope) { scope.PolicyRevision = "rev-2" },
		"digest":    func(scope *ExpectedGrantScope) { scope.ContentDigest = testOtherDigest },
	}
	for name, change := range changes {
		scope := expected
		change(&scope)
		if _, err := ConsumeApprovalGrant(grant, scope, approved, now); !errors.Is(err, ErrGrantScopeMismatch) {
			t.Errorf("%s: got %v, want ErrGrantScopeMismatch", name, err)
		}
	}
}

func testApprovalGrantSecondConsumption(t *testing.T) {
	t.Helper()
	t.Parallel()
	grant, expected := testGrant()
	now := grantNow(t, -time.Hour)
	approved := []schemas.FactoryEvent{grantEvent(testGrantID, leaf.ApprovalGrantApproved)}
	consumed, err := ConsumeApprovalGrant(grant, expected, approved, now)
	if err != nil {
		t.Fatalf("first consumption: %v", err)
	}
	if _, err := ConsumeApprovalGrant(
		grant, expected, append(slices.Clone(approved), consumed), now,
	); !errors.Is(err, ErrGrantConsumed) {
		t.Fatalf("second consumption: %v, want ErrGrantConsumed", err)
	}
}

func TestApprovalGrantRefusesInvalidUTF8(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		grantRev    string
		expectedRev string
	}{
		{"equal invalid bytes", "rev-\xff", "rev-\xff"},
		{"differing invalid bytes", "rev-\xff", "rev-\xfe"},
		{"only grant invalid bytes", "rev-\xff", "rev-1"},
		{"only expected invalid bytes", "rev-1", "rev-\xff"},
	}
	approved := []schemas.FactoryEvent{grantEvent(testGrantID, leaf.ApprovalGrantApproved)}
	for _, tc := range cases {
		grant, expected := testGrant()
		grant.PolicyRevision = tc.grantRev
		expected.PolicyRevision = tc.expectedRev
		_, err := ConsumeApprovalGrant(grant, expected, approved, grantNow(t, -time.Hour))
		if !errors.Is(err, ErrInvalidFactoryEventInput) {
			t.Errorf("%s: %v, want invalid input", tc.name, err)
		}
	}
	grant, expected := testGrant()
	expected.ContentDigest = leaf.Digest("\xff")
	_, err := ConsumeApprovalGrant(grant, expected, approved, grantNow(t, -time.Hour))
	if !errors.Is(err, ErrInvalidFactoryEventInput) {
		t.Errorf("expected content digest: %v, want invalid input", err)
	}
}

func TestApprovalGrantTransitionTableMatchesSchema(t *testing.T) {
	t.Parallel()
	transitions := schemas.ApprovalGrantStateTransitions()
	grant, _ := testGrant()
	now := grantNow(t, -time.Hour)
	schemaMoves := schemaGrantMoves(transitions)
	for _, from := range grantStates() {
		for _, to := range grantStates() {
			assertGrantStatePair(t, grant, now, schemaMoves, from, to)
		}
	}
	for _, transition := range transitions {
		assertGrantSchemaTransition(t, grant, now, transition)
	}
}

func schemaGrantMoves(transitions []schemas.ApprovalGrantTransition) map[[2]leaf.ApprovalGrantState]bool {
	moves := make(map[[2]leaf.ApprovalGrantState]bool, len(transitions))
	for _, transition := range transitions {
		moves[[2]leaf.ApprovalGrantState{transition.From, transition.To}] = true
	}
	return moves
}

func assertGrantStatePair(
	t *testing.T, grant schemas.ApprovalGrant, now time.Time,
	moves map[[2]leaf.ApprovalGrantState]bool, from, to leaf.ApprovalGrantState,
) {
	t.Helper()
	events := append(grantEventsTo(from), grantEvent(testGrantID, to))
	got, err := FoldApprovalGrant(grant, events, now)
	if moves[[2]leaf.ApprovalGrantState{from, to}] {
		if err != nil || got != to {
			t.Errorf("%s -> %s: got %q %v, want %q", from, to, got, err, to)
		}
		return
	}
	if !errors.Is(err, ErrIllegalGrantTransition) {
		t.Errorf("%s -> %s: got %q %v, want ErrIllegalGrantTransition", from, to, got, err)
	}
}

func assertGrantSchemaTransition(
	t *testing.T, grant schemas.ApprovalGrant, now time.Time, transition schemas.ApprovalGrantTransition,
) {
	t.Helper()
	if !slices.Contains(grantStates(), transition.From) ||
		!slices.Contains(grantStates(), transition.To) {
		t.Errorf("schema transition contains an unknown state: %+v", transition)
		return
	}
	events := append(grantEventsTo(transition.From), grantEvent(testGrantID, transition.To))
	got, err := FoldApprovalGrant(grant, events, now)
	if err != nil || got != transition.To {
		t.Errorf("schema transition %s -> %s rejected: got %q %v", transition.From, transition.To, got, err)
	}
}

func TestApprovalGrantRefusalOrder(t *testing.T) {
	t.Parallel()
	t.Run("no state after illegal move", testGrantMissingAfterIllegal)
	t.Run("no state before illegal move", testGrantMissingBeforeIllegal)
	t.Run("other grant ignored", testGrantOtherEventIgnored)
	t.Run("invalid expected field with revoked grant", testGrantInvalidExpectedBeforeState)
	t.Run("bogus state cases", testGrantBogusState)
}

func testGrantMissingAfterIllegal(t *testing.T) {
	t.Helper()
	t.Parallel()
	grant, _ := testGrant()
	events := []schemas.FactoryEvent{
		grantEvent(testGrantID, leaf.ApprovalGrantConsumed),
		grantEventNoState(testGrantID),
	}
	if _, err := FoldApprovalGrant(grant, events, grantNow(t, -time.Hour)); !errors.Is(
		err, ErrIllegalGrantTransition,
	) {
		t.Fatalf("got %v, want ErrIllegalGrantTransition", err)
	}
}

func testGrantMissingBeforeIllegal(t *testing.T) {
	t.Helper()
	t.Parallel()
	grant, _ := testGrant()
	events := []schemas.FactoryEvent{
		grantEventNoState(testGrantID),
		grantEvent(testGrantID, leaf.ApprovalGrantConsumed),
	}
	if _, err := FoldApprovalGrant(grant, events, grantNow(t, -time.Hour)); !errors.Is(
		err, ErrInvalidFactoryEventInput,
	) {
		t.Fatalf("got %v, want invalid input", err)
	}
}

func testGrantOtherEventIgnored(t *testing.T) {
	t.Helper()
	t.Parallel()
	grant, _ := testGrant()
	otherInvalid := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventGrantStateChanged,
		RecordID: "grant-\xff", ContentDigest: testDigest,
		GrantState: schemas.Set(leaf.ApprovalGrantApproved),
	}
	otherNoState := grantEventNoState("grant-2")
	got, err := FoldApprovalGrant(
		grant, []schemas.FactoryEvent{otherInvalid, otherNoState}, grantNow(t, -time.Hour),
	)
	if err != nil || got != leaf.ApprovalGrantPending {
		t.Fatalf("other-grant events: got %q %v, want pending", got, err)
	}
}

func testGrantInvalidExpectedBeforeState(t *testing.T) {
	t.Helper()
	t.Parallel()
	grant, expected := testGrant()
	expected.OperationID = ""
	revoked := []schemas.FactoryEvent{grantEvent(testGrantID, leaf.ApprovalGrantRevoked)}
	if _, err := ConsumeApprovalGrant(grant, expected, revoked, grantNow(t, -time.Hour)); !errors.Is(
		err, ErrInvalidFactoryEventInput,
	) {
		t.Fatalf("got %v, want invalid input", err)
	}
}

func testGrantBogusState(t *testing.T) {
	t.Helper()
	t.Parallel()
	grant, expected := testGrant()
	now := grantNow(t, -time.Hour)
	bogus := leaf.ApprovalGrantState("bogus")
	events := []schemas.FactoryEvent{grantEvent(testGrantID, bogus)}
	_, err := FoldApprovalGrant(grant, events, now)
	if !errors.Is(err, ErrIllegalGrantTransition) || !strings.Contains(err.Error(), `"pending" to "bogus"`) {
		t.Fatalf("bogus state fold: %v", err)
	}
	if _, err := FoldApprovalGrant(
		grant, []schemas.FactoryEvent{grantEventNoState(testGrantID), grantEvent(testGrantID, bogus)}, now,
	); !errors.Is(err, ErrInvalidFactoryEventInput) {
		t.Fatalf("missing state before bogus: %v", err)
	}
	if _, err := ConsumeApprovalGrant(grant, expected, events, now); !errors.Is(err, ErrIllegalGrantTransition) {
		t.Fatalf("bogus grant consumption: %v", err)
	}
}
