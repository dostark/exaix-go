package l0

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type (
	actionScope      = schemas.ActionScope
	integrationScope = schemas.IntegrationScope
)

const (
	testGrantID    leaf.GrantID    = "grant-1"
	testDecisionID leaf.DecisionID = "dec-1"
	testGrantEnd                   = "2026-06-01T00:00:00Z"
)

func testApprover() schemas.DecisionApprover {
	return schemas.DecisionApprover{Kind: schemas.ApproverKindPerson, SubjectID: "user-1"}
}

func planDecision() (schemas.Decision, ExpectedDecisionScope) {
	scope := schemas.PlanScope{PlanDigest: testDigest, CriteriaDigests: []leaf.Digest{testDigest, testOtherDigest}}
	return schemas.Decision{
		DecisionID: testDecisionID, RunID: testRunID, Gate: leaf.DecisionGatePlan,
		Scope:   schemas.DecisionScope{Plan: schemas.Set(scope)},
		Outcome: leaf.DecisionOutcomeApproved, Approver: testApprover(), DecidedAt: "2026-01-01T00:00:00Z",
	}, ExpectedDecisionScope{
		RunID: testRunID, Gate: leaf.DecisionGatePlan,
		Plan: &schemas.PlanScope{PlanDigest: testDigest, CriteriaDigests: []leaf.Digest{testOtherDigest, testDigest}},
	}
}

func actionDecision() (schemas.Decision, ExpectedDecisionScope) {
	scope := schemas.ActionScope{
		Action: "git_write", ResourceID: "res-1", OperationID: "op-1", ArgumentsDigest: testDigest,
	}
	return schemas.Decision{
		DecisionID: testDecisionID, RunID: testRunID, Gate: leaf.DecisionGateAction,
		Scope:   schemas.DecisionScope{Action: schemas.Set(scope)},
		Outcome: leaf.DecisionOutcomeApproved, Approver: testApprover(), DecidedAt: "2026-01-01T00:00:00Z",
	}, ExpectedDecisionScope{RunID: testRunID, Gate: leaf.DecisionGateAction, Action: &scope}
}

func integrationDecision() (schemas.Decision, ExpectedDecisionScope) {
	scope := schemas.IntegrationScope{
		RepositoryID: "repo-1", TargetRef: "refs/heads/main", BaseRevision: "base-1", CandidateTree: "tree-1",
	}
	return schemas.Decision{
		DecisionID: testDecisionID, RunID: testRunID, Gate: leaf.DecisionGateIntegration,
		Scope:   schemas.DecisionScope{Integration: schemas.Set(scope)},
		Outcome: leaf.DecisionOutcomeApproved, Approver: testApprover(), DecidedAt: "2026-01-01T00:00:00Z",
	}, ExpectedDecisionScope{RunID: testRunID, Gate: leaf.DecisionGateIntegration, Integration: &scope}
}

func TestDecisionConsumedExactlyOnce(t *testing.T) {
	for name, build := range map[string]func() (schemas.Decision, ExpectedDecisionScope){
		"plan": planDecision, "action": actionDecision, "integration": integrationDecision,
	} {
		decision, expected := build()
		event, err := ConsumeDecision(decision, testDigest, expected, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if event.Type != schemas.FactoryEventDecisionConsumed || event.RecordID != string(testDecisionID) ||
			event.ContentDigest != testDigest || event.Version != 1 {
			t.Fatalf("%s: unexpected event %+v", name, event)
		}
		requireValidFactoryEvent(t, event)
		if _, err := ConsumeDecision(decision, testDigest, expected, []schemas.FactoryEvent{event}); !errors.Is(
			err, ErrDecisionAlreadyConsumed,
		) {
			t.Errorf("%s: a second consumption got %v", name, err)
		}
	}
	decision, expected := planDecision()
	other := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventDecisionConsumed, RecordID: "dec-2", ContentDigest: testDigest,
	}
	if _, err := ConsumeDecision(decision, testDigest, expected, []schemas.FactoryEvent{other}); err != nil {
		t.Errorf("the consumption of another decision blocked this one: %v", err)
	}
}

type scopeCase struct {
	name   string
	build  func() (schemas.Decision, ExpectedDecisionScope)
	change func(*ExpectedDecisionScope)
}

func actWith(change func(*actionScope)) func(*ExpectedDecisionScope) {
	return func(e *ExpectedDecisionScope) {
		scope := *e.Action
		change(&scope)
		e.Action = &scope
	}
}

func intWith(change func(*integrationScope)) func(*ExpectedDecisionScope) {
	return func(e *ExpectedDecisionScope) {
		scope := *e.Integration
		change(&scope)
		e.Integration = &scope
	}
}

func scopeMismatchCases() []scopeCase {
	return []scopeCase{
		{"other run", planDecision, func(e *ExpectedDecisionScope) { e.RunID = "run-2" }},
		{"other gate", planDecision, func(e *ExpectedDecisionScope) { e.Gate = leaf.DecisionGateAction }},
		{"plan digest", planDecision, func(e *ExpectedDecisionScope) {
			e.Plan = &schemas.PlanScope{PlanDigest: testOtherDigest, CriteriaDigests: e.Plan.CriteriaDigests}
		}},
		{"missing criterion", planDecision, func(e *ExpectedDecisionScope) {
			e.Plan = &schemas.PlanScope{PlanDigest: testDigest, CriteriaDigests: e.Plan.CriteriaDigests[:1]}
		}},
		{"extra criterion", planDecision, func(e *ExpectedDecisionScope) {
			extra := append(slices.Clone(e.Plan.CriteriaDigests), "c3")
			e.Plan = &schemas.PlanScope{PlanDigest: testDigest, CriteriaDigests: extra}
		}},
		{"expected plan scope missing", planDecision, func(e *ExpectedDecisionScope) { e.Plan = nil }},
		{"action", actionDecision, actWith(func(s *actionScope) { s.Action = "integrate" })},
		{"resource", actionDecision, actWith(func(s *actionScope) { s.ResourceID = "res-2" })},
		{"operation", actionDecision, actWith(func(s *actionScope) { s.OperationID = "op-2" })},
		{"arguments", actionDecision, actWith(func(s *actionScope) { s.ArgumentsDigest = testOtherDigest })},
		{"candidate tree", integrationDecision, intWith(func(s *integrationScope) { s.CandidateTree = "tree-2" })},
		{"base revision", integrationDecision, intWith(func(s *integrationScope) { s.BaseRevision = "base-2" })},
		{"target ref", integrationDecision, intWith(func(s *integrationScope) { s.TargetRef = "refs/heads/x" })},
		{"repository", integrationDecision, intWith(func(s *integrationScope) { s.RepositoryID = "repo-2" })},
	}
}

func TestDecisionRejectsWrongScopeOrCandidateTree(t *testing.T) {
	cases := scopeMismatchCases()
	cases = append(cases, scopeCase{"scope of another gate", planDecision, func(*ExpectedDecisionScope) {}})
	for _, tc := range cases {
		decision, expected := tc.build()
		if tc.name == "scope of another gate" {
			decision.Scope = schemas.DecisionScope{}
		}
		tc.change(&expected)
		event, err := ConsumeDecision(decision, testDigest, expected, nil)
		if !errors.Is(err, ErrDecisionScopeMismatch) {
			t.Errorf("%s: got %v and %+v, want a scope mismatch", tc.name, err, event)
		}
	}
}

func TestDecisionRejectsAnOutcomeThatIsNotApproval(t *testing.T) {
	for _, outcome := range []leaf.DecisionOutcome{
		leaf.DecisionOutcomeRejected, leaf.DecisionOutcomeAmendmentRequested, "",
	} {
		decision, expected := planDecision()
		decision.Outcome = outcome
		if _, err := ConsumeDecision(decision, testDigest, expected, nil); !errors.Is(err, ErrDecisionNotApproved) {
			t.Errorf("outcome %q: got %v", outcome, err)
		}
	}
}

func TestMissingDecisionNeverGrantsConsent(t *testing.T) {
	_, expected := planDecision()
	event, err := ConsumeDecision(schemas.Decision{}, testDigest, expected, nil)
	if !errors.Is(err, ErrMissingDecision) || event.Type != "" {
		t.Fatalf("an empty decision gave %+v %v", event, err)
	}
	decision, _ := planDecision()
	if _, err := ConsumeDecision(decision, testDigest, ExpectedDecisionScope{}, nil); err == nil {
		t.Error("an empty expected scope was accepted")
	}
	if _, err := ConsumeDecision(decision, "", expected, nil); err == nil {
		t.Error("an empty content digest was accepted")
	}
	noRun, noRunExpected := planDecision()
	noRun.RunID, noRunExpected.RunID = "", ""
	if _, err := ConsumeDecision(noRun, testDigest, noRunExpected, nil); !errors.Is(err, ErrDecisionScopeMismatch) {
		t.Errorf("an empty run id on both sides: got %v", err)
	}
}

func testGrant() (schemas.ApprovalGrant, ExpectedGrantScope) {
	grant := schemas.ApprovalGrant{
		GrantID: testGrantID, OperationID: "op-1", ApproverSubjectID: "user-1", TenantID: "tenant-1",
		ResourceID: "res-1", PolicyRevision: "rev-1", ContentDigest: testDigest, ExpiresAt: testGrantEnd,
	}
	return grant, ExpectedGrantScope{
		OperationID: "op-1", TenantID: "tenant-1", ResourceID: "res-1", PolicyRevision: "rev-1",
		ContentDigest: testDigest,
	}
}

func grantEvent(grantID leaf.GrantID, state leaf.ApprovalGrantState) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventGrantStateChanged, RecordID: string(grantID),
		ContentDigest: testDigest, GrantState: schemas.Set(state),
	}
}

func grantNow(t *testing.T, offset time.Duration) time.Time {
	t.Helper()
	end, err := time.Parse(time.RFC3339, testGrantEnd)
	if err != nil {
		t.Fatal(err)
	}
	return end.Add(offset)
}

func TestApprovalGrantRejectsRevokedExpiredOrConsumed(t *testing.T) {
	grant, expected := testGrant()
	before := grantNow(t, -time.Hour)
	approved := []schemas.FactoryEvent{grantEvent(testGrantID, leaf.ApprovalGrantApproved)}

	if _, err := ConsumeApprovalGrant(grant, expected, nil, before); !errors.Is(err, ErrGrantNotApproved) {
		t.Errorf("a pending grant: got %v", err)
	}
	event, err := ConsumeApprovalGrant(grant, expected, approved, before)
	if err != nil {
		t.Fatalf("an approved grant: %v", err)
	}
	if event.Type != schemas.FactoryEventGrantStateChanged || event.RecordID != string(testGrantID) ||
		event.ContentDigest != grant.ContentDigest || event.GrantState.Value != leaf.ApprovalGrantConsumed {
		t.Fatalf("unexpected event %+v", event)
	}
	requireValidFactoryEvent(t, event)

	consumed := append(slices.Clone(approved), event)
	if _, err := ConsumeApprovalGrant(grant, expected, consumed, before); !errors.Is(err, ErrGrantConsumed) {
		t.Errorf("a consumed grant: got %v", err)
	}
	revoked := append(slices.Clone(approved), grantEvent(testGrantID, leaf.ApprovalGrantRevoked))
	if _, err := ConsumeApprovalGrant(grant, expected, revoked, before); !errors.Is(err, ErrGrantRevoked) {
		t.Errorf("a revoked grant: got %v", err)
	}
	for _, offset := range []time.Duration{0, time.Second, time.Hour} {
		_, err := ConsumeApprovalGrant(grant, expected, approved, grantNow(t, offset))
		if !errors.Is(err, ErrGrantExpired) {
			t.Errorf("a grant %s after its end: got %v", offset, err)
		}
		if _, err := ConsumeApprovalGrant(grant, expected, nil, grantNow(t, offset)); !errors.Is(err, ErrGrantExpired) {
			t.Errorf("a pending grant %s after its end: got %v", offset, err)
		}
	}
	if _, err := ConsumeApprovalGrant(grant, expected, approved, grantNow(t, -time.Nanosecond)); err != nil {
		t.Errorf("a grant just before its end: %v", err)
	}
}

type approvalGrantTransition struct {
	From leaf.ApprovalGrantState
	To   leaf.ApprovalGrantState
}

func expectedApprovalGrantTransitions() []approvalGrantTransition {
	return []approvalGrantTransition{
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantApproved},
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantRevoked},
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantExpired},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantConsumed},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantRevoked},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantExpired},
	}
}

func TestApprovalGrantFoldFollowsTheTransitionTable(t *testing.T) {
	grant, _ := testGrant()
	now := grantNow(t, -time.Hour)
	for _, move := range expectedApprovalGrantTransitions() {
		events := []schemas.FactoryEvent{}
		if move.From != leaf.ApprovalGrantPending {
			events = append(events, grantEvent(testGrantID, move.From))
		}
		events = append(events, grantEvent(testGrantID, move.To))
		got, err := FoldApprovalGrant(grant, events, now)
		if err != nil || got != move.To {
			t.Errorf("%s -> %s: got %s %v", move.From, move.To, got, err)
		}
	}
	illegal := [][]leaf.ApprovalGrantState{
		{leaf.ApprovalGrantConsumed},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantPending},
		{leaf.ApprovalGrantRevoked, leaf.ApprovalGrantApproved},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantConsumed, leaf.ApprovalGrantApproved},
	}
	for _, states := range illegal {
		var events []schemas.FactoryEvent
		for _, state := range states {
			events = append(events, grantEvent(testGrantID, state))
		}
		if _, err := FoldApprovalGrant(grant, events, now); !errors.Is(err, ErrIllegalGrantTransition) {
			t.Errorf("%v: got %v", states, err)
		}
	}
	other := []schemas.FactoryEvent{grantEvent("grant-2", leaf.ApprovalGrantApproved)}
	if got, err := FoldApprovalGrant(grant, other, now); err != nil || got != leaf.ApprovalGrantPending {
		t.Errorf("an event of another grant changed the state: %s %v", got, err)
	}
}

func TestApprovalGrantRejectsAnOutOfScopeUse(t *testing.T) {
	grant, expected := testGrant()
	approved := []schemas.FactoryEvent{grantEvent(testGrantID, leaf.ApprovalGrantApproved)}
	now := grantNow(t, -time.Hour)
	for name, change := range map[string]func(*ExpectedGrantScope){
		"operation": func(e *ExpectedGrantScope) { e.OperationID = "op-2" },
		"tenant":    func(e *ExpectedGrantScope) { e.TenantID = "tenant-2" },
		"resource":  func(e *ExpectedGrantScope) { e.ResourceID = "res-2" },
		"policy":    func(e *ExpectedGrantScope) { e.PolicyRevision = "rev-2" },
		"digest":    func(e *ExpectedGrantScope) { e.ContentDigest = testOtherDigest },
	} {
		scope := expected
		change(&scope)
		if _, err := ConsumeApprovalGrant(grant, scope, approved, now); !errors.Is(err, ErrGrantScopeMismatch) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	grant.ExpiresAt = "not a time"
	if _, err := ConsumeApprovalGrant(grant, expected, approved, now); err == nil {
		t.Error("a malformed expiry was accepted")
	}
}

func TestApprovalGrantRejectsZeroClockAndInvalidIdentifiers(t *testing.T) {
	grant, expected := testGrant()
	approved := []schemas.FactoryEvent{grantEvent(testGrantID, leaf.ApprovalGrantApproved)}
	now := grantNow(t, -time.Hour)

	if _, err := FoldApprovalGrant(grant, approved, time.Time{}); !errors.Is(err, ErrInvalidFactoryEventInput) {
		t.Errorf("zero clock: want invalid input, got %v", err)
	}
	noID := grant
	noID.GrantID = ""
	if _, err := FoldApprovalGrant(noID, approved, now); !errors.Is(err, ErrInvalidFactoryEventInput) {
		t.Errorf("empty grant id: want invalid input, got %v", err)
	}
	badDigest := grant
	badDigest.ContentDigest = "not-a-digest"
	badExpected := expected
	badExpected.ContentDigest = "not-a-digest"
	if _, err := ConsumeApprovalGrant(
		badDigest, badExpected, approved, now,
	); !errors.Is(err, ErrInvalidFactoryEventInput) {
		t.Errorf("bad content digest: want invalid input, got %v", err)
	}
	for name, clearBoth := range map[string]func(*schemas.ApprovalGrant, *ExpectedGrantScope){
		"empty operation": func(g *schemas.ApprovalGrant, e *ExpectedGrantScope) {
			g.OperationID, e.OperationID = "", ""
		},
		"empty tenant": func(g *schemas.ApprovalGrant, e *ExpectedGrantScope) {
			g.TenantID, e.TenantID = "", ""
		},
		"empty resource": func(g *schemas.ApprovalGrant, e *ExpectedGrantScope) {
			g.ResourceID, e.ResourceID = "", ""
		},
		"empty revision": func(g *schemas.ApprovalGrant, e *ExpectedGrantScope) {
			g.PolicyRevision, e.PolicyRevision = "", ""
		},
	} {
		g, e := grant, expected
		clearBoth(&g, &e)
		if _, err := ConsumeApprovalGrant(g, e, approved, now); !errors.Is(err, ErrInvalidFactoryEventInput) {
			t.Errorf("%s: want invalid input, got %v", name, err)
		}
	}
}

func testV2Grant() (schemas.ApprovalGrant, ExpectedGrantScope) {
	grant := schemas.ApprovalGrant{
		GrantID: testGrantID, OperationID: "op-1", ApprovalReceiptID: "123e4567-e89b-42d3-a456-426614174000",
		RequirementID: "123e4567-e89b-42d3-a456-426614174001", ApproverSubjectID: "user-1",
		TenantID: "tenant-1", ResourceID: "res-1", PolicyRevision: "rev-1", ContentDigest: testDigest,
		ExpiresAt: testGrantEnd, PlanDigest: testDigest, ValidationDigest: testOtherDigest,
		RepositoryID: "portal/docs", PortalGeneration: 3, BaseRevision: "base-sha",
	}
	return grant, ExpectedGrantScope{
		OperationID: "op-1", TenantID: "tenant-1", ResourceID: "res-1", PolicyRevision: "rev-1",
		ContentDigest: testDigest, PlanDigest: testDigest, ValidationDigest: testOtherDigest,
		RepositoryID: "portal/docs", PortalGeneration: 3, BaseRevision: "base-sha",
	}
}

func TestConsumeApprovalGrantRefusesBindingMismatch(t *testing.T) {
	t.Parallel()
	grant, scope := testV2Grant()
	approved := []schemas.FactoryEvent{grantEvent(testGrantID, leaf.ApprovalGrantApproved)}
	now := grantNow(t, -time.Hour)
	for _, tc := range []struct {
		name   string
		change func(*schemas.ApprovalGrant, *ExpectedGrantScope)
	}{
		{"plan on grant", func(g *schemas.ApprovalGrant, _ *ExpectedGrantScope) {
			g.PlanDigest = testOtherDigest
		}},
		{"validation on grant", func(g *schemas.ApprovalGrant, _ *ExpectedGrantScope) {
			g.ValidationDigest = testDigest
		}},
		{"repository on grant", func(g *schemas.ApprovalGrant, _ *ExpectedGrantScope) {
			g.RepositoryID = "workspace"
		}},
		{"generation on grant", func(g *schemas.ApprovalGrant, _ *ExpectedGrantScope) {
			g.PortalGeneration = 4
		}},
		{"base on grant", func(g *schemas.ApprovalGrant, _ *ExpectedGrantScope) {
			g.BaseRevision = "other"
		}},
		{"plan on scope", func(_ *schemas.ApprovalGrant, e *ExpectedGrantScope) {
			e.PlanDigest = testOtherDigest
		}},
		{"validation on scope", func(_ *schemas.ApprovalGrant, e *ExpectedGrantScope) {
			e.ValidationDigest = testDigest
		}},
		{"repository on scope", func(_ *schemas.ApprovalGrant, e *ExpectedGrantScope) {
			e.RepositoryID = "workspace"
		}},
		{"generation on scope", func(_ *schemas.ApprovalGrant, e *ExpectedGrantScope) {
			e.PortalGeneration = 4
		}},
		{"base on scope", func(_ *schemas.ApprovalGrant, e *ExpectedGrantScope) {
			e.BaseRevision = "other"
		}},
	} {
		g, e := grant, scope
		tc.change(&g, &e)
		event, err := ConsumeApprovalGrant(g, e, approved, now)
		if !errors.Is(err, ErrGrantScopeMismatch) || event != (schemas.FactoryEvent{}) {
			t.Errorf("%s: got %+v, %v, want ErrGrantScopeMismatch", tc.name, event, err)
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*ExpectedGrantScope)
	}{
		{"partial plan", func(e *ExpectedGrantScope) { e.PlanDigest = "" }},
		{"partial validation", func(e *ExpectedGrantScope) { e.ValidationDigest = "" }},
		{"partial repository", func(e *ExpectedGrantScope) { e.RepositoryID = "" }},
		{"partial generation", func(e *ExpectedGrantScope) { e.PortalGeneration = 0 }},
		{"partial base", func(e *ExpectedGrantScope) { e.BaseRevision = "" }},
		{"only plan extended", func(e *ExpectedGrantScope) {
			*e = ExpectedGrantScope{
				OperationID: e.OperationID, TenantID: e.TenantID, ResourceID: e.ResourceID,
				PolicyRevision: e.PolicyRevision, ContentDigest: e.ContentDigest, PlanDigest: testDigest,
			}
		}},
	} {
		e := scope
		tc.change(&e)
		if _, err := ConsumeApprovalGrant(grant, e, approved, now); !errors.Is(err, ErrInvalidFactoryEventInput) {
			t.Errorf("%s: got %v, want ErrInvalidFactoryEventInput", tc.name, err)
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*ExpectedGrantScope)
	}{
		{"malformed plan digest", func(e *ExpectedGrantScope) { e.PlanDigest = "bad" }},
		{"malformed validation digest", func(e *ExpectedGrantScope) { e.ValidationDigest = "bad" }},
		{"empty repository id", func(e *ExpectedGrantScope) { e.RepositoryID = "" }},
		{"blank repository id", func(e *ExpectedGrantScope) { e.RepositoryID = " " }},
		{"invalid utf8 base revision", func(e *ExpectedGrantScope) { e.BaseRevision = "base-\xff" }},
	} {
		e := scope
		tc.change(&e)
		if _, err := ConsumeApprovalGrant(grant, e, approved, now); !errors.Is(err, ErrInvalidFactoryEventInput) {
			t.Errorf("%s: got %v, want ErrInvalidFactoryEventInput", tc.name, err)
		}
	}
	legacy := ExpectedGrantScope{
		OperationID: scope.OperationID, TenantID: scope.TenantID, ResourceID: scope.ResourceID,
		PolicyRevision: scope.PolicyRevision, ContentDigest: scope.ContentDigest,
	}
	if _, err := ConsumeApprovalGrant(grant, legacy, approved, now); !errors.Is(err, ErrGrantScopeMismatch) {
		t.Errorf("v2 grant with legacy zero scope: got %v, want ErrGrantScopeMismatch", err)
	}
	event, err := ConsumeApprovalGrant(grant, scope, approved, now)
	if err != nil {
		t.Fatalf("exact v2 grant: %v", err)
	}
	if event.Version != 1 || event.Type != schemas.FactoryEventGrantStateChanged ||
		event.RecordID != string(grant.GrantID) || event.ContentDigest != grant.ContentDigest ||
		event.GrantState.Value != leaf.ApprovalGrantConsumed {
		t.Fatalf("unexpected consumed event %+v", event)
	}
	requireValidFactoryEvent(t, event)
}

func TestGrantV1CannotAuthorizeV2Scope(t *testing.T) {
	t.Parallel()
	v1Doc := fmt.Sprintf(`{"schema_version":1,"grant_id":"grant-1","operation_id":"op-1",`+
		`"approval_receipt_id":"123e4567-e89b-42d3-a456-426614174000",`+
		`"requirement_id":"123e4567-e89b-42d3-a456-426614174001",`+
		`"approver_subject_id":"user-1","tenant_id":"tenant-1","resource_id":"res-1",`+
		`"policy_revision":"rev-1","content_digest":%q,"expires_at":%q}`, testDigest, testGrantEnd)
	v1, err := schemas.DecodeApprovalGrant([]byte(v1Doc), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode v1 grant: %v", err)
	}
	now := grantNow(t, -time.Hour)
	v1Approved := []schemas.FactoryEvent{grantEvent(v1.GrantID, leaf.ApprovalGrantApproved)}
	v2Scope := ExpectedGrantScope{
		OperationID: v1.OperationID, TenantID: v1.TenantID, ResourceID: v1.ResourceID,
		PolicyRevision: v1.PolicyRevision, ContentDigest: v1.ContentDigest,
		PlanDigest: testDigest, ValidationDigest: testOtherDigest, RepositoryID: "portal/docs",
		PortalGeneration: 1, BaseRevision: "base-sha",
	}
	if _, err := ConsumeApprovalGrant(v1, v2Scope, v1Approved, now); !errors.Is(err, ErrGrantScopeMismatch) {
		t.Errorf("v1 grant with v2 scope: got %v, want ErrGrantScopeMismatch", err)
	}
	v2, v2Exact := testV2Grant()
	v2Approved := []schemas.FactoryEvent{grantEvent(v2.GrantID, leaf.ApprovalGrantApproved)}
	legacy := ExpectedGrantScope{
		OperationID: v2Exact.OperationID, TenantID: v2Exact.TenantID, ResourceID: v2Exact.ResourceID,
		PolicyRevision: v2Exact.PolicyRevision, ContentDigest: v2Exact.ContentDigest,
	}
	if _, err := ConsumeApprovalGrant(v2, legacy, v2Approved, now); !errors.Is(err, ErrGrantScopeMismatch) {
		t.Errorf("v2 grant with legacy scope: got %v, want ErrGrantScopeMismatch", err)
	}
}

func TestConsumeApprovalGrantRefusesUnusableState(t *testing.T) {
	t.Parallel()
	grant, scope := testV2Grant()
	before := grantNow(t, -time.Hour)
	approved := []schemas.FactoryEvent{grantEvent(grant.GrantID, leaf.ApprovalGrantApproved)}
	consumed := append(slices.Clone(approved), grantEvent(grant.GrantID, leaf.ApprovalGrantConsumed))
	revoked := append(slices.Clone(approved), grantEvent(grant.GrantID, leaf.ApprovalGrantRevoked))
	for _, tc := range []struct {
		name   string
		events []schemas.FactoryEvent
		now    time.Time
		want   error
	}{
		{"pending", nil, before, ErrGrantNotApproved},
		{"expired", approved, grantNow(t, 0), ErrGrantExpired},
		{"revoked", revoked, before, ErrGrantRevoked},
		{"already consumed", consumed, before, ErrGrantConsumed},
	} {
		event, err := ConsumeApprovalGrant(grant, scope, tc.events, tc.now)
		if !errors.Is(err, tc.want) || event != (schemas.FactoryEvent{}) {
			t.Errorf("%s: got %+v, %v, want %v", tc.name, event, err, tc.want)
		}
	}
	event, err := ConsumeApprovalGrant(grant, scope, approved, before)
	if err != nil {
		t.Fatalf("approved grant: %v", err)
	}
	if event.Version != 1 || event.Type != schemas.FactoryEventGrantStateChanged ||
		event.RecordID != string(grant.GrantID) || event.ContentDigest != grant.ContentDigest ||
		event.GrantState.Value != leaf.ApprovalGrantConsumed {
		t.Fatalf("consumed event = %+v", event)
	}
	requireValidFactoryEvent(t, event)
}

func decodedHoldoutDecision(t *testing.T, holdouts string) schemas.Decision {
	t.Helper()
	raw := fmt.Sprintf(`{"schema_version":1,"decision_id":"dec-1","run_id":"run-1","gate":"plan",`+
		`"scope":{"plan_digest":%q,"criteria_digests":[%q]%s},"outcome":"approved",`+
		`"approver":{"kind":"person","subject_id":"user-1"},"reason":"approved plan",`+
		`"decided_at":"2026-01-01T00:00:00Z"}`, testDigest, testOtherDigest, holdouts)
	decision, err := schemas.DecodeDecision([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	return decision
}

func TestPlanDecisionBindsHoldoutDigests(t *testing.T) {
	nonEmpty := fmt.Sprintf(`,"holdout_digests":[%q,%q]`, testOtherDigest, testDigest)
	for _, test := range []struct {
		name     string
		wire     string
		expected []leaf.Digest
		match    bool
	}{
		{"reordered", nonEmpty, []leaf.Digest{testOtherDigest, testDigest}, true},
		{"explicit empty", `,"holdout_digests":[]`, []leaf.Digest{}, true},
		{"legacy empty", "", []leaf.Digest{}, true},
		{"legacy missing", "", []leaf.Digest{testDigest}, false},
		{"explicit empty misses expected", `,"holdout_digests":[]`, []leaf.Digest{testDigest}, false},
		{"extra", nonEmpty, []leaf.Digest{testDigest}, false},
		{"missing", nonEmpty, []leaf.Digest{testDigest, testOtherDigest, testEscalationDigest}, false},
		{"changed", nonEmpty, []leaf.Digest{testDigest, testEscalationDigest}, false},
		{"invalid expected", nonEmpty, []leaf.Digest{testDigest, "bad"}, false},
		{"duplicate expected", nonEmpty, []leaf.Digest{testOtherDigest, testDigest, testDigest}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			decision := decodedHoldoutDecision(t, test.wire)
			expected := planExpectation(test.expected)
			event, err := ConsumeDecision(decision, testDecisionFileDigest, expected, nil)
			if test.match {
				if err != nil || event.Type != schemas.FactoryEventDecisionConsumed ||
					event.ContentDigest != testDecisionFileDigest {
					t.Fatalf("consumption: %+v, %v", event, err)
				}
			} else {
				assertHoldoutMismatch(t, event, err)
			}
		})
	}
}

func planExpectation(holdouts []leaf.Digest) ExpectedDecisionScope {
	return ExpectedDecisionScope{RunID: testRunID, Gate: leaf.DecisionGatePlan, Plan: &schemas.PlanScope{
		PlanDigest: testDigest, CriteriaDigests: []leaf.Digest{testOtherDigest}, HoldoutDigests: holdouts,
	}}
}

func assertHoldoutMismatch(t *testing.T, event schemas.FactoryEvent, err error) {
	t.Helper()
	if !errors.Is(err, ErrDecisionScopeMismatch) || event != (schemas.FactoryEvent{}) {
		t.Fatalf("expected no consume event and a scope mismatch, got %+v, %v", event, err)
	}
}

func TestPlanDecisionRejectsInvalidTypedHoldouts(t *testing.T) {
	for _, test := range []struct {
		name     string
		decision []leaf.Digest
		expected []leaf.Digest
	}{
		{"malformed on both sides", []leaf.Digest{"bad"}, []leaf.Digest{"bad"}},
		{"duplicate on approved side", []leaf.Digest{testDigest, testDigest}, []leaf.Digest{testDigest}},
	} {
		t.Run(test.name, func(t *testing.T) {
			decision := decodedHoldoutDecision(t, "")
			scope := decision.Scope.Plan.Value
			scope.HoldoutDigests = test.decision
			decision.Scope.Plan = schemas.Set(scope)
			event, err := ConsumeDecision(decision, testDecisionFileDigest, planExpectation(test.expected), nil)
			assertHoldoutMismatch(t, event, err)
		})
	}
}
