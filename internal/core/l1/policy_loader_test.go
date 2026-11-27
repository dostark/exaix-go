package l1_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const policyTestDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func policyRules() []schemas.PolicyRule {
	return []schemas.PolicyRule{
		{
			Namespace: leaf.PolicyNamespaceRepository, Outcome: leaf.PolicyOutcomeAllow,
			Action: leaf.ActionKindRead, Resource: "repo/*",
		},
		{
			Namespace: leaf.PolicyNamespaceIntegration, Outcome: leaf.PolicyOutcomeAsk,
			Action: leaf.ActionKindIntegrate, Resource: "repo/main",
		},
	}
}

func policyValue(rules []schemas.PolicyRule, checks []string) schemas.Policy {
	config := schemas.PolicyConfig{
		Rules: rules, Integration: schemas.PolicyIntegration{RequiredChecks: checks},
		DefaultOutcome: leaf.PolicyOutcomeAsk,
	}
	return schemas.Policy{PolicyConfig: config, PolicyID: "policy-1"}
}

func rulesJSON(rules []schemas.PolicyRule) []map[string]string {
	out := make([]map[string]string, len(rules))
	for index, rule := range rules {
		out[index] = map[string]string{
			"namespace": string(rule.Namespace), "outcome": string(rule.Outcome),
			"action": string(rule.Action), "resource": rule.Resource,
		}
	}
	return out
}

func encodePolicy(t *testing.T, policy schemas.Policy) []byte {
	t.Helper()
	value := map[string]any{
		"schema_version":  1,
		"policy_id":       string(policy.PolicyID),
		"digest":          string(policy.Digest),
		"default_outcome": string(policy.DefaultOutcome),
		"rules":           rulesJSON(policy.Rules),
		"integration":     map[string]any{"required_checks": policy.Integration.RequiredChecks},
	}
	raw, marshalErr := json.Marshal(value)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	return raw
}

func trustedPolicyFixture(
	t *testing.T, rules []schemas.PolicyRule, checks []string,
) (policy schemas.Policy, raw []byte) {
	t.Helper()
	policy = policyValue(rules, checks)
	revision, err := l1.PolicyRevision(policy)
	if err != nil {
		t.Fatal(err)
	}
	policy.Digest = revision
	raw = encodePolicy(t, policy)
	return policy, raw
}

func policyBinding(policy schemas.Policy, raw []byte) l1.TrustedPolicyBinding {
	return l1.TrustedPolicyBinding{
		Tenant: "tenant-1", Scope: l1.PolicySourceInstallation, Generation: 7,
		ExpectedRevision: policy.Digest, Bytes: raw,
	}
}

func activationCategory(err error) string {
	if rejected, ok := errors.AsType[*l1.PolicyActivationError](err); ok {
		return rejected.Category
	}
	return ""
}

func TestLoadTrustedPolicyRequiresMatchingAuthority(t *testing.T) {
	policy, raw := trustedPolicyFixture(t, policyRules(), []string{"lint", "test"})

	t.Run("installation source", func(t *testing.T) {
		activated, err := l1.LoadTrustedPolicy(policyBinding(policy, raw), "", nil)
		if err != nil {
			t.Fatal(err)
		}
		if activated.Revision() != string(policy.Digest) || activated.Tenant() != "tenant-1" ||
			activated.Source() != l1.PolicySourceInstallation || activated.Generation() != 7 {
			t.Errorf("got revision %q tenant %q source %q generation %d",
				activated.Revision(), activated.Tenant(), activated.Source(), activated.Generation())
		}
		snapshot := activated.Snapshot()
		checksMatch := slices.Equal(snapshot.Integration.RequiredChecks, []string{"lint", "test"})
		if snapshot.Digest != policy.Digest || !checksMatch {
			t.Errorf("got %+v, want the verified snapshot", snapshot)
		}
	})

	t.Run("matching tenant source", func(t *testing.T) {
		binding := policyBinding(policy, raw)
		binding.Scope = l1.PolicySourceTenant
		binding.SourceTenant = "tenant-1"
		if _, err := l1.LoadTrustedPolicy(binding, "", nil); err != nil {
			t.Fatal(err)
		}
	})

	rejections := map[string]struct {
		binding l1.TrustedPolicyBinding
		want    string
	}{
		"missing source": {
			l1.TrustedPolicyBinding{
				Tenant: "tenant-1", Scope: l1.PolicySourceInstallation, ExpectedRevision: policy.Digest,
			},
			l1.PolicyRejectedMissingSource,
		},
		"tenant mismatch": {
			l1.TrustedPolicyBinding{
				Tenant: "tenant-1", SourceTenant: "tenant-2", Scope: l1.PolicySourceTenant,
				ExpectedRevision: policy.Digest, Bytes: raw,
			},
			l1.PolicyRejectedTenantMismatch,
		},
		"untrusted origin": {
			l1.TrustedPolicyBinding{
				Tenant: "tenant-1", Scope: "workspace", ExpectedRevision: policy.Digest, Bytes: raw,
			},
			l1.PolicyRejectedUntrustedOrigin,
		},
		"malformed": {
			l1.TrustedPolicyBinding{
				Tenant: "tenant-1", Scope: l1.PolicySourceInstallation, ExpectedRevision: policy.Digest,
				Bytes: []byte("{"),
			},
			l1.PolicyRejectedMalformed,
		},
		"wrong revision": {
			l1.TrustedPolicyBinding{
				Tenant: "tenant-1", Scope: l1.PolicySourceInstallation,
				ExpectedRevision: leaf.Digest(strings.Repeat("b", 64)), Bytes: raw,
			},
			l1.PolicyRejectedRevisionMismatch,
		},
		"absent tenant": {
			l1.TrustedPolicyBinding{Scope: l1.PolicySourceInstallation, ExpectedRevision: policy.Digest, Bytes: raw},
			l1.PolicyRejectedAbsentAuthority,
		},
		"absent revision": {
			l1.TrustedPolicyBinding{Tenant: "tenant-1", Scope: l1.PolicySourceInstallation, Bytes: raw},
			l1.PolicyRejectedAbsentAuthority,
		},
	}
	for name, tt := range rejections {
		t.Run(name, func(t *testing.T) {
			_, err := l1.LoadTrustedPolicy(tt.binding, "", nil)
			if got := activationCategory(err); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadTrustedPolicyHandlesOmission(t *testing.T) {
	config := schemas.PolicyConfig{
		Rules:          []schemas.PolicyRule{},
		Integration:    schemas.PolicyIntegration{RequiredChecks: []string{}},
		DefaultOutcome: leaf.PolicyOutcomeAsk,
	}
	empty := schemas.Policy{PolicyConfig: config}
	revision, err := l1.PolicyRevision(empty)
	if err != nil {
		t.Fatal(err)
	}
	binding := l1.TrustedPolicyBinding{
		Tenant: "tenant-1", Scope: l1.PolicySourceInstallation, Generation: 3,
		ExpectedRevision: revision, Omitted: true,
	}
	activated, err := l1.LoadTrustedPolicy(binding, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := activated.Snapshot()
	if snapshot.DefaultOutcome != leaf.PolicyOutcomeAsk || len(snapshot.Rules) != 0 {
		t.Errorf("got %+v, want an empty policy that asks", snapshot)
	}
	conflict := binding
	conflict.Bytes = []byte("{}")
	if _, err := l1.LoadTrustedPolicy(conflict, "", nil); activationCategory(err) != l1.PolicyRejectedOmittedConflict {
		t.Errorf("got %v, want the omission conflict", err)
	}
}

func TestActivatedPolicyBindsLayerZeroRevision(t *testing.T) {
	policy, raw := trustedPolicyFixture(t, policyRules(), []string{"lint"})
	activated, err := l1.LoadTrustedPolicy(policyBinding(policy, raw), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	allowed := evaluateWithRevision(t, activated.Snapshot(), activated.Revision())
	if allowed != l0.EvalOutcomeApprovalRequired {
		t.Errorf("outcome %q, want approval_required", allowed)
	}
	if got := evaluateWithRevision(t, activated.Snapshot(), strings.Repeat("c", 64)); got != l0.EvalOutcomeDenied {
		t.Errorf("outcome %q, want denied for a wrong revision", got)
	}
}

func evaluateWithRevision(t *testing.T, policy schemas.Policy, revision string) l0.EvalOutcome {
	t.Helper()
	envelope := []byte(`{"schema_version":1,"binding_id":"binding-1","operator_policy_revision":"rev-1"}`)
	digest, err := schemas.EnvelopeDigest(envelope, schemas.AuthorityBindingsDigestSpec())
	if err != nil {
		t.Fatal(err)
	}
	authority := l0.VerifiedAuthority{
		ImmediatePrincipal: "agent-1", TenantID: "tenant-1",
		BindingRecord: schemas.AuthorityBindingRecord{
			AuthorityBindingID: "binding-1", AuthorityBindingDigest: digest,
		},
		RawAuthorityEnvelope: envelope, ExpectedResourceGeneration: 1, ObservedResourceGeneration: 1,
		ExpectedPolicyRevision: revision,
	}
	input := l0.PolicyEvalInput{
		Authority: authority, Action: leaf.ActionKindWrite, ResourceID: "repo/main",
		ResourceTenantID: "tenant-1", RegisteredActions: map[leaf.ActionKind]bool{leaf.ActionKindWrite: true},
		Policy: policy, DecisionRef: "dec-1", Profile: l0.DeploymentProfileSolo, Gate: leaf.DecisionGateAction,
	}
	return l0.EvaluatePolicy(input).Outcome
}

func TestPolicyRevisionCanonicalization(t *testing.T) {
	rules := policyRules()
	policy := policyValue(rules, []string{"lint", "test"})
	revision, err := l1.PolicyRevision(policy)
	if err != nil {
		t.Fatal(err)
	}
	if len(revision) != 64 {
		t.Fatalf("revision %q, want a SHA-256 hex digest", revision)
	}
	withDigest := policy
	withDigest.Digest = policyTestDigest
	repeated, err := l1.PolicyRevision(withDigest)
	if err != nil || repeated != revision {
		t.Errorf("got %q, %v, want the digest field excluded", repeated, err)
	}

	first := encodePolicy(t, policyWithDigest(t, policy, revision))
	second := reorderPolicyKeys(t, first)
	decodedFirst := decodePolicy(t, first)
	decodedSecond := decodePolicy(t, second)
	firstRevision, err := l1.PolicyRevision(decodedFirst)
	if err != nil {
		t.Fatal(err)
	}
	secondRevision, err := l1.PolicyRevision(decodedSecond)
	if err != nil {
		t.Fatal(err)
	}
	if firstRevision != secondRevision {
		t.Errorf("key order changed the revision from %q to %q", firstRevision, secondRevision)
	}

	reorderedRules := []schemas.PolicyRule{rules[1], rules[0]}
	changedRules, err := l1.PolicyRevision(policyValue(reorderedRules, []string{"lint", "test"}))
	if err != nil {
		t.Fatal(err)
	}
	if changedRules == revision {
		t.Error("a rule order change kept the revision")
	}
	changedChecks, err := l1.PolicyRevision(policyValue(rules, []string{"lint"}))
	if err != nil {
		t.Fatal(err)
	}
	if changedChecks == revision {
		t.Error("an integration change kept the revision")
	}
}

func policyWithDigest(t *testing.T, policy schemas.Policy, revision leaf.Digest) schemas.Policy {
	t.Helper()
	policy.Digest = revision
	return policy
}

func decodePolicy(t *testing.T, raw []byte) schemas.Policy {
	t.Helper()
	policy, err := schemas.DecodePolicy(raw, schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

// reorderPolicyKeys rewrites a policy object with the keys in a different order.
func reorderPolicyKeys(t *testing.T, raw []byte) []byte {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	order := []string{"integration", "rules", "default_outcome", "digest", "policy_id", "schema_version"}
	var buffer bytes.Buffer
	buffer.WriteString("{")
	for index, key := range order {
		if index > 0 {
			buffer.WriteString(",")
		}
		name, err := json.Marshal(key)
		if err != nil {
			t.Fatal(err)
		}
		buffer.Write(name)
		buffer.WriteString(":")
		buffer.Write(fields[key])
	}
	buffer.WriteString("}")
	return buffer.Bytes()
}

type recordingPolicyLifecycle struct {
	activated []l1.PolicyActivatedRecord
	rejected  []l1.PolicyActivationRejectedRecord
}

func (r *recordingPolicyLifecycle) PolicyActivated(record l1.PolicyActivatedRecord) {
	r.activated = append(r.activated, record)
}

func (r *recordingPolicyLifecycle) PolicyActivationRejected(record l1.PolicyActivationRejectedRecord) {
	r.rejected = append(r.rejected, record)
}

func TestPolicyActivationRecordsAreCorrelatedAndRedacted(t *testing.T) {
	policy, raw := trustedPolicyFixture(t, policyRules(), []string{"lint"})
	const traceID = "trace-policy"
	t.Run("success record", func(t *testing.T) {
		checkActivationRecord(t, policyBinding(policy, raw), policy, traceID)
	})
	t.Run("rejection record", func(t *testing.T) {
		wrong := policyBinding(policy, raw)
		wrong.ExpectedRevision = leaf.Digest(strings.Repeat("d", 64))
		checkRejectionRecord(t, wrong, traceID)
	})
}

func checkActivationRecord(
	t *testing.T, binding l1.TrustedPolicyBinding, policy schemas.Policy, traceID string,
) {
	t.Helper()
	lifecycle := &recordingPolicyLifecycle{}
	if _, err := l1.LoadTrustedPolicy(binding, traceID, lifecycle); err != nil {
		t.Fatal(err)
	}
	if len(lifecycle.activated) != 1 || len(lifecycle.rejected) != 0 {
		t.Fatalf("got %+v, want one activation record", lifecycle)
	}
	activated := lifecycle.activated[0]
	if activated.TraceID != traceID || activated.Tenant != "tenant-1" ||
		activated.Source != l1.PolicySourceInstallation || activated.Generation != 7 ||
		activated.Revision != string(policy.Digest) {
		t.Errorf("got %+v, want the correlated activation", activated)
	}
}

func checkRejectionRecord(t *testing.T, binding l1.TrustedPolicyBinding, traceID string) {
	t.Helper()
	lifecycle := &recordingPolicyLifecycle{}
	if _, err := l1.LoadTrustedPolicy(binding, traceID, lifecycle); err == nil {
		t.Fatal("a wrong revision was accepted")
	}
	if len(lifecycle.rejected) != 1 || len(lifecycle.activated) != 0 {
		t.Fatalf("got %+v, want one rejection record", lifecycle)
	}
	rejected := lifecycle.rejected[0]
	if rejected.TraceID != traceID || rejected.Tenant != "tenant-1" ||
		rejected.Category != l1.PolicyRejectedRevisionMismatch || rejected.Generation != 7 {
		t.Errorf("got %+v, want the correlated rejection", rejected)
	}
	if bytes.Contains([]byte(rejected.Category), []byte("repo/")) {
		t.Error("the rejection carries policy content")
	}
}

func TestSlogPolicyLifecycleNamesAndLevels(t *testing.T) {
	var buffer bytes.Buffer
	lifecycle := l1.SlogPolicyLifecycle{Logger: slog.New(slog.NewJSONHandler(&buffer, nil))}
	lifecycle.PolicyActivated(l1.PolicyActivatedRecord{
		TraceID: "trace-policy", Tenant: "tenant-1", Source: l1.PolicySourceInstallation,
		Generation: 7, Revision: policyTestDigest,
	})
	lifecycle.PolicyActivationRejected(l1.PolicyActivationRejectedRecord{
		TraceID: "trace-policy", Tenant: "tenant-1", Generation: 7, Category: l1.PolicyRejectedRevisionMismatch,
	})
	lines := bytes.Split(bytes.TrimSpace(buffer.Bytes()), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("got %d records, want two", len(lines))
	}
	want := []struct{ message, level string }{
		{"policy.activated", "INFO"},
		{"policy.activation_rejected", "WARN"},
	}
	for index, expected := range want {
		var record map[string]any
		if err := json.Unmarshal(lines[index], &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] != expected.message || record["level"] != expected.level {
			t.Errorf("got %v, want %s at %s", record, expected.message, expected.level)
		}
		if _, found := record["tenant"]; !found {
			t.Errorf("%s lacks the tenant", expected.message)
		}
		if record["trace_id"] != "trace-policy" {
			t.Errorf("%s trace_id = %v; want trace-policy", expected.message, record["trace_id"])
		}
	}
	if bytes.Contains(buffer.Bytes(), []byte("repo/")) {
		t.Error("a record carries policy content")
	}
}
