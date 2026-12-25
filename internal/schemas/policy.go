package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyOutcome = "outcome"
)

const (
	// Config keys.
	keyPolicyID       = "policy_id"
	keyRules          = "rules"
	keyNamespace      = "namespace"
	keyIntegration    = "integration"
	keyRequiredChecks = "required_checks"
	keyDefaultOutcome = "default_outcome"

	// Patterns.
	keyResourcePattern = "resource"
)

// PolicyRule says what happens to one kind of action on matching resources in one namespace.
type PolicyRule struct {
	Namespace leaf.PolicyNamespace
	Outcome   leaf.PolicyOutcome
	Action    leaf.ActionKind
	Resource  string
}

// PolicyIntegration lists the checks that integration requires.
type PolicyIntegration struct {
	RequiredChecks []string
}

// PolicyConfig is the policy an operator writes. It cannot set DefaultOutcome: a request that no
// rule covers asks, so a missing or empty policy never grants.
type PolicyConfig struct {
	Rules          []PolicyRule
	Integration    PolicyIntegration
	DefaultOutcome leaf.PolicyOutcome
}

// Policy is the persisted policy snapshot that a run is governed by.
type Policy struct {
	PolicyConfig
	PolicyID leaf.PolicyID
	Digest   leaf.Digest
}

func defaultPolicyConfig() PolicyConfig {
	return PolicyConfig{
		Rules:          []PolicyRule{},
		Integration:    PolicyIntegration{RequiredChecks: []string{}},
		DefaultOutcome: leaf.PolicyOutcomeAsk,
	}
}

// DecodePolicy decodes a persisted policy snapshot under limits.
func DecodePolicy(raw []byte, limits Limits) (Policy, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return Policy{}, err
	}
	return decodePolicyValue(val, nil)
}

func decodePolicyRuleValue(val Value, base Path) (PolicyRule, error) {
	known := []string{keyNamespace, keyOutcome, keyActionKind, keyResourcePattern}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return PolicyRule{}, &ValidationError{Issues: issues}
	}
	var out PolicyRule
	out.Namespace, issues = requireEnum(kept, keyNamespace, leaf.ParsePolicyNamespace, base, issues)
	out.Outcome, issues = requireEnum(kept, keyOutcome, leaf.ParsePolicyOutcome, base, issues)
	out.Action, issues = requireEnum(kept, keyActionKind, leaf.ParseActionKind, base, issues)
	out.Resource, issues = requireBounded(kept, keyResourcePattern, 1, 0, base, issues)
	if len(issues) > 0 {
		return PolicyRule{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodePolicyIntegrationValue(val Value, base Path) (PolicyIntegration, error) {
	kept, issues := decodeObjectKeys(val, []string{keyRequiredChecks}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return PolicyIntegration{}, &ValidationError{Issues: issues}
	}
	out := PolicyIntegration{RequiredChecks: []string{}}
	if cv, ok := kept[keyRequiredChecks]; ok {
		out.RequiredChecks, issues = decodeList(
			cv, base.Append(KeySeg(keyRequiredChecks)),
			func(item Value, p Path) (string, error) {
				name, errs := boundedString(item, p, 1, 0, nil)
				if len(errs) > 0 {
					return "", &ValidationError{Issues: errs}
				}
				return name, nil
			}, issues)
	}
	if len(issues) > 0 {
		return PolicyIntegration{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// decodePolicyBody reads the rules and the integration block that the config and persisted forms share.
func decodePolicyBody(kept map[string]Value, base Path, issues []Issue) (PolicyConfig, []Issue) {
	out := defaultPolicyConfig()
	if rv, ok := kept[keyRules]; ok {
		out.Rules, issues = decodeList(rv, base.Append(KeySeg(keyRules)), decodePolicyRuleValue, issues)
	}
	if iv, ok := kept[keyIntegration]; ok {
		out.Integration, issues = decodeRequiredObject(
			map[string]Value{keyIntegration: iv}, keyIntegration, base, decodePolicyIntegrationValue, issues,
		)
	}
	return out, issues
}

func decodePolicyConfigValue(val Value, base Path) (PolicyConfig, error) {
	kept, issues := decodeObjectKeys(val, []string{keyRules, keyIntegration}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return PolicyConfig{}, &ValidationError{Issues: issues}
	}
	out, issues := decodePolicyBody(kept, base, issues)
	if len(issues) > 0 {
		return PolicyConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// parseSnapshotDefaultOutcome accepts the two outcomes that a default may take. Allow is not one.
func parseSnapshotDefaultOutcome(raw string) (leaf.PolicyOutcome, error) {
	outcome, err := leaf.ParsePolicyOutcome(raw)
	if err != nil {
		return "", err
	}
	if outcome == leaf.PolicyOutcomeAllow {
		return "", errAllowDefault
	}
	return outcome, nil
}

func decodePolicyValue(val Value, base Path) (Policy, error) {
	known := []string{
		keySchemaVersion, keyPolicyID, keyDigest, keyDefaultOutcome, keyRules, keyIntegration,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return Policy{}, &ValidationError{Issues: issues}
	}
	var out Policy
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.PolicyID, issues = requireEnum(kept, keyPolicyID, leaf.ParsePolicyID, base, issues)
	out.Digest, issues = requireDigest(kept, keyDigest, base, issues)
	var defaultOutcome leaf.PolicyOutcome
	defaultOutcome, issues = requireEnum(kept, keyDefaultOutcome, parseSnapshotDefaultOutcome, base, issues)
	out.PolicyConfig, issues = decodePolicyBody(kept, base, issues)
	out.DefaultOutcome = defaultOutcome
	if len(issues) > 0 {
		return Policy{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
