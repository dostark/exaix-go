package schemas

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const (
	policyDecoder    = "guardrail.GuardrailPolicySchema"
	guardrailDecoder = "guardrail.GuardrailConfigSchema"
	severityDecoder  = "guardrail.GuardrailSeveritySchema"
)

func TestProvingDecodersUseSourceFixtures(t *testing.T) {
	t.Parallel()
	policy := GuardrailPolicy{
		PolicyID: "safety-policy", Description: "Detect harmful content in agent output",
		Blueprint: "guardrail/safety", ModelSlot: "fast", Severity: "block",
	}
	tests := []struct {
		name, decoder, file string
		want                any
	}{
		{"policy", policyDecoder, "guardrail_policy.toml", policy},
		{"default config", guardrailDecoder, "guardrail_defaults.toml", GuardrailConfig{
			Policies: []GuardrailPolicy{}, CheckIntervalIterations: 1, ScreenFinalOutput: true,
		}},
		{"documented config", guardrailDecoder, "guardrail_config.toml", GuardrailConfig{
			Policies: []GuardrailPolicy{policy}, CheckIntervalIterations: 1, ScreenFinalOutput: true,
		}},
		{"explicit config", guardrailDecoder, "guardrail_explicit.toml", GuardrailConfig{
			Enabled: true, CheckIntervalIterations: 2, Policies: []GuardrailPolicy{{
				PolicyID: "test-policy", Description: "Test policy", Blueprint: "test-blueprint",
				ModelSlot: "fast", Severity: "block",
			}},
		}},
		{"severity", severityDecoder, "guardrail_severity.json", GuardrailSeverity("warn")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.Join("testdata", "proving", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			got, err := registeredDecoder(t, tc.decoder)(raw, DefaultLimits())
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("decoded %s as %#v, error %v, want %#v", tc.file, got, err, tc.want)
			}
		})
	}
}

func TestProvingDecoderContracts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, decoder, raw, path string
		code                     IssueCode
	}{
		{"wrong severity", severityDecoder, `"bad"`, "", "invalid_value"},
		{
			"policy slot", policyDecoder,
			"policy_id='p'\ndescription='d'\nblueprint='b'\nmodel_slot='bad'", "model_slot", "invalid_value",
		},
		{
			"policy item", guardrailDecoder,
			"[[policies]]\npolicy_id='p'\ndescription='d'\nblueprint='b'\nseverity='bad'",
			"policies[0].severity", "invalid_value",
		},
		{"zero interval", guardrailDecoder, "check_interval_iterations=0", "check_interval_iterations", "too_small"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := registeredDecoder(t, tc.decoder)([]byte(tc.raw), DefaultLimits())
			validation, ok := errors.AsType[*ValidationError](err)
			if !ok || len(validation.Issues) != 1 {
				t.Fatalf("got %v, want one issue", err)
			}
			issue := validation.Issues[0]
			if issue.Code != tc.code || issue.Path.String() != tc.path {
				t.Fatalf("got %+v, want %q at %q", issue, tc.code, tc.path)
			}
		})
	}
}

func registeredDecoder(t *testing.T, name string) Decoder {
	t.Helper()
	decoder, ok := Decoders()[name]
	if !ok {
		t.Fatalf("missing decoder %q", name)
	}
	return decoder
}
