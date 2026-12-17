package l0

import (
	"errors"
	"fmt"
	"slices"
	"time"

	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
	"github.com/dostark/exaix-go/internal/verified/decision/DecisionImpl"
	"github.com/dostark/exaix-go/internal/verified/decision/DecisionModel"
)

// Errors of the decision and approval grant folds.
var (
	ErrMissingDecision         = errors.New("no decision: the absence of a decision is never consent")
	ErrDecisionNotApproved     = errors.New("decision outcome is not approved")
	ErrDecisionScopeMismatch   = errors.New("decision does not match the expected scope")
	ErrDecisionAlreadyConsumed = errors.New("decision is already consumed")
	ErrGrantNotApproved        = errors.New("approval grant is not approved")
	ErrGrantConsumed           = errors.New("approval grant is already consumed")
	ErrGrantRevoked            = errors.New("approval grant is revoked")
	ErrGrantExpired            = errors.New("approval grant is expired")
	ErrGrantScopeMismatch      = errors.New("approval grant does not match the expected scope")
	ErrIllegalGrantTransition  = errors.New("illegal approval grant transition")
)

// ExpectedDecisionScope is what the caller needs a decision to bind. The scope field that matches Gate must be set.
type ExpectedDecisionScope struct {
	RunID       leaf.RunID
	Gate        leaf.DecisionGate
	Plan        *schemas.PlanScope
	Action      *schemas.ActionScope
	Integration *schemas.IntegrationScope
}

func matchesVerifiedHuman(approver, person schemas.DecisionApprover) bool {
	if person.Kind != schemas.ApproverKindPerson || person != approver {
		return false
	}
	if _, err := leaf.ParseSubjectID(string(person.SubjectID)); err != nil {
		return false
	}
	if person.TenantID.IsAbsent() {
		return true
	}
	_, err := leaf.ParseTenantID(string(person.TenantID.Value))
	return person.TenantID.IsSet() && err == nil
}

func dafnyGate(gate leaf.DecisionGate) (DecisionModel.Gate, bool) {
	switch gate {
	case leaf.DecisionGatePlan:
		return DecisionModel.Companion_Gate_.Create_GatePlan_(), true
	case leaf.DecisionGateAction:
		return DecisionModel.Companion_Gate_.Create_GateAction_(), true
	case leaf.DecisionGateIntegration:
		return DecisionModel.Companion_Gate_.Create_GateIntegration_(), true
	}
	return DecisionModel.Gate{}, false
}

func dafnyDigestSet(field string, digests []leaf.Digest) (_dafny.Set, error) {
	converted := make([]any, 0, len(digests))
	for _, digest := range digests {
		text, err := dafnyText(field, string(digest))
		if err != nil {
			return _dafny.SetOf(), err
		}
		converted = append(converted, text)
	}
	return _dafny.SetOf(converted...), nil
}

func dafnyPlanScope(scope schemas.PlanScope) (DecisionModel.PlanScope, error) {
	planDigest, err := dafnyText("plan digest", string(scope.PlanDigest))
	if err != nil {
		return DecisionModel.PlanScope{}, err
	}
	criteria, err := dafnyDigestSet("criteria digest", scope.CriteriaDigests)
	if err != nil {
		return DecisionModel.PlanScope{}, err
	}
	holdouts, err := dafnyDigestSet("holdout digest", scope.HoldoutDigests)
	if err != nil {
		return DecisionModel.PlanScope{}, err
	}
	return DecisionModel.Companion_PlanScope_.Create_PlanScope_(
		planDigest, criteria, holdouts, scope.ValidateHoldoutDigests() == nil,
	), nil
}

func dafnyActionScope(scope schemas.ActionScope) (DecisionModel.ActionScope, error) {
	action, err := dafnyText("action", string(scope.Action))
	if err != nil {
		return DecisionModel.ActionScope{}, err
	}
	resourceID, err := dafnyText("resource ID", string(scope.ResourceID))
	if err != nil {
		return DecisionModel.ActionScope{}, err
	}
	operationID, err := dafnyText("operation ID", string(scope.OperationID))
	if err != nil {
		return DecisionModel.ActionScope{}, err
	}
	argumentsDigest, err := dafnyText("arguments digest", string(scope.ArgumentsDigest))
	if err != nil {
		return DecisionModel.ActionScope{}, err
	}
	return DecisionModel.Companion_ActionScope_.Create_ActionScope_(
		action, resourceID, operationID, argumentsDigest,
	), nil
}

func dafnyIntegrationScope(scope schemas.IntegrationScope) (DecisionModel.IntegrationScope, error) {
	repositoryID, err := dafnyText("repository ID", string(scope.RepositoryID))
	if err != nil {
		return DecisionModel.IntegrationScope{}, err
	}
	targetRef, err := dafnyText("target ref", scope.TargetRef)
	if err != nil {
		return DecisionModel.IntegrationScope{}, err
	}
	baseRevision, err := dafnyText("base revision", scope.BaseRevision)
	if err != nil {
		return DecisionModel.IntegrationScope{}, err
	}
	candidateTree, err := dafnyText("candidate tree", scope.CandidateTree)
	if err != nil {
		return DecisionModel.IntegrationScope{}, err
	}
	return DecisionModel.Companion_IntegrationScope_.Create_IntegrationScope_(
		repositoryID, targetRef, baseRevision, candidateTree,
	), nil
}

func dafnyDecisionScope(decision schemas.Decision) (DecisionModel.DecisionScope, error) {
	switch decision.Gate {
	case leaf.DecisionGatePlan:
		scope := schemas.PlanScope{}
		present := decision.Scope.Plan.IsSet()
		if present {
			scope = decision.Scope.Plan.Value
		}
		encoded, err := dafnyPlanScope(scope)
		if err != nil {
			return DecisionModel.DecisionScope{}, err
		}
		return DecisionModel.Companion_DecisionScope_.Create_DecisionScope_(
			present, encoded, DecisionModel.ActionScope{}, DecisionModel.IntegrationScope{},
		), nil
	case leaf.DecisionGateAction:
		scope := schemas.ActionScope{}
		present := decision.Scope.Action.IsSet()
		if present {
			scope = decision.Scope.Action.Value
		}
		encoded, err := dafnyActionScope(scope)
		if err != nil {
			return DecisionModel.DecisionScope{}, err
		}
		return DecisionModel.Companion_DecisionScope_.Create_DecisionScope_(
			present, DecisionModel.PlanScope{}, encoded, DecisionModel.IntegrationScope{},
		), nil
	case leaf.DecisionGateIntegration:
		scope := schemas.IntegrationScope{}
		present := decision.Scope.Integration.IsSet()
		if present {
			scope = decision.Scope.Integration.Value
		}
		encoded, err := dafnyIntegrationScope(scope)
		if err != nil {
			return DecisionModel.DecisionScope{}, err
		}
		return DecisionModel.Companion_DecisionScope_.Create_DecisionScope_(
			present, DecisionModel.PlanScope{}, DecisionModel.ActionScope{}, encoded,
		), nil
	}
	return DecisionModel.DecisionScope{}, ErrDecisionScopeMismatch
}

func dafnyExpectedScope(expected ExpectedDecisionScope) (DecisionModel.DecisionScope, error) {
	switch expected.Gate {
	case leaf.DecisionGatePlan:
		present := expected.Plan != nil
		scope := schemas.PlanScope{}
		if present {
			scope = *expected.Plan
		}
		encoded, err := dafnyPlanScope(scope)
		if err != nil {
			return DecisionModel.DecisionScope{}, err
		}
		return DecisionModel.Companion_DecisionScope_.Create_DecisionScope_(
			present, encoded, DecisionModel.ActionScope{}, DecisionModel.IntegrationScope{},
		), nil
	case leaf.DecisionGateAction:
		present := expected.Action != nil
		scope := schemas.ActionScope{}
		if present {
			scope = *expected.Action
		}
		encoded, err := dafnyActionScope(scope)
		if err != nil {
			return DecisionModel.DecisionScope{}, err
		}
		return DecisionModel.Companion_DecisionScope_.Create_DecisionScope_(
			present, DecisionModel.PlanScope{}, encoded, DecisionModel.IntegrationScope{},
		), nil
	case leaf.DecisionGateIntegration:
		present := expected.Integration != nil
		scope := schemas.IntegrationScope{}
		if present {
			scope = *expected.Integration
		}
		encoded, err := dafnyIntegrationScope(scope)
		if err != nil {
			return DecisionModel.DecisionScope{}, err
		}
		return DecisionModel.Companion_DecisionScope_.Create_DecisionScope_(
			present, DecisionModel.PlanScope{}, DecisionModel.ActionScope{}, encoded,
		), nil
	}
	return DecisionModel.DecisionScope{}, ErrDecisionScopeMismatch
}

func wasDecisionConsumed(id leaf.DecisionID, events []schemas.FactoryEvent) bool {
	return slices.ContainsFunc(events, func(event schemas.FactoryEvent) bool {
		return event.Type == schemas.FactoryEventDecisionConsumed && event.RecordID == string(id)
	})
}

// ConsumeDecision spends a decision once. It requires an approved outcome, the expected run and gate, and an
// exact match of the gate scope. The prior events of the journal say whether the decision is already consumed.
// Stage 4 enforces the single use atomically inside one journal write.
func ConsumeDecision(
	decision schemas.Decision, contentDigest leaf.Digest, expected ExpectedDecisionScope,
	priorEvents []schemas.FactoryEvent,
) (schemas.FactoryEvent, error) {
	if decision.Outcome != leaf.DecisionOutcomeApproved {
		if decision.DecisionID == "" {
			return schemas.FactoryEvent{}, ErrMissingDecision
		}
		return schemas.FactoryEvent{}, ErrDecisionNotApproved
	}
	return consumeDecision(decision, contentDigest, expected, priorEvents)
}

// consumeDecision spends a decision of any outcome. The resolution of an escalation uses it for a rejection too.
func consumeDecision(
	decision schemas.Decision, contentDigest leaf.Digest, expected ExpectedDecisionScope,
	priorEvents []schemas.FactoryEvent,
) (schemas.FactoryEvent, error) {
	if decision.DecisionID == "" {
		return schemas.FactoryEvent{}, ErrMissingDecision
	}
	if _, err := leaf.ParseDigest(string(contentDigest)); err != nil {
		return schemas.FactoryEvent{}, invalidInput("content digest: %v", err)
	}
	decisionID, err := dafnyText("decision ID", string(decision.DecisionID))
	if err != nil {
		return schemas.FactoryEvent{}, err
	}
	decisionRun, err := dafnyText("decision run ID", string(decision.RunID))
	if err != nil {
		return schemas.FactoryEvent{}, err
	}
	expectedRun, err := dafnyText("expected run ID", string(expected.RunID))
	if err != nil {
		return schemas.FactoryEvent{}, err
	}
	decisionGate, ok := dafnyGate(decision.Gate)
	if !ok {
		return schemas.FactoryEvent{}, ErrDecisionScopeMismatch
	}
	expectedGate, ok := dafnyGate(expected.Gate)
	if !ok {
		return schemas.FactoryEvent{}, ErrDecisionScopeMismatch
	}
	decisionScope, err := dafnyDecisionScope(decision)
	if err != nil {
		return schemas.FactoryEvent{}, err
	}
	expectedScope, err := dafnyExpectedScope(expected)
	if err != nil {
		return schemas.FactoryEvent{}, err
	}
	result := DecisionImpl.Companion_Default___.Consume(
		wasDecisionConsumed(decision.DecisionID, priorEvents),
		decisionID,
		decisionRun,
		expectedRun,
		decisionGate,
		expectedGate,
		decisionScope,
		expectedScope,
	)
	if result.Is_ConsumeAllowed() {
		return schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventDecisionConsumed, RecordID: string(decision.DecisionID),
			ContentDigest: contentDigest,
		}, nil
	}
	if result.Is_AlreadyConsumed() {
		return schemas.FactoryEvent{}, ErrDecisionAlreadyConsumed
	}
	return schemas.FactoryEvent{}, ErrDecisionScopeMismatch
}

// ExpectedGrantScope is what the caller needs an approval grant to bind.
type ExpectedGrantScope struct {
	OperationID    leaf.OperationID
	TenantID       leaf.TenantID
	ResourceID     leaf.ResourceID
	PolicyRevision string
	ContentDigest  leaf.Digest
}

func isLegalGrantMove(from, to leaf.ApprovalGrantState) bool {
	return slices.Contains(schemas.ApprovalGrantStateTransitions(), schemas.ApprovalGrantTransition{From: from, To: to})
}

// FoldApprovalGrant returns the state of a grant after its state changed events, starting from pending.
// A pending or approved grant is expired when now is not before its end.
func FoldApprovalGrant(
	grant schemas.ApprovalGrant, priorEvents []schemas.FactoryEvent, now time.Time,
) (leaf.ApprovalGrantState, error) {
	if _, err := leaf.ParseGrantID(string(grant.GrantID)); err != nil {
		return "", invalidInput("%v", err)
	}
	if now.IsZero() {
		return "", invalidInput("clock time must not be zero")
	}
	expiresAt, err := time.Parse(time.RFC3339, grant.ExpiresAt)
	if err != nil {
		return "", invalidInput("grant expiry: %v", err)
	}
	state := leaf.ApprovalGrantPending
	for _, event := range priorEvents {
		if event.Type != schemas.FactoryEventGrantStateChanged || event.RecordID != string(grant.GrantID) {
			continue
		}
		if !event.GrantState.IsSet() {
			return "", invalidInput("grant event of %q has no state", grant.GrantID)
		}
		if !isLegalGrantMove(state, event.GrantState.Value) {
			return "", fmt.Errorf("%w: %q to %q", ErrIllegalGrantTransition, state, event.GrantState.Value)
		}
		state = event.GrantState.Value
	}
	if !now.Before(expiresAt) && (state == leaf.ApprovalGrantPending || state == leaf.ApprovalGrantApproved) {
		return leaf.ApprovalGrantExpired, nil
	}
	return state, nil
}

func grantStateError(state leaf.ApprovalGrantState) error {
	switch state {
	case leaf.ApprovalGrantConsumed:
		return ErrGrantConsumed
	case leaf.ApprovalGrantRevoked:
		return ErrGrantRevoked
	case leaf.ApprovalGrantExpired:
		return ErrGrantExpired
	case leaf.ApprovalGrantPending, leaf.ApprovalGrantApproved:
	}
	return ErrGrantNotApproved
}

func validateGrantScope(grant schemas.ApprovalGrant, expected ExpectedGrantScope) error {
	if _, err := leaf.ParseDigest(string(grant.ContentDigest)); err != nil {
		return invalidInput("grant content digest: %v", err)
	}
	if expected.OperationID == "" || expected.TenantID == "" || expected.ResourceID == "" ||
		expected.PolicyRevision == "" || expected.ContentDigest == "" {
		return invalidInput("expected grant scope has an empty field")
	}
	return nil
}

// checkGrantUsable checks that a grant is approved, unexpired, unrevoked and unconsumed, and that it binds the
// expected scope. It changes nothing.
func checkGrantUsable(
	grant schemas.ApprovalGrant, expected ExpectedGrantScope, priorEvents []schemas.FactoryEvent, now time.Time,
) error {
	if err := validateGrantScope(grant, expected); err != nil {
		return err
	}
	state, err := FoldApprovalGrant(grant, priorEvents, now)
	if err != nil {
		return err
	}
	if state != leaf.ApprovalGrantApproved {
		return grantStateError(state)
	}
	if grant.OperationID != expected.OperationID || grant.TenantID != expected.TenantID ||
		grant.ResourceID != expected.ResourceID || grant.PolicyRevision != expected.PolicyRevision ||
		grant.ContentDigest != expected.ContentDigest {
		return ErrGrantScopeMismatch
	}
	return nil
}

// ConsumeApprovalGrant spends an approved grant once. The grant must be unexpired, unrevoked and unconsumed,
// and it must bind the expected operation, tenant, resource, policy revision and content digest.
func ConsumeApprovalGrant(
	grant schemas.ApprovalGrant, expected ExpectedGrantScope, priorEvents []schemas.FactoryEvent, now time.Time,
) (schemas.FactoryEvent, error) {
	if err := checkGrantUsable(grant, expected, priorEvents, now); err != nil {
		return schemas.FactoryEvent{}, err
	}
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventGrantStateChanged, RecordID: string(grant.GrantID),
		ContentDigest: grant.ContentDigest, GrantState: schemas.Set(leaf.ApprovalGrantConsumed),
	}, nil
}
