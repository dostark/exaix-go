package l0

import (
	"errors"
	"reflect"
	"slices"
	"testing"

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
