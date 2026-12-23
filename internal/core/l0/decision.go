package l0

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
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

func validDecisionGate(gate leaf.DecisionGate) bool {
	switch gate {
	case leaf.DecisionGatePlan, leaf.DecisionGateAction, leaf.DecisionGateIntegration:
		return true
	}
	return false
}

func sameDigestSet(a, b []leaf.Digest) bool {
	setA := make(map[leaf.Digest]struct{}, len(a))
	for _, d := range a {
		setA[d] = struct{}{}
	}
	setB := make(map[leaf.Digest]struct{}, len(b))
	for _, d := range b {
		setB[d] = struct{}{}
	}
	if len(setA) != len(setB) {
		return false
	}
	for d := range setA {
		if _, ok := setB[d]; !ok {
			return false
		}
	}
	return true
}

func checkPlanScopeUTF8(scope schemas.PlanScope) error {
	if err := checkUTF8("plan digest", string(scope.PlanDigest)); err != nil {
		return err
	}
	for _, d := range scope.CriteriaDigests {
		if err := checkUTF8("criteria digest", string(d)); err != nil {
			return err
		}
	}
	for _, d := range scope.HoldoutDigests {
		if err := checkUTF8("holdout digest", string(d)); err != nil {
			return err
		}
	}
	return nil
}

func checkActionScopeUTF8(scope schemas.ActionScope) error {
	for _, pair := range [][2]string{
		{"action", string(scope.Action)},
		{"resource ID", string(scope.ResourceID)},
		{"operation ID", string(scope.OperationID)},
		{"arguments digest", string(scope.ArgumentsDigest)},
	} {
		if err := checkUTF8(pair[0], pair[1]); err != nil {
			return err
		}
	}
	return nil
}

func checkIntegrationScopeUTF8(scope schemas.IntegrationScope) error {
	for _, pair := range [][2]string{
		{"repository ID", string(scope.RepositoryID)},
		{"target ref", scope.TargetRef},
		{"base revision", scope.BaseRevision},
		{"candidate tree", scope.CandidateTree},
	} {
		if err := checkUTF8(pair[0], pair[1]); err != nil {
			return err
		}
	}
	return nil
}

func checkDecisionScopeMatches(decision schemas.Decision, expected ExpectedDecisionScope) (bool, error) {
	if err := checkDecisionScopeUTF8(decision); err != nil {
		return false, err
	}
	return matchExpectedDecisionScope(decision, expected)
}

func checkDecisionScopeUTF8(decision schemas.Decision) error {
	switch decision.Gate {
	case leaf.DecisionGatePlan:
		if decision.Scope.Plan.IsSet() {
			return checkPlanScopeUTF8(decision.Scope.Plan.Value)
		}
	case leaf.DecisionGateAction:
		if decision.Scope.Action.IsSet() {
			return checkActionScopeUTF8(decision.Scope.Action.Value)
		}
	case leaf.DecisionGateIntegration:
		if decision.Scope.Integration.IsSet() {
			return checkIntegrationScopeUTF8(decision.Scope.Integration.Value)
		}
	}
	return nil
}

func matchExpectedDecisionScope(decision schemas.Decision, expected ExpectedDecisionScope) (bool, error) {
	switch expected.Gate {
	case leaf.DecisionGatePlan:
		return matchPlanDecisionScope(decision, expected)
	case leaf.DecisionGateAction:
		return matchActionDecisionScope(decision, expected)
	case leaf.DecisionGateIntegration:
		return matchIntegrationDecisionScope(decision, expected)
	default:
		return false, nil
	}
}

func matchPlanDecisionScope(decision schemas.Decision, expected ExpectedDecisionScope) (bool, error) {
	if expected.Plan != nil {
		if err := checkPlanScopeUTF8(*expected.Plan); err != nil {
			return false, err
		}
	}
	if decision.Gate != expected.Gate || !decision.Scope.Plan.IsSet() || expected.Plan == nil {
		return false, nil
	}
	ds, es := decision.Scope.Plan.Value, *expected.Plan
	return ds.PlanDigest == es.PlanDigest &&
		sameDigestSet(ds.CriteriaDigests, es.CriteriaDigests) &&
		sameDigestSet(ds.HoldoutDigests, es.HoldoutDigests) &&
		ds.ValidateHoldoutDigests() == nil && es.ValidateHoldoutDigests() == nil, nil
}

func matchActionDecisionScope(decision schemas.Decision, expected ExpectedDecisionScope) (bool, error) {
	if expected.Action != nil {
		if err := checkActionScopeUTF8(*expected.Action); err != nil {
			return false, err
		}
	}
	if decision.Gate != expected.Gate || !decision.Scope.Action.IsSet() || expected.Action == nil {
		return false, nil
	}
	return decision.Scope.Action.Value == *expected.Action, nil
}

func matchIntegrationDecisionScope(decision schemas.Decision, expected ExpectedDecisionScope) (bool, error) {
	if expected.Integration != nil {
		if err := checkIntegrationScopeUTF8(*expected.Integration); err != nil {
			return false, err
		}
	}
	if decision.Gate != expected.Gate || !decision.Scope.Integration.IsSet() || expected.Integration == nil {
		return false, nil
	}
	return decision.Scope.Integration.Value == *expected.Integration, nil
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
	for _, pair := range [][2]string{
		{"decision ID", string(decision.DecisionID)},
		{"decision run ID", string(decision.RunID)},
		{"expected run ID", string(expected.RunID)},
	} {
		if err := checkUTF8(pair[0], pair[1]); err != nil {
			return schemas.FactoryEvent{}, err
		}
	}
	if !validDecisionGate(decision.Gate) || !validDecisionGate(expected.Gate) {
		return schemas.FactoryEvent{}, ErrDecisionScopeMismatch
	}
	scopeOK, err := checkDecisionScopeMatches(decision, expected)
	if err != nil {
		return schemas.FactoryEvent{}, err
	}
	if expected.RunID == "" || decision.RunID != expected.RunID ||
		decision.Gate != expected.Gate || !scopeOK {
		return schemas.FactoryEvent{}, ErrDecisionScopeMismatch
	}
	if wasDecisionConsumed(decision.DecisionID, priorEvents) {
		return schemas.FactoryEvent{}, ErrDecisionAlreadyConsumed
	}
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventDecisionConsumed, RecordID: string(decision.DecisionID),
		ContentDigest: contentDigest,
	}, nil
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

func isLegalGrantMove(from, to leaf.ApprovalGrantState) bool {
	switch from {
	case leaf.ApprovalGrantPending:
		return to == leaf.ApprovalGrantApproved || to == leaf.ApprovalGrantRevoked || to == leaf.ApprovalGrantExpired
	case leaf.ApprovalGrantApproved:
		return to == leaf.ApprovalGrantConsumed || to == leaf.ApprovalGrantRevoked || to == leaf.ApprovalGrantExpired
	case leaf.ApprovalGrantConsumed, leaf.ApprovalGrantRevoked, leaf.ApprovalGrantExpired:
		return false
	}
	return false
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
		next := event.GrantState.Value
		if !isLegalGrantMove(state, next) {
			return "", fmt.Errorf("%w: %q to %q", ErrIllegalGrantTransition, state, next)
		}
		state = next
	}
	if !now.Before(expiresAt) && (state == leaf.ApprovalGrantPending || state == leaf.ApprovalGrantApproved) {
		return leaf.ApprovalGrantExpired, nil
	}
	return state, nil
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
	if err := checkUTF8("expected repository ID", string(expected.RepositoryID)); err != nil {
		return err
	}
	return checkUTF8("expected base revision", expected.BaseRevision)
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

func checkGrantScopeUTF8(
	operationID leaf.OperationID, tenantID leaf.TenantID, resourceID leaf.ResourceID,
	policyRevision string, contentDigest leaf.Digest,
) error {
	for _, pair := range [][2]string{
		{"operation ID", string(operationID)},
		{"tenant ID", string(tenantID)},
		{"resource ID", string(resourceID)},
		{"policy revision", policyRevision},
		{"content digest", string(contentDigest)},
	} {
		if err := checkUTF8(pair[0], pair[1]); err != nil {
			return err
		}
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
	if err := checkGrantScopeUTF8(
		grant.OperationID, grant.TenantID, grant.ResourceID, grant.PolicyRevision, grant.ContentDigest,
	); err != nil {
		return err
	}
	if err := checkGrantScopeUTF8(
		expected.OperationID, expected.TenantID, expected.ResourceID, expected.PolicyRevision, expected.ContentDigest,
	); err != nil {
		return err
	}
	switch state {
	case leaf.ApprovalGrantPending:
		return ErrGrantNotApproved
	case leaf.ApprovalGrantConsumed:
		return ErrGrantConsumed
	case leaf.ApprovalGrantRevoked:
		return ErrGrantRevoked
	case leaf.ApprovalGrantExpired:
		return ErrGrantExpired
	case leaf.ApprovalGrantApproved:
	default:
		return invalidInput("unexpected grant state representation")
	}
	if grant.OperationID != expected.OperationID || grant.TenantID != expected.TenantID ||
		grant.ResourceID != expected.ResourceID || grant.PolicyRevision != expected.PolicyRevision ||
		grant.ContentDigest != expected.ContentDigest {
		return ErrGrantScopeMismatch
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
