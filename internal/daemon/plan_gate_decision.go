package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// EventRunCompletedNonCode is the log record of one completed non-code deliverable.
const EventRunCompletedNonCode = "run.completed_non_code"

const (
	planGateDecisionPrefix = "plan-gate-"
	planPolicyID           = "plan-approval-policy"
	planAuthorityBindingID = "local-operator"
	planDecisionReason     = "plan approved"
	planGateResourceGen    = 1
)

// planGateDecision builds the verified human plan-gate decision and its expected scope.
func planGateDecision(
	run schemas.Run, plan schemas.Plan, planDigest leaf.Digest, approvedBy leaf.SubjectID,
) (schemas.Decision, l0.ExpectedDecisionScope, error) {
	tenant := approvalTenant(run)
	approver := schemas.DecisionApprover{
		Kind: schemas.ApproverKindPerson, SubjectID: approvedBy, TenantID: schemas.Set(tenant),
	}
	scope := schemas.PlanScope{
		PlanDigest: planDigest, CriteriaDigests: planCriteriaDigests(plan, planDigest),
		HoldoutDigests: []leaf.Digest{},
	}
	if err := scope.ValidateHoldoutDigests(); err != nil {
		return schemas.Decision{}, l0.ExpectedDecisionScope{}, err
	}
	decision := schemas.Decision{
		DecisionID: leaf.DecisionID(planGateDecisionPrefix + string(run.RunID)),
		RunID:      run.RunID, Gate: leaf.DecisionGatePlan,
		Scope:   schemas.DecisionScope{Plan: schemas.Set(scope)},
		Outcome: leaf.DecisionOutcomeApproved, Approver: approver, Reason: planDecisionReason,
	}
	expected := l0.ExpectedDecisionScope{
		RunID: run.RunID, Gate: leaf.DecisionGatePlan, Plan: &scope,
	}
	return decision, expected, nil
}

func planCriteriaDigests(plan schemas.Plan, planDigest leaf.Digest) []leaf.Digest {
	digests := make([]leaf.Digest, 0)
	if plan.Steps.IsSet() {
		for _, step := range plan.Steps.Value {
			if !step.SuccessCriteria.IsSet() {
				continue
			}
			for _, criterion := range step.SuccessCriteria.Value {
				sum := sha256.Sum256([]byte("criterion\x00" + strconv.Itoa(step.Step) + "\x00" + criterion))
				digests = append(digests, leaf.Digest(hex.EncodeToString(sum[:])))
			}
		}
	}
	if len(digests) == 0 {
		digests = append(digests, planDigest)
	}
	slices.Sort(digests)
	return slices.Compact(digests)
}

// planGateDecisionDigest binds the consumed decision event to the verified decision content.
func planGateDecisionDigest(decision schemas.Decision) leaf.Digest {
	raw, err := json.Marshal(map[string]any{
		"decision_id": string(decision.DecisionID), "run_id": string(decision.RunID),
		"gate": string(decision.Gate), "outcome": string(decision.Outcome),
		"approver": string(decision.Approver.SubjectID),
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

// planGatePolicyInput builds the policy input of one verified human plan-gate decision.
func planGatePolicyInput(
	run schemas.Run, decision schemas.Decision, policyRevision string,
) (l0.PolicyEvalInput, error) {
	if policyRevision == "" {
		policyRevision = unavailablePolicyRevision
	}
	envelope := []byte(`{"schema_version":1,"binding_id":"` + planAuthorityBindingID +
		`","operator_policy_revision":"` + policyRevision + `"}`)
	digest, err := schemas.EnvelopeDigest(envelope, schemas.AuthorityBindingsDigestSpec())
	if err != nil {
		return l0.PolicyEvalInput{}, errors.New("invalid authority envelope")
	}
	tenant := approvalTenant(run)
	policyConfig := schemas.PolicyConfig{
		Rules: []schemas.PolicyRule{}, Integration: schemas.PolicyIntegration{RequiredChecks: []string{}},
		DefaultOutcome: leaf.PolicyOutcomeAsk,
	}
	policy := schemas.Policy{PolicyConfig: policyConfig, PolicyID: planPolicyID, Digest: leaf.Digest(policyRevision)}
	return l0.PolicyEvalInput{
		Authority: l0.VerifiedAuthority{
			ImmediatePrincipal: run.Requester.Subject, TenantID: tenant,
			BindingRecord: schemas.AuthorityBindingRecord{
				AuthorityBindingID: planAuthorityBindingID, AuthorityBindingDigest: digest,
			},
			RawAuthorityEnvelope:       envelope,
			ExpectedResourceGeneration: planGateResourceGen, ObservedResourceGeneration: planGateResourceGen,
			ExpectedPolicyRevision: policyRevision,
		},
		Action: leaf.ActionKindWrite, ResourceID: run.Repository.ID, ResourceTenantID: tenant,
		RegisteredActions: map[leaf.ActionKind]bool{
			leaf.ActionKindRead: true, leaf.ActionKindWrite: true, leaf.ActionKindGitWrite: true,
			leaf.ActionKindIntegrate: true, leaf.ActionKindEgress: true, leaf.ActionKindDelegate: true,
			leaf.ActionKindExecute: true,
		},
		Policy: policy, DecisionRef: decision.DecisionID, Profile: l0.DeploymentProfileSolo,
		Gate: leaf.DecisionGatePlan, RunRequester: run.Requester.Subject,
		Approver: schemas.Set(decision.Approver),
	}, nil
}

func planGateTransitionInput(
	run schemas.Run, plan schemas.Plan, planDigest leaf.Digest, approvedBy leaf.SubjectID,
	policyRevision string, events []schemas.FactoryEvent,
) (l0.PlanTransitionInput, error) {
	decision, expected, err := planGateDecision(run, plan, planDigest, approvedBy)
	if err != nil {
		return l0.PlanTransitionInput{}, err
	}
	policy, err := planGatePolicyInput(run, decision, policyRevision)
	if err != nil {
		return l0.PlanTransitionInput{}, err
	}
	digest := planGateDecisionDigest(decision)
	if digest == "" {
		return l0.PlanTransitionInput{}, errors.New("invalid decision digest")
	}
	return l0.PlanTransitionInput{
		Run: run, RunContentDigest: planDigest, Decision: decision,
		DecisionContentDigest: digest, ExpectedScope: expected,
		VerifiedApprover: decision.Approver, Events: events, Policy: policy,
	}, nil
}
