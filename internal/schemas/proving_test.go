package schemas

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProvingSchemasRegistered(t *testing.T) {
	t.Parallel()
	decoders := Decoders()
	required := []string{
		"guardrail.GuardrailSeveritySchema",
		"guardrail.GuardrailPolicySchema",
		"guardrail.GuardrailConfigSchema",
		"opencode_config.OpencodePermissionValueSchema",
		"step_manifest.StepManifestSchema",
	}
	for _, name := range required {
		if _, ok := decoders[name]; !ok {
			t.Fatalf("Decoders() missing proving schema %q", name)
		}
	}
}

func TestProvingStepManifestRealFile(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("testdata", "proving", "step_manifest.yaml"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	got, err := DecodeStepManifest(raw, DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeStepManifest: %v", err)
	}
	if got.Step != 5 || got.AgentRole != "senior-coder" || got.Portal != "exaix-self" {
		t.Fatalf("unexpected manifest: %+v", got)
	}
}

func TestProvingGuardrailConfigRealFile(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("testdata", "proving", "guardrail_config.toml"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	got, err := DecodeGuardrailConfig(raw, DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeGuardrailConfig: %v", err)
	}
	if !got.Enabled || got.CheckIntervalIterations != 1 || !got.ScreenFinalOutput || len(got.Policies) != 1 {
		t.Fatalf("unexpected guardrail config: %+v", got)
	}
	if got.Policies[0].ModelSlot != "fast" || got.Policies[0].Severity != GuardrailSeverityBlock {
		t.Fatalf("unexpected policy defaults: %+v", got.Policies[0])
	}
}

func TestProvingOpencodePermissionValue(t *testing.T) {
	t.Parallel()
	decoder := Decoders()["opencode_config.OpencodePermissionValueSchema"]
	val, err := decoder([]byte(`"ask"`), DefaultLimits())
	if err != nil || val != OpencodePermissionAsk {
		t.Fatalf("got (%v, %v), want (%q, nil)", val, err, OpencodePermissionAsk)
	}
	if _, err := decoder([]byte(`"bogus"`), DefaultLimits()); err == nil {
		t.Fatal("accepted invalid opencode permission value")
	}
}
