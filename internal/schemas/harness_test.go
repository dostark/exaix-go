package schemas

import (
	"errors"
	"strings"
	"testing"
)

const testValidImageDigest = "ghcr.io/exaix/worker-claude@sha256:" +
	"1111111111111111111111111111111111111111111111111111111111111111"

func TestDecodeHarnessManifest(t *testing.T) {
	t.Parallel()

	validModeA := `
schema_version: 1
id: claude-code
kind: cli_delegate
transport: acp
isolation_mode: container_uds_proxy
worker_image: "` + testValidImageDigest + `"
binary: claude-agent-acp
args: []
prompt_delivery: acp_session
uds_proxy_env:
  ANTHROPIC_BASE_URL: "http://127.0.0.1:{{.ProxyPort}}/anthropic"
strip_repo_paths:
  - ".claude"
  - ".mcp.json"
quota_signals:
  exit_codes: [42, 75]
  json_error_types: ["rate_limit_error", "quota_exceeded"]
  stderr_footer_regex: ["5-hour.*limit", "HTTP 429"]
question_bridge:
  mode: acp_elicitation
  stdin_idle_timeout_sec: 20
  max_question_rounds_per_run: 3
memory_bridge:
  ephemeral_home: true
  inject_okf_path: ".claude/memory/EXAIX_OKF.md"
  capture_globs: [".claude/projects/*/memory/*.md"]
billing_mode: subscription
`

	got, err := DecodeHarnessManifest([]byte(validModeA), DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeHarnessManifest valid Mode A: %v", err)
	}
	if got.ID != "claude-code" || got.Transport != HarnessTransportACP ||
		got.IsolationMode != HarnessIsolationModeContainerUDSProxy {
		t.Fatalf("unexpected decoded manifest: %+v", got)
	}
	if got.WorkerImage != testValidImageDigest {
		t.Fatalf("WorkerImage = %q, want %q", got.WorkerImage, testValidImageDigest)
	}
	if got.BillingMode != HarnessBillingModeSubscription {
		t.Fatalf("BillingMode = %q, want %q", got.BillingMode, HarnessBillingModeSubscription)
	}
	if !got.MemoryBridge.EphemeralHome {
		t.Fatal("MemoryBridge.EphemeralHome = false, want true")
	}

	validModeB := `
schema_version: 1
id: codex-cli
transport: cli_exec
isolation_mode: host_delegate_opt_in
binary: codex
args: ["--print"]
billing_mode: subscription
`
	gotB, err := DecodeHarnessManifest([]byte(validModeB), DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeHarnessManifest valid Mode B: %v", err)
	}
	if gotB.Kind != HarnessKindCLIDelegate || gotB.PromptDelivery != HarnessPromptDeliveryStdin {
		t.Fatalf("unexpected Mode B defaults: kind=%q prompt_delivery=%q", gotB.Kind, gotB.PromptDelivery)
	}
}

func TestDecodeHarnessManifestRejectsInvalid(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		yaml    string
		wantSub string
	}{
		{
			name: "tag-only Mode A worker_image refused",
			yaml: `
schema_version: 1
id: claude-code
transport: acp
isolation_mode: container_uds_proxy
worker_image: "ghcr.io/exaix/worker-claude:latest"
binary: claude-agent-acp
`,
			wantSub: "tag_only_image_refused",
		},
		{
			name: "missing Mode A worker_image refused",
			yaml: `
schema_version: 1
id: claude-code
transport: acp
isolation_mode: container_uds_proxy
binary: claude-agent-acp
`,
			wantSub: "tag_only_image_refused",
		},
		{
			name: "invalid transport refused",
			yaml: `
schema_version: 1
id: claude-code
transport: ssh
isolation_mode: host_delegate_opt_in
binary: claude
`,
			wantSub: "transport",
		},
		{
			name: "invalid isolation_mode refused",
			yaml: `
schema_version: 1
id: claude-code
transport: acp
isolation_mode: host_direct
binary: claude
`,
			wantSub: "isolation_mode",
		},
		{
			name: "unknown top-level key refused",
			yaml: `
schema_version: 1
id: claude-code
transport: acp
isolation_mode: host_delegate_opt_in
binary: claude
extra_field: true
`,
			wantSub: "extra_field",
		},
		{
			name: "traversal in strip_repo_paths refused",
			yaml: `
schema_version: 1
id: claude-code
transport: acp
isolation_mode: host_delegate_opt_in
binary: claude
strip_repo_paths: ["../outside"]
`,
			wantSub: "strip_repo_paths",
		},
		{
			name: "absolute strip_repo_paths refused",
			yaml: `
schema_version: 1
id: claude-code
transport: acp
isolation_mode: host_delegate_opt_in
binary: claude
strip_repo_paths: ["/etc/passwd"]
`,
			wantSub: "strip_repo_paths",
		},
		{
			name: "invalid schema_version refused",
			yaml: `
schema_version: 2
id: claude-code
transport: acp
isolation_mode: host_delegate_opt_in
binary: claude
`,
			wantSub: "schema_version",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, decErr := DecodeHarnessManifest([]byte(tt.yaml), DefaultLimits())
			if decErr == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantSub)
			}
			if !strings.Contains(decErr.Error(), tt.wantSub) {
				t.Fatalf("error = %q, want substring %q", decErr.Error(), tt.wantSub)
			}
		})
	}
}

func TestFixHarnessCaptureGlobsRejected(t *testing.T) {
	t.Parallel()

	badGlobs := []struct {
		name string
		glob string
	}{
		{name: "path traversal", glob: "../../../../etc/passwd"},
		{name: "absolute path", glob: "/etc/shadow"},
		{name: "control character", glob: "bad\x00glob"},
	}

	for _, tt := range badGlobs {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := HarnessManifest{
				SchemaVersion:  HarnessManifestSchemaVersion,
				ID:             "claude-code",
				Kind:           HarnessKindCLIDelegate,
				Transport:      HarnessTransportACP,
				IsolationMode:  HarnessIsolationModeHostDelegateOptIn,
				Binary:         "claude",
				PromptDelivery: HarnessPromptDeliveryACPSession,
				BillingMode:    HarnessBillingModeAPIMetered,
				MemoryBridge: HarnessMemoryBridge{
					EphemeralHome: true,
					CaptureGlobs:  []string{tt.glob},
				},
			}
			err := ValidateHarnessManifest(m)
			if err == nil {
				t.Fatalf("ValidateHarnessManifest accepted unsafe capture_globs %q", tt.glob)
			}
			if !strings.Contains(err.Error(), "capture_globs") {
				t.Fatalf("error = %q, want substring %q", err.Error(), "capture_globs")
			}
		})
	}

	yamlTraversal := `
schema_version: 1
id: claude-code
transport: acp
isolation_mode: host_delegate_opt_in
binary: claude
memory_bridge:
  capture_globs: ["../../../../etc/passwd"]
`
	if _, err := DecodeHarnessManifest([]byte(yamlTraversal), DefaultLimits()); err == nil ||
		!strings.Contains(err.Error(), "capture_globs") {
		t.Fatalf("DecodeHarnessManifest error = %v, want capture_globs rejection", err)
	}
}

func TestHandoverPacketDecodeAndSizeBound(t *testing.T) {
	t.Parallel()

	pkt := HandoverPacket{
		SchemaVersion:      HandoverPacketSchemaVersion,
		RunID:              "run_01JTEST",
		TraceID:            "tr_01JTEST",
		HandoverSeq:        1,
		FailoverCount:      1,
		TriedHarnesses:     []string{"claude-code"},
		QuestionRoundCount: 0,
		Trigger:            HandoverTriggerQuotaExceeded,
		FromHarness:        "claude-code",
		ToHarness:          "codex-cli",
		Tier:               "workhorse",
		SensitivityTaint:   HandoverTaintNone,
		Goal:               "Fix token expiry race",
		WorkspaceSnapshot: HandoverWorkspaceSnapshot{
			DirtyFiles:      []string{"internal/auth/refresh.go"},
			DiffStat:        "1 file changed, 10 insertions(+)",
			FastProbeStatus: "ok",
		},
		ReviewAnnotations: []HandoverReviewAnnotation{
			{File: "internal/auth/refresh.go", Line: 72, Comment: "Use CAS", Author: "principal:alice@acme.io"},
		},
		SteeringDirectives: []HandoverSteeringDirective{
			{Seq: 1, Actor: "principal:alice@acme.io", Directive: "Preserve v1 cookies"},
		},
		BudgetRemaining: &HandoverBudget{MaxUSD: 3.40, MaxWallSeconds: 1200},
	}

	raw, err := EncodeHandoverPacket(pkt)
	if err != nil {
		t.Fatalf("EncodeHandoverPacket: %v", err)
	}
	if len(raw) > MaxHandoverPacketBytes {
		t.Fatalf("encoded packet len = %d, exceeds %d", len(raw), MaxHandoverPacketBytes)
	}

	decoded, err := DecodeHandoverPacket(raw, DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeHandoverPacket: %v", err)
	}
	if decoded.RunID != pkt.RunID || len(decoded.SteeringDirectives) != 1 || len(decoded.ReviewAnnotations) != 1 {
		t.Fatalf("round-trip mismatch: %+v", decoded)
	}

	// Enforce 32 KiB bound on encode.
	oversized := pkt
	oversized.LatestEvidenceTail = strings.Repeat("x", MaxHandoverPacketBytes+1)
	if _, err := EncodeHandoverPacket(oversized); err == nil {
		t.Fatal("EncodeHandoverPacket accepted packet exceeding 32 KiB")
	}

	// Enforce 32 KiB bound on decode.
	oversizedJSON := []byte(`{"schema_version":1,"run_id":"r","handover_seq":1,"trigger":"quota_exceeded",` +
		`"from_harness":"a","tier":"workhorse","sensitivity_taint":"none","goal":"` +
		strings.Repeat("a", MaxHandoverPacketBytes) + `"}`)
	if _, err := DecodeHandoverPacket(oversizedJSON, DefaultLimits()); err == nil {
		t.Fatal("DecodeHandoverPacket accepted payload exceeding 32 KiB")
	}

	// Enforce max 2 failover hops.
	tooManyHops := pkt
	tooManyHops.FailoverCount = MaxHandoverFailoverHops + 1
	if _, err := EncodeHandoverPacket(tooManyHops); err == nil {
		t.Fatal("EncodeHandoverPacket accepted failover_count > 2")
	}

	// Unknown field rejected.
	unknownField := []byte(`{"schema_version":1,"run_id":"r","handover_seq":1,"trigger":"quota_exceeded",` +
		`"from_harness":"a","tier":"workhorse","sensitivity_taint":"none","goal":"g","unknown":1}`)
	if _, err := DecodeHandoverPacket(unknownField, DefaultLimits()); err == nil {
		t.Fatal("DecodeHandoverPacket accepted unknown field")
	}
}

func TestDelegatesConfigDefaultsAndValidation(t *testing.T) {
	t.Parallel()

	// Omitted [delegates] defaults enabled = false.
	cfgOmitted := mustDecodeConfig(t, []byte("[system]\n"))
	if cfgOmitted.Delegates.Enabled {
		t.Fatal("Delegates.Enabled = true when [delegates] omitted, want false")
	}

	// Empty [delegates] defaults enabled = false.
	cfgEmpty := mustDecodeConfig(t, []byte("[system]\n[delegates]\n"))
	if cfgEmpty.Delegates.Enabled {
		t.Fatal("Delegates.Enabled = true for empty [delegates], want false")
	}

	// Explicit [delegates] enabled = true.
	cfgEnabled := mustDecodeConfig(t, []byte("[system]\n[delegates]\nenabled = true\n"))
	if !cfgEnabled.Delegates.Enabled {
		t.Fatal("Delegates.Enabled = false when enabled = true, want true")
	}

	// Explicit [delegates] enabled = false.
	cfgDisabled := mustDecodeConfig(t, []byte("[system]\n[delegates]\nenabled = false\n"))
	if cfgDisabled.Delegates.Enabled {
		t.Fatal("Delegates.Enabled = true when enabled = false, want false")
	}

	// Invalid type and unknown keys rejected.
	for _, tt := range []struct {
		name string
		toml string
		path string
	}{
		{name: "non-bool enabled", toml: "[system]\n[delegates]\nenabled = \"yes\"\n", path: "delegates.enabled"},
		{name: "unknown key", toml: "[system]\n[delegates]\nunknown = true\n", path: "delegates"},
		{name: "non-table section", toml: "delegates = true\n[system]\n", path: "delegates"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := DecodeConfig([]byte(tt.toml), DefaultLimits())
			invalid, ok := errors.AsType[*ValidationError](err)
			if !ok || len(invalid.Issues) == 0 || invalid.Issues[0].Path.String() != tt.path {
				t.Fatalf("DecodeConfig error = %v, want ValidationError at %q", err, tt.path)
			}
		})
	}
}
