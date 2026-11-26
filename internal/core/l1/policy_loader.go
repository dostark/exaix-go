package l1

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	policySchemaVersion = 1

	policyActivatedEvent          = "policy.activated"
	policyActivationRejectedEvent = "policy.activation_rejected"

	// PolicyRejectedAbsentAuthority reports a missing tenant or expected revision.
	PolicyRejectedAbsentAuthority = "absent_authority"
	// PolicyRejectedMissingSource reports a configured source with no bytes.
	PolicyRejectedMissingSource = "missing_source"
	// PolicyRejectedUntrustedOrigin reports a source category outside the trusted set.
	PolicyRejectedUntrustedOrigin = "untrusted_origin"
	// PolicyRejectedTenantMismatch reports a tenant source for another tenant.
	PolicyRejectedTenantMismatch = "tenant_mismatch"
	// PolicyRejectedMalformed reports bytes that are not a valid policy snapshot.
	PolicyRejectedMalformed = "malformed_policy"
	// PolicyRejectedRevisionMismatch reports a revision that differs from the expected one.
	PolicyRejectedRevisionMismatch = "revision_mismatch"
	// PolicyRejectedOmittedConflict reports omitted input that also carries bytes.
	PolicyRejectedOmittedConflict = "omitted_conflict"
)

// PolicySourceCategory names the trusted origin of a policy snapshot.
type PolicySourceCategory string

// The trusted policy sources.
const (
	PolicySourceInstallation PolicySourceCategory = "installation"
	PolicySourceTenant       PolicySourceCategory = "tenant"
)

// TrustedPolicyBinding is the host-verified policy source for one startup generation.
// The host selects the source, verifies its origin and supplies the expected revision.
type TrustedPolicyBinding struct {
	Tenant           leaf.TenantID
	SourceTenant     leaf.TenantID
	Scope            PolicySourceCategory
	Generation       uint64
	ExpectedRevision leaf.Digest
	Bytes            []byte
	Omitted          bool
}

// ActivatedPolicy is one immutable policy snapshot for one startup generation.
type ActivatedPolicy struct {
	policy     schemas.Policy
	revision   leaf.Digest
	tenant     leaf.TenantID
	scope      PolicySourceCategory
	generation uint64
}

// Snapshot returns a copy of the activated policy.
func (a ActivatedPolicy) Snapshot() schemas.Policy { return clonePolicy(a.policy) }

// Revision returns the verified policy revision for the Layer 0 authority binding.
func (a ActivatedPolicy) Revision() string { return string(a.revision) }

// Tenant returns the tenant that the activation applies to.
func (a ActivatedPolicy) Tenant() leaf.TenantID { return a.tenant }

// Source returns the trusted source category.
func (a ActivatedPolicy) Source() PolicySourceCategory { return a.scope }

// Generation returns the startup generation of the source.
func (a ActivatedPolicy) Generation() uint64 { return a.generation }

// PolicyActivationError reports a rejected activation with a bounded category.
type PolicyActivationError struct {
	Category string
}

// Error returns the category and no policy bytes or source path.
func (e *PolicyActivationError) Error() string { return "policy activation rejected: " + e.Category }

// PolicyActivatedRecord is the redacted success record of one activation.
type PolicyActivatedRecord struct {
	TraceID    string
	Tenant     leaf.TenantID
	Source     PolicySourceCategory
	Generation uint64
	Revision   string
}

// PolicyActivationRejectedRecord is the redacted failure record of one activation.
type PolicyActivationRejectedRecord struct {
	TraceID    string
	Tenant     leaf.TenantID
	Generation uint64
	Category   string
}

// PolicyLifecycle receives the redacted activation records.
type PolicyLifecycle interface {
	// PolicyActivated records a successful activation.
	PolicyActivated(PolicyActivatedRecord)
	// PolicyActivationRejected records a rejected activation.
	PolicyActivationRejected(PolicyActivationRejectedRecord)
}

// SlogPolicyLifecycle writes the activation records to a logger.
type SlogPolicyLifecycle struct {
	Logger *slog.Logger
}

// PolicyActivated records a successful activation at info level.
func (l SlogPolicyLifecycle) PolicyActivated(record PolicyActivatedRecord) {
	if l.Logger == nil {
		return
	}
	l.Logger.Info(policyActivatedEvent, logFieldTraceID, record.TraceID, logFieldTenant, string(record.Tenant),
		logFieldSource, string(record.Source), logFieldGeneration, record.Generation, logFieldRevision, record.Revision)
}

// PolicyActivationRejected records a rejected activation at warning level.
func (l SlogPolicyLifecycle) PolicyActivationRejected(record PolicyActivationRejectedRecord) {
	if l.Logger == nil {
		return
	}
	l.Logger.Warn(policyActivationRejectedEvent, logFieldTraceID, record.TraceID, logFieldTenant, string(record.Tenant),
		logFieldGeneration, record.Generation, logFieldCategory, record.Category)
}

// LoadTrustedPolicy validates one trusted source and activates its snapshot.
// It rejects a missing source, an untrusted origin, a tenant mismatch, malformed input and a wrong revision.
func LoadTrustedPolicy(
	binding TrustedPolicyBinding, traceID string, lifecycle PolicyLifecycle,
) (ActivatedPolicy, error) {
	activated, err := activatePolicy(binding)
	if lifecycle != nil {
		if err != nil {
			lifecycle.PolicyActivationRejected(PolicyActivationRejectedRecord{
				TraceID: traceID, Tenant: binding.Tenant, Generation: binding.Generation, Category: errorCategory(err),
			})
			return ActivatedPolicy{}, err
		}
		lifecycle.PolicyActivated(PolicyActivatedRecord{
			TraceID: traceID, Tenant: binding.Tenant, Source: binding.Scope,
			Generation: binding.Generation, Revision: activated.Revision(),
		})
	}
	return activated, err
}

func activatePolicy(binding TrustedPolicyBinding) (ActivatedPolicy, error) {
	if err := checkPolicyAuthority(binding); err != nil {
		return ActivatedPolicy{}, err
	}
	policy, err := policyFromBinding(binding)
	if err != nil {
		return ActivatedPolicy{}, err
	}
	revision, err := PolicyRevision(policy)
	if err != nil {
		return ActivatedPolicy{}, &PolicyActivationError{Category: PolicyRejectedMalformed}
	}
	if revision != binding.ExpectedRevision || (!binding.Omitted && policy.Digest != revision) {
		return ActivatedPolicy{}, &PolicyActivationError{Category: PolicyRejectedRevisionMismatch}
	}
	policy.Digest = revision
	return ActivatedPolicy{
		policy: policy, revision: revision, tenant: binding.Tenant,
		scope: binding.Scope, generation: binding.Generation,
	}, nil
}

func checkPolicyAuthority(binding TrustedPolicyBinding) error {
	if binding.Tenant == "" || binding.ExpectedRevision == "" {
		return &PolicyActivationError{Category: PolicyRejectedAbsentAuthority}
	}
	switch binding.Scope {
	case PolicySourceInstallation:
		return nil
	case PolicySourceTenant:
		if binding.SourceTenant != binding.Tenant {
			return &PolicyActivationError{Category: PolicyRejectedTenantMismatch}
		}
		return nil
	default:
		return &PolicyActivationError{Category: PolicyRejectedUntrustedOrigin}
	}
}

func policyFromBinding(binding TrustedPolicyBinding) (schemas.Policy, error) {
	if binding.Omitted {
		if binding.Bytes != nil {
			return schemas.Policy{}, &PolicyActivationError{Category: PolicyRejectedOmittedConflict}
		}
		return emptyPolicy(), nil
	}
	if binding.Bytes == nil {
		return schemas.Policy{}, &PolicyActivationError{Category: PolicyRejectedMissingSource}
	}
	policy, err := schemas.DecodePolicy(binding.Bytes, schemas.DefaultLimits())
	if err != nil {
		return schemas.Policy{}, &PolicyActivationError{Category: PolicyRejectedMalformed}
	}
	return policy, nil
}

func emptyPolicy() schemas.Policy {
	config := schemas.PolicyConfig{
		Rules:          []schemas.PolicyRule{},
		Integration:    schemas.PolicyIntegration{RequiredChecks: []string{}},
		DefaultOutcome: leaf.PolicyOutcomeAsk,
	}
	return schemas.Policy{PolicyConfig: config}
}

func errorCategory(err error) string {
	if rejected, ok := errors.AsType[*PolicyActivationError](err); ok {
		return rejected.Category
	}
	return PolicyRejectedMalformed
}

type canonicalPolicy struct {
	SchemaVersion  int                   `json:"schema_version"`
	PolicyID       leaf.PolicyID         `json:"policy_id"`
	DefaultOutcome leaf.PolicyOutcome    `json:"default_outcome"`
	Rules          []canonicalPolicyRule `json:"rules"`
	Integration    canonicalIntegration  `json:"integration"`
}

type canonicalPolicyRule struct {
	Namespace leaf.PolicyNamespace `json:"namespace"`
	Outcome   leaf.PolicyOutcome   `json:"outcome"`
	Action    leaf.ActionKind      `json:"action"`
	Resource  string               `json:"resource"`
}

type canonicalIntegration struct {
	RequiredChecks []string `json:"required_checks"`
}

// PolicyRevision returns the SHA-256 of the canonical policy bytes, excluding the digest field.
func PolicyRevision(policy schemas.Policy) (leaf.Digest, error) {
	canonical := canonicalPolicy{
		SchemaVersion: policySchemaVersion, PolicyID: policy.PolicyID, DefaultOutcome: policy.DefaultOutcome,
		Rules:       make([]canonicalPolicyRule, len(policy.Rules)),
		Integration: canonicalIntegration{RequiredChecks: append([]string{}, policy.Integration.RequiredChecks...)},
	}
	if canonical.Integration.RequiredChecks == nil {
		canonical.Integration.RequiredChecks = []string{}
	}
	for index, rule := range policy.Rules {
		canonical.Rules[index] = canonicalPolicyRule{
			Namespace: rule.Namespace, Outcome: rule.Outcome, Action: rule.Action, Resource: rule.Resource,
		}
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(canonical); err != nil {
		return "", err
	}
	encoded := bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))
	digest := sha256.Sum256(encoded)
	return leaf.Digest(hex.EncodeToString(digest[:])), nil
}

func clonePolicy(policy schemas.Policy) schemas.Policy {
	clone := policy
	clone.Rules = append([]schemas.PolicyRule{}, policy.Rules...)
	clone.Integration.RequiredChecks = append([]string{}, policy.Integration.RequiredChecks...)
	return clone
}
