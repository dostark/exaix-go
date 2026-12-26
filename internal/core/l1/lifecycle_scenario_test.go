package l1_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	scenarioRunID     = "run-1"
	scenarioRequester = "user-1"
	scenarioApprover  = "user-2"
	scenarioBase      = "base-1"
	scenarioTree      = "tree-1"
	scenarioTrace     = "run-1"
	scenarioTarget    = "tenant-1/run-1"
)

func scenarioPlanDigest() leaf.Digest       { return scenarioDigest("plan") }
func scenarioCriteriaDigest() leaf.Digest   { return scenarioDigest("criteria") }
func scenarioHoldoutDigest() leaf.Digest    { return scenarioDigest("holdout") }
func scenarioPolicyRevision() leaf.Digest   { return scenarioDigest("policy") }
func scenarioRunContent() leaf.Digest       { return scenarioDigest("run") }
func scenarioPlanDecisionFile() leaf.Digest { return scenarioDigest("plan-decision") }
func scenarioIntegrationFile() leaf.Digest  { return scenarioDigest("integration-decision") }
func scenarioEscalationFile() leaf.Digest   { return scenarioDigest("escalation") }

const scenarioSymbol = "internal/core/l0/decision.go:ConsumeDecision"

func scenarioAddedEvidence() leaf.Digest  { return scenarioDigest("reachability-added") }
func scenarioWiringEvidence() leaf.Digest { return scenarioDigest("reachability-wired") }

// orchestratorFacts are the produced results that Stage 4 verifies before a guarded move.
type orchestratorFacts struct {
	IntegrationCAS bool
}

func scenarioDigest(text string) leaf.Digest {
	sum := sha256.Sum256([]byte(text))
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

func scenarioApproverPerson(subject leaf.SubjectID) schemas.DecisionApprover {
	return schemas.DecisionApprover{Kind: schemas.ApproverKindPerson, SubjectID: subject}
}

func scenarioAuthority(t *testing.T) l0.VerifiedAuthority {
	t.Helper()
	envelope := []byte(`{"schema_version":1,"binding_id":"binding-1","operator_policy_revision":"rev-1"}`)
	digest, err := schemas.EnvelopeDigest(envelope, schemas.AuthorityBindingsDigestSpec())
	if err != nil {
		t.Fatal(err)
	}
	return l0.VerifiedAuthority{
		ImmediatePrincipal: "agent-1", TenantID: "tenant-1",
		BindingRecord: schemas.AuthorityBindingRecord{
			AuthorityBindingID: "binding-1", AuthorityBindingDigest: digest,
		},
		RawAuthorityEnvelope: envelope, ExpectedResourceGeneration: 3, ObservedResourceGeneration: 3,
		ExpectedPolicyRevision: string(scenarioPolicyRevision()),
	}
}

func scenarioPolicy(action leaf.ActionKind) schemas.Policy {
	config := schemas.PolicyConfig{
		Rules: []schemas.PolicyRule{{
			Namespace: leaf.PolicyNamespaceRepository, Outcome: leaf.PolicyOutcomeAllow,
			Action: action, Resource: "repo/*",
		}},
		DefaultOutcome: leaf.PolicyOutcomeAsk,
	}
	return schemas.Policy{PolicyConfig: config, PolicyID: "policy-1", Digest: scenarioPolicyRevision()}
}

func scenarioPolicyInput(
	t *testing.T, action leaf.ActionKind, gate leaf.DecisionGate, approver schemas.DecisionApprover,
) l0.PolicyEvalInput {
	t.Helper()
	return l0.PolicyEvalInput{
		Authority: scenarioAuthority(t), Action: action, ResourceID: "repo/main",
		ResourceTenantID: "tenant-1",
		RegisteredActions: map[leaf.ActionKind]bool{
			leaf.ActionKindWrite: true, leaf.ActionKindIntegrate: true,
		},
		Policy: scenarioPolicy(action), DecisionRef: "dec-1", Profile: l0.DeploymentProfileSolo,
		Gate: gate, RunRequester: scenarioRequester, Approver: schemas.Set(approver),
	}
}

func scenarioRun(deliverable leaf.DeliverableKind) schemas.Run {
	return schemas.Run{
		RunID: scenarioRunID, RequestID: "req-1", Deliverable: deliverable,
		Repository: schemas.RunRepository{ID: "repo/main"},
	}
}

func scenarioPlanScope(holdouts []leaf.Digest) *schemas.PlanScope {
	return &schemas.PlanScope{
		PlanDigest: scenarioPlanDigest(), CriteriaDigests: []leaf.Digest{scenarioCriteriaDigest()},
		HoldoutDigests: holdouts,
	}
}

func scenarioPlanDecision(approver schemas.DecisionApprover, scope *schemas.PlanScope) schemas.Decision {
	return schemas.Decision{
		DecisionID: "dec-plan", RunID: scenarioRunID, Gate: leaf.DecisionGatePlan,
		Scope: schemas.DecisionScope{Plan: schemas.Set(*scope)}, Outcome: leaf.DecisionOutcomeApproved,
		Approver: approver,
	}
}

func scenarioStateEvents(
	t *testing.T, contentDigest leaf.Digest, targets ...leaf.RunState,
) []schemas.FactoryEvent {
	t.Helper()
	events := make([]schemas.FactoryEvent, 0, len(targets))
	for _, target := range targets {
		event, err := l0.TransitionRunState(scenarioRunID, contentDigest, events, target)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

func scenarioTransition(
	t *testing.T, events []schemas.FactoryEvent, target leaf.RunState,
) []schemas.FactoryEvent {
	t.Helper()
	event, err := l0.TransitionRunState(scenarioRunID, scenarioRunContent(), events, target)
	if err != nil {
		t.Fatal(err)
	}
	return append(events, event)
}

func lifecycleCodeEvents(t *testing.T, facts orchestratorFacts) []schemas.FactoryEvent {
	t.Helper()
	events := scenarioStateEvents(
		t, scenarioRunContent(), leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval,
	)
	decision := scenarioPlanDecision(
		scenarioApproverPerson(scenarioRequester), scenarioPlanScope([]leaf.Digest{scenarioHoldoutDigest()}),
	)
	started, err := l0.StartCodeExecution(l0.PlanTransitionInput{
		Run: scenarioRun(leaf.DeliverableCodeChange), RunContentDigest: scenarioRunContent(),
		Decision: decision, DecisionContentDigest: scenarioPlanDecisionFile(),
		ExpectedScope: l0.ExpectedDecisionScope{
			RunID: scenarioRunID, Gate: leaf.DecisionGatePlan,
			Plan: scenarioPlanScope([]leaf.Digest{scenarioHoldoutDigest()}),
		},
		VerifiedApprover: decision.Approver, Events: events,
		Policy: scenarioPolicyInput(t, leaf.ActionKindWrite, leaf.DecisionGatePlan, decision.Approver),
	})
	if err != nil || len(started.Events) != 2 {
		t.Fatalf("start code execution: %+v, %v", started, err)
	}
	events = append(events, started.Events...)
	recorded, err := l0.RecordReachability(scenarioRunID, scenarioSymbol, scenarioAddedEvidence())
	if err != nil {
		t.Fatal(err)
	}
	wired, err := l0.WireReachability(scenarioRunID, scenarioSymbol, scenarioWiringEvidence())
	if err != nil {
		t.Fatal(err)
	}
	events = append(events, recorded, wired)
	events = scenarioTransition(t, events, leaf.RunStateVerifying)
	return appendIntegrationEvents(t, events, facts)
}

func integrationFixtures(t *testing.T, events []schemas.FactoryEvent) []schemas.FactoryEvent {
	t.Helper()
	criteria := []schemas.AcceptanceCriterion{{
		CriterionID: "c-1", Text: "WHEN asked THE SYSTEM SHALL answer",
		CheckKind: leaf.EvidenceCheckExecutable, Visibility: leaf.CriterionVisibilityVisible,
		Digest: scenarioCriteriaDigest(),
	}}
	evidence := []schemas.Evidence{{
		EvidenceID: "ev-1", RunID: scenarioRunID, CriterionID: "c-1",
		CheckKind: leaf.EvidenceCheckExecutable, TreeHash: scenarioTree, ParentRevision: scenarioBase,
		Result: schemas.EvidenceResultPassed,
	}}
	verdict, err := l0.VerifyIntegrationEvidence(criteria, evidence, scenarioBase, scenarioTree)
	if err != nil || !verdict.Satisfied {
		t.Fatalf("integration evidence: %+v, %v", verdict, err)
	}
	rows, err := l0.FoldReachabilityLedger(scenarioRunID, events)
	if err != nil {
		t.Fatalf("reachability fold: %v", err)
	}
	unresolved, err := l0.CheckVerificationClosure(rows, l0.ExpectedReachability{
		Verified: true, RunID: scenarioRunID,
		Wiring: []l0.VerifiedWiring{{
			Key: scenarioSymbol, WiringStep: "scenario", EvidenceDigest: scenarioWiringEvidence(),
			ConsumerAssertion: "TestLifecycleScenarios closes the verified ledger",
		}},
	})
	if err != nil || len(unresolved) != 0 {
		t.Fatalf("reachability closure = %v, %v", unresolved, err)
	}
	scope := schemas.IntegrationScope{
		RepositoryID: "repo/main", TargetRef: "main", BaseRevision: scenarioBase, CandidateTree: scenarioTree,
	}
	approver := scenarioApproverPerson(scenarioApprover)
	decision := schemas.Decision{
		DecisionID: "dec-integration", RunID: scenarioRunID, Gate: leaf.DecisionGateIntegration,
		Scope: schemas.DecisionScope{Integration: schemas.Set(scope)}, Outcome: leaf.DecisionOutcomeApproved,
		Approver: approver,
	}
	consumed, err := l0.ConsumeDecision(decision, scenarioIntegrationFile(), l0.ExpectedDecisionScope{
		RunID: scenarioRunID, Gate: leaf.DecisionGateIntegration, Integration: &scope,
	}, events)
	if err != nil {
		t.Fatalf("integration decision: %v", err)
	}
	policy := l0.EvaluatePolicy(
		scenarioPolicyInput(t, leaf.ActionKindIntegrate, leaf.DecisionGateIntegration, approver),
	)
	if policy.Outcome != l0.EvalOutcomeApproved {
		t.Fatalf("integration policy: %+v", policy)
	}
	return append(events, consumed)
}

func appendIntegrationEvents(
	t *testing.T, events []schemas.FactoryEvent, facts orchestratorFacts,
) []schemas.FactoryEvent {
	t.Helper()
	events = integrationFixtures(t, events)
	events = scenarioTransition(t, events, leaf.RunStateAwaitingIntegrationApproval)
	events = scenarioTransition(t, events, leaf.RunStateIntegrating)
	if facts.IntegrationCAS {
		events = scenarioTransition(t, events, leaf.RunStateIntegrated)
	}
	return events
}

func lifecycleState(t *testing.T, events []schemas.FactoryEvent) leaf.RunState {
	t.Helper()
	state, err := l0.FoldRunState(scenarioRunID, events)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func requireScenarioState(t *testing.T, events []schemas.FactoryEvent, want leaf.RunState) {
	t.Helper()
	if got := lifecycleState(t, events); got != want {
		t.Errorf("state = %q, want %q", got, want)
	}
}

func requireEventTypes(t *testing.T, events []schemas.FactoryEvent, want ...schemas.FactoryEventType) {
	t.Helper()
	if len(events) != len(want) {
		t.Fatalf("events = %d, want %d", len(events), len(want))
	}
	for index, eventType := range want {
		if events[index].Type != eventType {
			t.Errorf("event %d = %q, want %q", index, events[index].Type, eventType)
		}
	}
}

func TestLifecycleScenarios(t *testing.T) {
	t.Run("code to integrated", testCodeToIntegrated)
	t.Run("brief from planning", testBriefFromPlanning)
	t.Run("brief from awaiting plan approval", testBriefFromAwaitingPlanApproval)
	t.Run("authorized interview round trip", testInterviewRoundTrip)
	t.Run("declined escalation", testDeclinedEscalation)
	t.Run("terminal escalation", testTerminalEscalation)
	t.Run("unrecoverable execution failure", testUnrecoverableFailure)
	t.Run("code without CAS fixture", testCodeWithoutCASFixture)
	t.Run("denied child release", testDeniedChildRelease)
}

func testCodeToIntegrated(t *testing.T) {
	events := lifecycleCodeEvents(t, orchestratorFacts{IntegrationCAS: true})
	requireScenarioState(t, events, leaf.RunStateIntegrated)
	requireEventTypes(t, events[2:4],
		schemas.FactoryEventDecisionConsumed, schemas.FactoryEventRunStateChanged)
	requireEventTypes(t, events[7:8], schemas.FactoryEventDecisionConsumed)
	for _, event := range events {
		if event.Type == schemas.FactoryEventRunStateChanged && event.ContentDigest != scenarioRunContent() {
			t.Errorf("state row has content digest %q", event.ContentDigest)
		}
	}
	if _, err := l0.FoldRunState(scenarioRunID, events[:len(events)-1]); err != nil {
		t.Errorf("the chain before the ack must stay valid: %v", err)
	}
}

func testBriefFromPlanning(t *testing.T) {
	events := scenarioStateEvents(t, scenarioRunContent(), leaf.RunStatePlanning)
	finished := completeBrief(t, events)
	requireScenarioState(t, finished, leaf.RunStateCompleted)
	requireEventTypes(t, finished[1:], schemas.FactoryEventDecisionConsumed, schemas.FactoryEventRunStateChanged)
}

func testBriefFromAwaitingPlanApproval(t *testing.T) {
	events := scenarioStateEvents(
		t, scenarioRunContent(), leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval,
	)
	finished := completeBrief(t, events)
	requireScenarioState(t, finished, leaf.RunStateCompleted)
	requireEventTypes(t, finished[2:], schemas.FactoryEventDecisionConsumed, schemas.FactoryEventRunStateChanged)
}

func completeBrief(t *testing.T, events []schemas.FactoryEvent) []schemas.FactoryEvent {
	t.Helper()
	approver := scenarioApproverPerson(scenarioRequester)
	scope := scenarioPlanScope([]leaf.Digest{})
	decision := scenarioPlanDecision(approver, scope)
	result, err := l0.CompleteNonCodeRun(l0.PlanTransitionInput{
		Run: scenarioRun(leaf.DeliverableBrief), RunContentDigest: scenarioRunContent(),
		Decision: decision, DecisionContentDigest: scenarioPlanDecisionFile(),
		ExpectedScope: l0.ExpectedDecisionScope{
			RunID: scenarioRunID, Gate: leaf.DecisionGatePlan, Plan: scope,
		},
		VerifiedApprover: approver, Events: events,
		Policy: scenarioPolicyInput(t, leaf.ActionKindWrite, leaf.DecisionGatePlan, approver),
	})
	if err != nil || len(result.Events) != 2 {
		t.Fatalf("complete brief: %+v, %v", result, err)
	}
	return append(events, result.Events...)
}

func interviewEscalation() schemas.Escalation {
	return schemas.Escalation{
		EscalationID: "esc-interview", RunID: scenarioRunID,
		Kind: leaf.EscalationKindInterviewRequired,
		RequiredDecision: schemas.RequiredDecision{
			Gate: leaf.DecisionGatePlan, DecisionID: schemas.Set(leaf.DecisionID("dec-interview")),
		},
		Context: "material uncertainty", Options: []string{"answer", "stop"},
	}
}

func testInterviewRoundTrip(t *testing.T) {
	events := scenarioStateEvents(t, scenarioRunContent(), leaf.RunStatePlanning)
	parked, err := l0.RaiseEscalation(
		scenarioRunID, scenarioRunContent(), events, interviewEscalation(), scenarioEscalationFile(),
		"dec-interview", string(scenarioPolicyRevision()),
	)
	if err != nil || parked.RunEvent.Type != schemas.FactoryEventRunStateChanged {
		t.Fatalf("park: %+v, %v", parked, err)
	}
	events = append(events, parked.RunEvent)
	requireScenarioState(t, events, leaf.RunStateParked)
	approver := scenarioApproverPerson(scenarioRequester)
	scope := scenarioPlanScope([]leaf.Digest{scenarioHoldoutDigest()})
	decision := scenarioPlanDecision(approver, scope)
	decision.DecisionID = "dec-interview"
	resumed, err := l0.ResolveEscalationAndResume(l0.ResumeInput{
		RunID: scenarioRunID, RunContentDigest: scenarioRunContent(),
		EscalationContentDigest: scenarioEscalationFile(), DecisionContentDigest: scenarioPlanDecisionFile(),
		Escalation: interviewEscalation(), Decision: decision,
		ExpectedScope: l0.ExpectedDecisionScope{
			RunID: scenarioRunID, Gate: leaf.DecisionGatePlan, Plan: scope,
		},
		VerifiedPlanningApprover: approver, Events: events,
		Policy: scenarioPolicyInput(t, leaf.ActionKindWrite, leaf.DecisionGatePlan, approver),
		Now:    releaseTime(),
	})
	if err != nil || len(resumed.Events) != 3 {
		t.Fatalf("resume: %+v, %v", resumed, err)
	}
	events = append(events, resumed.Events...)
	requireScenarioState(t, events, leaf.RunStatePlanning)
	requireEventTypes(t, resumed.Events,
		schemas.FactoryEventDecisionConsumed, schemas.FactoryEventEscalationResolved,
		schemas.FactoryEventRunStateChanged)
}

func testDeclinedEscalation(t *testing.T) {
	events := scenarioStateEvents(t, scenarioRunContent(), leaf.RunStatePlanning,
		leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting)
	request := schemas.Escalation{
		EscalationID: "esc-declined", RunID: scenarioRunID, Kind: leaf.EscalationKindApprovalRequired,
		RequiredDecision: schemas.RequiredDecision{Gate: leaf.DecisionGatePlan},
		Context:          "approval requested",
	}
	parked, err := l0.RaiseEscalation(
		scenarioRunID, scenarioRunContent(), events, request, scenarioEscalationFile(), "dec-declined",
		string(scenarioPolicyRevision()),
	)
	if err != nil {
		t.Fatal(err)
	}
	events = append(events, parked.RunEvent)
	approver := scenarioApproverPerson(scenarioRequester)
	scope := scenarioPlanScope([]leaf.Digest{scenarioHoldoutDigest()})
	decision := scenarioPlanDecision(approver, scope)
	decision.DecisionID = "dec-declined"
	decision.Outcome = leaf.DecisionOutcomeRejected
	declined, err := l0.ResolveEscalationAndResume(l0.ResumeInput{
		RunID: scenarioRunID, RunContentDigest: scenarioRunContent(),
		EscalationContentDigest: scenarioEscalationFile(), DecisionContentDigest: scenarioPlanDecisionFile(),
		Escalation: request, Decision: decision,
		ExpectedScope: l0.ExpectedDecisionScope{
			RunID: scenarioRunID, Gate: leaf.DecisionGatePlan, Plan: scope,
		},
		Events: events, Now: releaseTime(),
	})
	if err != nil {
		t.Fatal(err)
	}
	events = append(events, declined.Events...)
	requireScenarioState(t, events, leaf.RunStateCancelled)
}

func testTerminalEscalation(t *testing.T) {
	events := scenarioStateEvents(t, scenarioRunContent(), leaf.RunStatePlanning)
	parked, err := l0.RaiseEscalation(
		scenarioRunID, scenarioRunContent(), events, interviewEscalation(), scenarioEscalationFile(),
		"dec-interview", string(scenarioPolicyRevision()),
	)
	if err != nil {
		t.Fatal(err)
	}
	events = append(events, parked.RunEvent)
	escalated, err := l0.EscalateUnresolvable(
		scenarioRunID, scenarioRunContent(), events, interviewEscalation(),
		l0.VerifiedUnresolvableCause{
			Kind: leaf.EscalationKindInterviewRequired, ContentDigest: scenarioEscalationFile(),
		},
		"dec-interview", string(scenarioPolicyRevision()),
	)
	if err != nil || escalated.RunEvent.Type != schemas.FactoryEventRunStateChanged {
		t.Fatalf("escalate: %+v, %v", escalated, err)
	}
	events = append(events, escalated.RunEvent)
	requireScenarioState(t, events, leaf.RunStateEscalated)
	if escalated.RunEvent.EscalationDigest.Value != scenarioEscalationFile() {
		t.Errorf("terminal row lost its escalation reference: %+v", escalated.RunEvent)
	}
}

func testUnrecoverableFailure(t *testing.T) {
	events := scenarioStateEvents(t, scenarioRunContent(), leaf.RunStatePlanning,
		leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting)
	events = scenarioTransition(t, events, leaf.RunStateFailed)
	requireScenarioState(t, events, leaf.RunStateFailed)
}

// testCodeWithoutCASFixture proves the fixture route stops at integrating. Stage 4 owns the
// production CAS acknowledgment gate.
func testCodeWithoutCASFixture(t *testing.T) {
	events := lifecycleCodeEvents(t, orchestratorFacts{})
	requireScenarioState(t, events, leaf.RunStateIntegrating)
	if slices.ContainsFunc(events, func(event schemas.FactoryEvent) bool {
		return event.RunState.IsSet() && event.RunState.Value == leaf.RunStateIntegrated
	}) {
		t.Error("the no-CAS route reached integrated")
	}
}

func testDeniedChildRelease(t *testing.T) {
	var policy schemas.Policy
	policy.Rules = []schemas.PolicyRule{{
		Namespace: leaf.PolicyNamespaceSecurity, Outcome: leaf.PolicyOutcomeAllow,
		Action: leaf.ActionKindExecute, Resource: "repo-1",
	}}
	policy.Integration = schemas.PolicyIntegration{RequiredChecks: []string{}}
	policy.DefaultOutcome = leaf.PolicyOutcomeDeny
	rev, err := l1.PolicyRevision(policy)
	if err != nil {
		t.Fatal(err)
	}
	policy.Digest = rev
	planDigest := leaf.Digest(strings.Repeat("a", 64))
	specDigest := leaf.Digest(strings.Repeat("b", 64))
	for name, change := range map[string]func(*l0.ChildStepFacts){
		"privileged":  func(f *l0.ChildStepFacts) { f.Privileged = true },
		"denied path": func(f *l0.ChildStepFacts) { f.RequestedPaths = []string{"src/b"} },
	} {
		t.Run(name, func(t *testing.T) {
			facts := l0.ChildStepFacts{
				ParentRunID: "run-parent", ParentPlanDigest: planDigest, ChildRequestID: "req-child",
				ChildSpecDigest: specDigest, WorkingBranchRef: "refs/heads/step-1",
				PolicyRevision: rev, Operation: leaf.ActionKindExecute, RequestedPaths: []string{"src/a"},
			}
			change(&facts)
			step := l0.ChildStepDispatch{
				Binding: schemas.ChildDecisionBinding{
					ParentRunID: "run-parent", ParentPlanDigest: planDigest, ChildRequestID: "req-child",
					ChildSpecDigest: specDigest, WorkingBranchRef: "refs/heads/step-1",
					PolicyRevision: rev, AllowedPaths: []string{"src/a"},
				},
				Facts: facts,
			}
			decision := l0.EvaluateDispatch(l0.DispatchRequest{
				Run: schemas.Run{
					RunID: "run-child", ParentRunID: schemas.Set(leaf.RunID("run-parent")),
					Deliverable: leaf.DeliverableCodeChange, RequestID: "req-child",
					WorkingBranch: "refs/heads/step-1", Repository: schemas.RunRepository{ID: "repo-1"},
				},
				Purpose:    l0.DispatchPurposeImplementer,
				ChildClass: l0.ChildDispatchPlanStep,
				ChildStep:  &step,
				Policy: l0.PolicyEvalInput{
					Authority: l0.VerifiedAuthority{
						ImmediatePrincipal: "agent:coder", TenantID: "tenant-1",
						ExpectedPolicyRevision: string(rev),
					},
					Action: leaf.ActionKindExecute, ResourceID: "repo-1", ResourceTenantID: "tenant-1",
					RegisteredActions: map[leaf.ActionKind]bool{leaf.ActionKindExecute: true},
					Policy:            policy, DecisionRef: "dec-1", Profile: l0.DeploymentProfileSolo,
					Gate: leaf.DecisionGateAction, RunRequester: "user-1",
				},
				Budget: l0.DispatchBudget{MaxSlots: 2},
			})
			if decision.Status == l0.DispatchAllowed {
				t.Fatalf("denied child step unexpectedly allowed: %+v", decision)
			}
		})
	}
}

func scenarioEnvelope(index int) l1.JournalEnvelope {
	scope := scenarioTarget
	return l1.JournalEnvelope{
		ID: "lifecycle-" + strconv.Itoa(index+1), TraceID: scenarioTrace, Actor: "factory", Target: &scope,
		Timestamp: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC).Add(time.Duration(index) * time.Second),
	}
}

func encodeLifecycleChain(
	t *testing.T, events []schemas.FactoryEvent,
) ([]l1.JournalActivity, []schemas.FactoryEvent) {
	t.Helper()
	records := make([]l1.JournalActivity, 0, len(events))
	decoded := make([]schemas.FactoryEvent, 0, len(events))
	prev := ""
	for index, event := range events {
		record, err := l1.EncodeFactoryJournalEvent(event, scenarioEnvelope(index), prev)
		if err != nil {
			t.Fatalf("encode %d: %v", index, err)
		}
		decodedEvent, err := schemas.DecodeFactoryEvent([]byte(record.Payload), schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("decode %d: %v", index, err)
		}
		records = append(records, record)
		decoded = append(decoded, decodedEvent)
		prev = record.RowHash
	}
	return records, decoded
}

func TestLifecycleReplay(t *testing.T) {
	events := lifecycleCodeEvents(t, orchestratorFacts{IntegrationCAS: true})
	records, decoded := encodeLifecycleChain(t, events)
	if len(decoded) != len(events) {
		t.Fatalf("decoded %d rows of %d", len(decoded), len(events))
	}
	decisionDigests := []leaf.Digest{}
	for index, event := range events {
		if decoded[index].Type != event.Type || records[index].ActionType != string(event.Type) {
			t.Errorf("row %d lost its type", index)
		}
		if decoded[index].Type == schemas.FactoryEventDecisionConsumed {
			decisionDigests = append(decisionDigests, decoded[index].ContentDigest)
		}
	}
	if !slices.Equal(decisionDigests, []leaf.Digest{scenarioPlanDecisionFile(), scenarioIntegrationFile()}) {
		t.Errorf("decision binding digests = %v, want the plan and integration digests", decisionDigests)
	}
	fixture := loadLifecycleFixture(t)
	if len(fixture.Rows) != len(records) {
		t.Fatalf("fixture has %d rows, want %d", len(fixture.Rows), len(records))
	}
	prev := ""
	for index, record := range records {
		row := fixture.Rows[index]
		if record.Payload != row.Payload || record.RowHash != row.RowHash ||
			record.ActionType != row.Action || record.TraceID != row.Trace {
			t.Errorf("row %d differs from the authored fixture", index)
		}
		if record.RowHash != l1.HashJournalRecord(prev, record) {
			t.Errorf("row %d hash does not match its fields", index)
		}
		prev = record.RowHash
	}
}

func TestLifecycleReplayRejectsChangedRow(t *testing.T) {
	events := lifecycleCodeEvents(t, orchestratorFacts{IntegrationCAS: true})
	records, _ := encodeLifecycleChain(t, events)
	fixture := loadLifecycleFixture(t)
	index := slices.IndexFunc(records, func(record l1.JournalActivity) bool {
		return strings.Contains(record.Payload, `"state":"executing"`)
	})
	if index < 1 {
		t.Fatal("the chain has no executing row")
	}
	changed := records[index]
	changed.Payload = strings.Replace(changed.Payload, `"state":"executing"`, `"state":"nope"`, 1)
	recomputed := l1.HashJournalRecord(records[index-1].RowHash, changed)
	if recomputed == fixture.Rows[index].RowHash {
		t.Error("a changed row kept the recorded hash")
	}
	if _, err := schemas.DecodeFactoryEvent([]byte(changed.Payload), schemas.DefaultLimits()); err == nil {
		t.Error("a changed row decoded as the recorded event")
	}
}

type lifecycleFixture struct {
	Rows []lifecycleFixtureRow `json:"rows"`
}

type lifecycleFixtureRow struct {
	Action  string `json:"action"`
	Trace   string `json:"trace"`
	Payload string `json:"payload"`
	RowHash string `json:"row_hash"`
}

func loadLifecycleFixture(t *testing.T) lifecycleFixture {
	t.Helper()
	raw, err := wireFiles.ReadFile(wireDir + "lifecycle.scenario.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture lifecycleFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}
