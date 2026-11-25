package l0

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	testEscalationID       leaf.EscalationID = "esc-1"
	testEscalationDigest   leaf.Digest       = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testDecisionFileDigest leaf.Digest       = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func testEscalation(kind leaf.EscalationKind) schemas.Escalation {
	return schemas.Escalation{
		EscalationID: testEscalationID, RunID: testRunID, Kind: kind, Context: "needs a decision",
		RequiredDecision: schemas.RequiredDecision{
			Gate: leaf.DecisionGateAction, DecisionID: schemas.Set(testDecisionID),
		},
	}
}

func executingRun() []schemas.FactoryEvent {
	return eventsFor(testRunID, leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting)
}

func parkedRun() []schemas.FactoryEvent {
	return append(executingRun(), runStateEvent(testRunID, leaf.RunStateParked))
}

func TestEscalationRaiseParksRunAndNamesRequiredDecision(t *testing.T) {
	cases := map[leaf.EscalationKind]schemas.SecurityOutcome{
		leaf.EscalationKindAccessDenied:     schemas.SecurityOutcomeDenied,
		leaf.EscalationKindTamperDetected:   schemas.SecurityOutcomeDenied,
		leaf.EscalationKindApprovalRequired: schemas.SecurityOutcomeApprovalRequired,
		leaf.EscalationKindOutcomeUnknown:   schemas.SecurityOutcomeUnknown,
	}
	raise := func(kind leaf.EscalationKind) (EscalationRaiseResult, error) {
		request := testEscalation(kind)
		return RaiseEscalation(testRunID, testDigest, executingRun(), request, testDecisionRef, testPolicyRev)
	}
	for kind, outcome := range cases {
		got, err := raise(kind)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		parked := got.RunEvent
		if parked.Type != schemas.FactoryEventRunStateChanged || parked.RunState.Value != leaf.RunStateParked ||
			parked.RecordID != string(testRunID) {
			t.Fatalf("%s: unexpected run event %+v", kind, got.RunEvent)
		}
		requireValidFactoryEvent(t, got.RunEvent)
		if got.Security == nil || got.Security.Outcome != outcome || got.Security.DecisionRef != testDecisionRef {
			t.Fatalf("%s: security event %+v", kind, got.Security)
		}
		requireValidSecurityEvent(t, *got.Security)
	}
	for _, kind := range []leaf.EscalationKind{
		leaf.EscalationKindBudgetExceeded, leaf.EscalationKindFixLimit, leaf.EscalationKindBlocked,
	} {
		got, err := raise(kind)
		if err != nil || got.Security != nil || got.RunEvent.RunState.Value != leaf.RunStateParked {
			t.Errorf("%s: got %+v %v", kind, got, err)
		}
	}
}

func TestEscalationRaiseRejectsInvalidRequests(t *testing.T) {
	raise := func(runID leaf.RunID, events []schemas.FactoryEvent, req schemas.Escalation) error {
		_, err := RaiseEscalation(runID, testDigest, events, req, testDecisionRef, testPolicyRev)
		return err
	}
	good := testEscalation(leaf.EscalationKindApprovalRequired)
	if err := raise(testRunID, executingRun(), good); err != nil {
		t.Fatalf("the base case: %v", err)
	}
	other := good
	other.RunID = "run-2"
	if err := raise(testRunID, executingRun(), other); !errors.Is(err, ErrEscalationMismatch) {
		t.Errorf("another run: got %v", err)
	}
	noGate := good
	noGate.RequiredDecision.Gate = ""
	if err := raise(testRunID, executingRun(), noGate); !errors.Is(err, ErrEscalationMismatch) {
		t.Errorf("no required gate: got %v", err)
	}
	noID := good
	noID.EscalationID = ""
	if err := raise(testRunID, executingRun(), noID); !errors.Is(err, ErrInvalidFactoryEventInput) {
		t.Errorf("no escalation id: got %v", err)
	}
	planning := eventsFor(testRunID, leaf.RunStatePlanning)
	if err := raise(testRunID, planning, good); !errors.Is(err, ErrIllegalRunTransition) {
		t.Errorf("a run that cannot park: got %v", err)
	}
	if err := raise(testRunID, parkedRun(), good); !errors.Is(err, ErrIllegalRunTransition) {
		t.Errorf("a parked run: got %v", err)
	}
}

func resumeInput(t *testing.T) ResumeInput {
	t.Helper()
	decision, expected := actionDecision()
	policy := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
	return ResumeInput{
		RunID: testRunID, RunContentDigest: testDigest, EscalationContentDigest: testEscalationDigest,
		DecisionContentDigest: testDecisionFileDigest, Escalation: testEscalation(leaf.EscalationKindApprovalRequired),
		Decision: decision, ExpectedScope: expected, Policy: policy, Events: parkedRun(),
		Now: grantNow(t, -time.Hour),
	}
}

func requireResumeEvents(t *testing.T, got ResumeResult, target leaf.RunState, outcome leaf.DecisionOutcome) {
	t.Helper()
	if got.Blocked || got.Security != nil || len(got.Events) != 3 {
		t.Fatalf("unexpected resume %+v", got)
	}
	wantTypes := []schemas.FactoryEventType{
		schemas.FactoryEventDecisionConsumed, schemas.FactoryEventEscalationResolved,
		schemas.FactoryEventRunStateChanged,
	}
	for i, event := range got.Events {
		if event.Type != wantTypes[i] {
			t.Fatalf("event %d: got %q, want %q", i, event.Type, wantTypes[i])
		}
		requireValidFactoryEvent(t, event)
	}
	if got.Events[0].RecordID != string(testDecisionID) || got.Events[0].ContentDigest != testDecisionFileDigest {
		t.Errorf("decision consumed event %+v", got.Events[0])
	}
	resolved := got.Events[1]
	if resolved.RecordID != string(testEscalationID) || resolved.ContentDigest != testEscalationDigest ||
		resolved.Outcome.Value != outcome || resolved.ResolvedBy.Value != "user-1" {
		t.Errorf("escalation resolved event %+v", resolved)
	}
	if got.Events[2].RunState.Value != target || got.Events[2].ContentDigest != testDigest {
		t.Errorf("run event %+v", got.Events[2])
	}
}

func TestEscalationResumeWithCurrentBindingsSucceeds(t *testing.T) {
	input := resumeInput(t)
	got, err := ResolveEscalationAndResume(input)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	requireResumeEvents(t, got, leaf.RunStateExecuting, leaf.DecisionOutcomeApproved)
	state, err := FoldRunState(testRunID, append(slices.Clone(input.Events), got.Events[2]))
	if err != nil || state != leaf.RunStateExecuting {
		t.Fatalf("the run after the resume: %s %v", state, err)
	}

	grant, expected := testGrant()
	input.Grant = &GrantBinding{Grant: grant, Expected: expected}
	input.Events = append(parkedRun(), grantEvent(testGrantID, leaf.ApprovalGrantApproved))
	if got, err := ResolveEscalationAndResume(input); err != nil || got.Blocked {
		t.Fatalf("with an approved grant: got %+v %v", got, err)
	}
	asked := resumeInput(t)
	asked.Policy.Policy = testPolicy(rule(leaf.PolicyNamespaceSecurity, leaf.PolicyOutcomeAsk, "*"))
	if got, err := ResolveEscalationAndResume(asked); err != nil || got.Blocked || len(got.Events) != 3 {
		t.Fatalf("an ask rule that the decision of a person answers: got %+v %v", got, err)
	}
}

func TestEscalationResumeBlocksOnStaleRevokedOrTamperedAuthority(t *testing.T) {
	grant, expected := testGrant()
	approved := grantEvent(testGrantID, leaf.ApprovalGrantApproved)
	cases := map[string]func(*ResumeInput){
		"stale generation": func(in *ResumeInput) { in.Policy.Authority.ObservedResourceGeneration = 9 },
		"tampered envelope": func(in *ResumeInput) {
			in.Policy.Authority.RawAuthorityEnvelope = []byte(`{"schema_version":1,"binding_id":"binding-1"}`)
		},
		"cross tenant": func(in *ResumeInput) { in.Policy.ResourceTenantID = "tenant-2" },
		"policy now denies": func(in *ResumeInput) {
			in.Policy.Policy = testPolicy(rule(leaf.PolicyNamespaceSecurity, leaf.PolicyOutcomeDeny, "*"))
		},
		"policy now asks": func(in *ResumeInput) {
			in.Policy.Policy = testPolicy(rule(leaf.PolicyNamespaceSecurity, leaf.PolicyOutcomeAsk, "*"))
			in.Decision.Approver = schemas.DecisionApprover{Kind: schemas.ApproverKindPolicy, SubjectID: "bot"}
		},
		"revoked grant": func(in *ResumeInput) {
			in.Grant = &GrantBinding{Grant: grant, Expected: expected}
			in.Events = append(parkedRun(), approved, grantEvent(testGrantID, leaf.ApprovalGrantRevoked))
		},
		"expired grant": func(in *ResumeInput) {
			in.Grant = &GrantBinding{Grant: grant, Expected: expected}
			in.Events = append(parkedRun(), approved)
			in.Now = grantNow(t, time.Minute)
		},
		"pending grant": func(in *ResumeInput) { in.Grant = &GrantBinding{Grant: grant, Expected: expected} },
		"consumed grant": func(in *ResumeInput) {
			in.Grant = &GrantBinding{Grant: grant, Expected: expected}
			in.Events = append(parkedRun(), approved, grantEvent(testGrantID, leaf.ApprovalGrantConsumed))
		},
		"grant of another scope": func(in *ResumeInput) {
			other := expected
			other.ResourceID = "res-2"
			in.Grant = &GrantBinding{Grant: grant, Expected: other}
			in.Events = append(parkedRun(), approved)
		},
	}
	for name, change := range cases {
		input := resumeInput(t)
		change(&input)
		got, err := ResolveEscalationAndResume(input)
		if err != nil {
			t.Errorf("%s: a blocked resume is a result, got the error %v", name, err)
			continue
		}
		if !got.Blocked || len(got.Events) != 0 || got.Security == nil {
			t.Errorf("%s: got %+v", name, got)
			continue
		}
		if got.Security.Outcome == schemas.SecurityOutcomeApproved {
			t.Errorf("%s: a blocked resume carries an approved event", name)
		}
		requireValidSecurityEvent(t, *got.Security)
	}
}

func TestEscalationDeclineCancelsRun(t *testing.T) {
	input := resumeInput(t)
	input.Decision.Outcome = leaf.DecisionOutcomeRejected
	input.Policy.Authority.RawAuthorityEnvelope = nil
	got, err := ResolveEscalationAndResume(input)
	if err != nil {
		t.Fatalf("decline: %v", err)
	}
	requireResumeEvents(t, got, leaf.RunStateCancelled, leaf.DecisionOutcomeRejected)
	state, err := FoldRunState(testRunID, append(slices.Clone(input.Events), got.Events[2]))
	if err != nil || state != leaf.RunStateCancelled {
		t.Fatalf("the run after the decline: %s %v", state, err)
	}
}

func TestEscalationResumeRejectsInconsistentInputs(t *testing.T) {
	cases := map[string]struct {
		change func(*ResumeInput)
		want   error
	}{
		"another run": {func(in *ResumeInput) { in.Escalation.RunID = "run-2" }, ErrEscalationMismatch},
		"another gate": {func(in *ResumeInput) {
			in.Escalation.RequiredDecision.Gate = leaf.DecisionGatePlan
		}, ErrEscalationMismatch},
		"another decision": {func(in *ResumeInput) {
			in.Escalation.RequiredDecision.DecisionID = schemas.Set(leaf.DecisionID("dec-2"))
		}, ErrEscalationMismatch},
		"decision scope": {func(in *ResumeInput) {
			scope := schemas.ActionScope{
				Action: "git_write", ResourceID: "res-9", OperationID: "op-1", ArgumentsDigest: testDigest,
			}
			in.ExpectedScope.Action = &scope
		}, ErrDecisionScopeMismatch},
		"consumed decision": {func(in *ResumeInput) {
			in.Events = append(in.Events, schemas.FactoryEvent{
				Version: 1, Type: schemas.FactoryEventDecisionConsumed, RecordID: string(testDecisionID),
				ContentDigest: testDigest,
			})
		}, ErrDecisionAlreadyConsumed},
		"resolved escalation": {func(in *ResumeInput) {
			in.Events = append(in.Events, schemas.FactoryEvent{
				Version: 1, Type: schemas.FactoryEventEscalationResolved, RecordID: string(testEscalationID),
				ContentDigest: testDigest, Outcome: schemas.Set(leaf.DecisionOutcomeRejected),
				ResolvedBy: schemas.Set(leaf.SubjectID("u")),
			})
		}, ErrEscalationResolved},
		"running run": {func(in *ResumeInput) { in.Events = executingRun() }, ErrIllegalRunTransition},
		"amendment": {func(in *ResumeInput) {
			in.Decision.Outcome = leaf.DecisionOutcomeAmendmentRequested
		}, ErrDecisionNotResolvable},
		"no decision": {func(in *ResumeInput) { in.Decision = schemas.Decision{} }, ErrMissingDecision},
	}
	for name, tc := range cases {
		input := resumeInput(t)
		tc.change(&input)
		if got, err := ResolveEscalationAndResume(input); !errors.Is(err, tc.want) || len(got.Events) != 0 {
			t.Errorf("%s: got %+v %v, want %v", name, got, err, tc.want)
		}
	}
}

func TestEscalationResumeRejectsInvalidIDAndEmptyApprover(t *testing.T) {
	noID := resumeInput(t)
	noID.Decision.Outcome = leaf.DecisionOutcomeRejected
	noID.Escalation.EscalationID = ""
	if got, err := ResolveEscalationAndResume(noID); !errors.Is(err, ErrInvalidFactoryEventInput) ||
		len(got.Events) != 0 {
		t.Errorf("empty escalation id: got %+v %v", got, err)
	}

	noApprover := resumeInput(t)
	noApprover.Decision.Outcome = leaf.DecisionOutcomeRejected
	noApprover.Decision.Approver.SubjectID = ""
	if got, err := ResolveEscalationAndResume(noApprover); !errors.Is(err, ErrInvalidFactoryEventInput) ||
		len(got.Events) != 0 {
		t.Errorf("empty approver subject on rejection: got %+v %v", got, err)
	}
}

func TestEscalationResumeRejectsDecisionOfAnotherRun(t *testing.T) {
	const otherRun leaf.RunID = "run-other"
	parked := func(runID leaf.RunID) []schemas.FactoryEvent {
		states := []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting, leaf.RunStateParked,
		}
		return eventsFor(runID, states...)
	}

	foreign := resumeInput(t)
	foreign.RunID = otherRun
	foreign.Escalation.RunID = otherRun
	foreign.Events = parked(otherRun)
	if got, err := ResolveEscalationAndResume(foreign); !errors.Is(err, ErrEscalationMismatch) ||
		len(got.Events) != 0 || got.Blocked {
		t.Errorf("a decision of another run: got %+v %v", got, err)
	}

	scope := resumeInput(t)
	scope.ExpectedScope.RunID = otherRun
	if got, err := ResolveEscalationAndResume(scope); !errors.Is(err, ErrDecisionScopeMismatch) ||
		len(got.Events) != 0 {
		t.Errorf("an expected scope of another run: got %+v %v", got, err)
	}

	own := resumeInput(t)
	own.RunID = testRunID
	if got, err := ResolveEscalationAndResume(own); err != nil || len(got.Events) != 3 {
		t.Errorf("the base case: got %+v %v", got, err)
	}
}

func TestEscalationRaiseRejectsUnknownKind(t *testing.T) {
	for _, kind := range []leaf.EscalationKind{"", "bogus_kind"} {
		request := testEscalation(kind)
		got, err := RaiseEscalation(testRunID, testDigest, executingRun(), request, testDecisionRef, testPolicyRev)
		if !errors.Is(err, ErrInvalidFactoryEventInput) || got.Security != nil || got.RunEvent.Type != "" {
			t.Errorf("kind %q: got %+v %v", kind, got, err)
		}
	}
}

func TestEscalationResumeRejectsEmptyEscalationDigest(t *testing.T) {
	in := resumeInput(t)
	in.EscalationContentDigest = ""
	if got, err := ResolveEscalationAndResume(in); !errors.Is(err, ErrInvalidFactoryEventInput) ||
		len(got.Events) != 0 {
		t.Errorf("empty escalation content digest: got %+v %v", got, err)
	}
}
