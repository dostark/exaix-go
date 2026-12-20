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
	OperationID      leaf.OperationID
	TenantID         leaf.TenantID
	ResourceID       leaf.ResourceID
	PolicyRevision   string
	ContentDigest    leaf.Digest
	PlanDigest       leaf.Digest
	ValidationDigest leaf.Digest
	RepositoryID     leaf.ResourceID
	PortalGeneration uint64
	BaseRevision     string
}

func dafnyGrantState(state leaf.ApprovalGrantState) (DecisionModel.GrantState, bool) {
	switch state {
	case leaf.ApprovalGrantPending:
		return DecisionModel.Companion_GrantState_.Create_GrantPending_(), true
	case leaf.ApprovalGrantApproved:
		return DecisionModel.Companion_GrantState_.Create_GrantApproved_(), true
	case leaf.ApprovalGrantConsumed:
		return DecisionModel.Companion_GrantState_.Create_GrantConsumed_(), true
	case leaf.ApprovalGrantRevoked:
		return DecisionModel.Companion_GrantState_.Create_GrantRevoked_(), true
	case leaf.ApprovalGrantExpired:
		return DecisionModel.Companion_GrantState_.Create_GrantExpired_(), true
	}
	return DecisionModel.GrantState{}, false
}

func leafGrantState(state DecisionModel.GrantState) (leaf.ApprovalGrantState, bool) {
	switch {
	case state.Is_GrantPending():
		return leaf.ApprovalGrantPending, true
	case state.Is_GrantApproved():
		return leaf.ApprovalGrantApproved, true
	case state.Is_GrantConsumed():
		return leaf.ApprovalGrantConsumed, true
	case state.Is_GrantRevoked():
		return leaf.ApprovalGrantRevoked, true
	case state.Is_GrantExpired():
		return leaf.ApprovalGrantExpired, true
	}
	return "", false
}

func encodeGrantEvents(
	grantID leaf.GrantID, priorEvents []schemas.FactoryEvent,
) (events []any, rawValues []string) {
	events = make([]any, 0, len(priorEvents))
	rawValues = make([]string, 0, len(priorEvents))
	for _, event := range priorEvents {
		if event.Type != schemas.FactoryEventGrantStateChanged || event.RecordID != string(grantID) {
			continue
		}
		if !event.GrantState.IsSet() {
			events = append(events, DecisionModel.Companion_GrantEvent_.Create_GrantUnset_())
			rawValues = append(rawValues, "")
			continue
		}
		rawValues = append(rawValues, string(event.GrantState.Value))
		if state, ok := dafnyGrantState(event.GrantState.Value); ok {
			events = append(events, DecisionModel.Companion_GrantEvent_.Create_GrantStateValue_(state))
		} else {
			events = append(events, DecisionModel.Companion_GrantEvent_.Create_GrantUnknown_())
		}
	}
	return events, rawValues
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
	events, rawValues := encodeGrantEvents(grant.GrantID, priorEvents)
	result := DecisionImpl.Companion_Default___.FoldGrant(_dafny.SeqOf(events...), !now.Before(expiresAt))
	if result.Is_GrantFoldOk() {
		state, ok := leafGrantState(result.Dtor_state())
		if !ok {
			return "", invalidInput("unexpected grant state representation")
		}
		return state, nil
	}
	if result.Is_GrantMissingState() {
		return "", invalidInput("grant event of %q has no state", grant.GrantID)
	}
	if !result.Is_GrantIllegalMove() {
		return "", invalidInput("unexpected grant fold result")
	}
	index := result.Dtor_index().Int()
	if index < 0 || index >= len(rawValues) {
		return "", invalidInput("grant event index is out of range")
	}
	fromState, ok := leafGrantState(result.Dtor_fromState())
	if !ok {
		return "", invalidInput("unexpected grant state representation")
	}
	return "", fmt.Errorf("%w: %q to %q", ErrIllegalGrantTransition, fromState, rawValues[index])
}

func validateGrantScope(grant schemas.ApprovalGrant, expected ExpectedGrantScope) error {
	if _, err := leaf.ParseDigest(string(grant.ContentDigest)); err != nil {
		return invalidInput("grant content digest: %v", err)
	}
	if hasEmptyOriginalExpectedScope(expected) {
		return invalidInput("expected grant scope has an empty field")
	}
	if legacyExpectedGrantScope(expected) {
		return nil
	}
	return validateExtendedExpectedScope(expected)
}

func hasEmptyOriginalExpectedScope(expected ExpectedGrantScope) bool {
	return expected.OperationID == "" || expected.TenantID == "" || expected.ResourceID == "" ||
		expected.PolicyRevision == "" || expected.ContentDigest == ""
}

func validateExtendedExpectedScope(expected ExpectedGrantScope) error {
	if !extendedScopeComplete(
		expected.PlanDigest, expected.ValidationDigest, expected.RepositoryID,
		expected.PortalGeneration, expected.BaseRevision,
	) {
		return invalidInput("expected grant scope has a partial extended field set")
	}
	if _, err := leaf.ParseDigest(string(expected.PlanDigest)); err != nil {
		return invalidInput("expected plan digest: %v", err)
	}
	if _, err := leaf.ParseDigest(string(expected.ValidationDigest)); err != nil {
		return invalidInput("expected validation digest: %v", err)
	}
	if _, err := leaf.ParseResourceID(string(expected.RepositoryID)); err != nil {
		return invalidInput("expected repository ID: %v", err)
	}
	if _, err := dafnyText("expected repository ID", string(expected.RepositoryID)); err != nil {
		return err
	}
	if _, err := dafnyText("expected base revision", expected.BaseRevision); err != nil {
		return err
	}
	return nil
}

func legacyExpectedGrantScope(expected ExpectedGrantScope) bool {
	return extendedScopeEmpty(
		expected.PlanDigest, expected.ValidationDigest, expected.RepositoryID,
		expected.PortalGeneration, expected.BaseRevision,
	)
}

func extendedScopeEmpty(
	planDigest, validationDigest leaf.Digest, repositoryID leaf.ResourceID, generation uint64, baseRevision string,
) bool {
	if planDigest != "" || validationDigest != "" || repositoryID != "" || baseRevision != "" {
		return false
	}
	return generation == 0
}

func extendedScopeComplete(
	planDigest, validationDigest leaf.Digest, repositoryID leaf.ResourceID, generation uint64, baseRevision string,
) bool {
	return planDigest != "" && validationDigest != "" && repositoryID != "" &&
		generation != 0 && baseRevision != ""
}

func checkExtendedGrantScope(grant schemas.ApprovalGrant, expected ExpectedGrantScope) error {
	grantEmpty := extendedScopeEmpty(
		grant.PlanDigest, grant.ValidationDigest, grant.RepositoryID, grant.PortalGeneration, grant.BaseRevision,
	)
	if legacyExpectedGrantScope(expected) {
		if grantEmpty {
			return nil
		}
		return ErrGrantScopeMismatch
	}
	if grantEmpty {
		return ErrGrantScopeMismatch
	}
	if grant.PlanDigest != expected.PlanDigest || grant.ValidationDigest != expected.ValidationDigest ||
		grant.RepositoryID != expected.RepositoryID || grant.PortalGeneration != expected.PortalGeneration ||
		grant.BaseRevision != expected.BaseRevision {
		return ErrGrantScopeMismatch
	}
	return nil
}

func dafnyGrantScope(
	operationID leaf.OperationID, tenantID leaf.TenantID, resourceID leaf.ResourceID,
	policyRevision string, contentDigest leaf.Digest,
) (DecisionModel.GrantScope, error) {
	operation, err := dafnyText("operation ID", string(operationID))
	if err != nil {
		return DecisionModel.GrantScope{}, err
	}
	tenant, err := dafnyText("tenant ID", string(tenantID))
	if err != nil {
		return DecisionModel.GrantScope{}, err
	}
	resource, err := dafnyText("resource ID", string(resourceID))
	if err != nil {
		return DecisionModel.GrantScope{}, err
	}
	revision, err := dafnyText("policy revision", policyRevision)
	if err != nil {
		return DecisionModel.GrantScope{}, err
	}
	digest, err := dafnyText("content digest", string(contentDigest))
	if err != nil {
		return DecisionModel.GrantScope{}, err
	}
	return DecisionModel.Companion_GrantScope_.Create_GrantScope_(
		operation, tenant, resource, revision, digest,
	), nil
}

func grantCheckError(result DecisionModel.GrantCheckResult) error {
	switch {
	case result.Is_CheckUsable():
		return nil
	case result.Is_CheckNotApproved():
		return ErrGrantNotApproved
	case result.Is_CheckConsumed():
		return ErrGrantConsumed
	case result.Is_CheckRevoked():
		return ErrGrantRevoked
	case result.Is_CheckExpired():
		return ErrGrantExpired
	case result.Is_CheckScopeMismatch():
		return ErrGrantScopeMismatch
	}
	return invalidInput("unexpected grant check result")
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
	grantScope, err := dafnyGrantScope(
		grant.OperationID, grant.TenantID, grant.ResourceID, grant.PolicyRevision, grant.ContentDigest,
	)
	if err != nil {
		return err
	}
	expectedScope, err := dafnyGrantScope(
		expected.OperationID, expected.TenantID, expected.ResourceID,
		expected.PolicyRevision, expected.ContentDigest,
	)
	if err != nil {
		return err
	}
	stateValue, ok := dafnyGrantState(state)
	if !ok {
		return invalidInput("unexpected grant state representation")
	}
	check := DecisionImpl.Companion_Default___.CheckGrant(stateValue, grantScope, expectedScope)
	if err := grantCheckError(check); err != nil {
		return err
	}
	return checkExtendedGrantScope(grant, expected)
}

// ConsumeApprovalGrant spends an approved grant once. The grant must be unexpired, unrevoked and unconsumed.
// It must bind the expected original and extended scope fields.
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
