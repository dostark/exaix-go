package harness

import (
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/schemas"
)

const testDigestImage = "ghcr.io/exaix/worker-claude@sha256:" +
	"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestLoadManifest(t *testing.T) {
	t.Parallel()

	validYAML := `
schema_version: 1
id: claude-code
kind: cli_delegate
transport: acp
isolation_mode: container_uds_proxy
worker_image: "` + testDigestImage + `"
binary: claude-agent-acp
prompt_delivery: acp_session
uds_proxy_env:
  ANTHROPIC_BASE_URL: "http://127.0.0.1:{{.ProxyPort}}/anthropic"
strip_repo_paths:
  - ".claude"
  - ".custom-agent"
quota_signals:
  exit_codes: [42]
  json_error_types: ["rate_limit_error"]
  stderr_footer_regex: ["5-hour.*limit", "HTTP 429"]
billing_mode: subscription
`
	m, err := LoadManifest([]byte(validYAML))
	if err != nil {
		t.Fatalf("LoadManifest valid: %v", err)
	}
	if m.ID != "claude-code" {
		t.Fatalf("ID = %q, want claude-code", m.ID)
	}

	effective := EffectiveStripRepoPaths(m)
	wantPaths := []string{
		".claude", ".codex", ".cursorrules", ".clinerules", ".mcp.json", ".opencode", ".custom-agent",
	}
	for _, want := range wantPaths {
		if !slices.Contains(effective, want) {
			t.Errorf("EffectiveStripRepoPaths missing %q: %v", want, effective)
		}
	}
	if count := slices.Index(effective, ".claude"); count < 0 ||
		slices.Index(effective[count+1:], ".claude") >= 0 {
		t.Errorf("EffectiveStripRepoPaths duplicated .claude: %v", effective)
	}

	tests := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name: "invalid stderr_footer_regex rejected",
			yaml: `
schema_version: 1
id: claude-code
transport: cli_exec
isolation_mode: host_delegate_opt_in
binary: claude
quota_signals:
  stderr_footer_regex: ["[unclosed"]
`,
			wantErr: "stderr_footer_regex",
		},
		{
			name: "cli_exec with acp_session prompt delivery rejected",
			yaml: `
schema_version: 1
id: claude-code
transport: cli_exec
isolation_mode: host_delegate_opt_in
binary: claude
prompt_delivery: acp_session
`,
			wantErr: "prompt_delivery",
		},
		{
			name: "tag-only worker_image in Mode A rejected",
			yaml: `
schema_version: 1
id: claude-code
transport: acp
isolation_mode: container_uds_proxy
worker_image: "ghcr.io/exaix/worker-claude:v1"
binary: claude-agent-acp
`,
			wantErr: "tag_only_image_refused",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, loadErr := LoadManifest([]byte(tt.yaml))
			if loadErr == nil {
				t.Fatalf("LoadManifest succeeded, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(loadErr.Error(), tt.wantErr) {
				t.Fatalf("error = %q, want substring %q", loadErr.Error(), tt.wantErr)
			}
		})
	}
}

func TestValidateManifestDirect(t *testing.T) {
	t.Parallel()

	m := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "codex",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeContainerUDSProxy,
		WorkerImage:    "codex:latest",
		Binary:         "codex",
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		BillingMode:    schemas.HarnessBillingModeAPIMetered,
	}
	if err := ValidateManifest(m); err == nil {
		t.Fatal("ValidateManifest accepted tag-only Mode A worker_image")
	}
}

func TestFixValidateManifestDirectEnumsAndBounds(t *testing.T) {
	t.Parallel()

	baseValid := func() schemas.HarnessManifest {
		return schemas.HarnessManifest{
			SchemaVersion:  schemas.HarnessManifestSchemaVersion,
			ID:             "codex",
			Kind:           schemas.HarnessKindCLIDelegate,
			Transport:      schemas.HarnessTransportCLIExec,
			IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
			Binary:         "codex",
			PromptDelivery: schemas.HarnessPromptDeliveryStdin,
			BillingMode:    schemas.HarnessBillingModeAPIMetered,
		}
	}

	if err := ValidateManifest(baseValid()); err != nil {
		t.Fatalf("ValidateManifest(baseValid) unexpected error: %v", err)
	}

	tests := []struct {
		name    string
		mutate  func(*schemas.HarnessManifest)
		wantSub string
	}{
		{
			name:    "invalid kind",
			mutate:  func(m *schemas.HarnessManifest) { m.Kind = "unknown_kind" },
			wantSub: "kind",
		},
		{
			name:    "empty kind",
			mutate:  func(m *schemas.HarnessManifest) { m.Kind = "" },
			wantSub: "kind",
		},
		{
			name:    "invalid prompt_delivery",
			mutate:  func(m *schemas.HarnessManifest) { m.PromptDelivery = "carrier_pigeon" },
			wantSub: "prompt_delivery",
		},
		{
			name:    "empty prompt_delivery",
			mutate:  func(m *schemas.HarnessManifest) { m.PromptDelivery = "" },
			wantSub: "prompt_delivery",
		},
		{
			name:    "invalid billing_mode",
			mutate:  func(m *schemas.HarnessManifest) { m.BillingMode = "free_forever" },
			wantSub: "billing_mode",
		},
		{
			name:    "empty billing_mode",
			mutate:  func(m *schemas.HarnessManifest) { m.BillingMode = "" },
			wantSub: "billing_mode",
		},
		{
			name:    "invalid question_bridge.mode",
			mutate:  func(m *schemas.HarnessManifest) { m.QuestionBridge.Mode = "telepathy" },
			wantSub: "question_bridge.mode",
		},
		{
			name:    "negative stdin_idle_timeout_sec",
			mutate:  func(m *schemas.HarnessManifest) { m.QuestionBridge.StdinIdleTimeoutSec = -1 },
			wantSub: "stdin_idle_timeout_sec",
		},
		{
			name:    "stdin_idle_timeout_sec above 3600",
			mutate:  func(m *schemas.HarnessManifest) { m.QuestionBridge.StdinIdleTimeoutSec = 3601 },
			wantSub: "stdin_idle_timeout_sec",
		},
		{
			name:    "negative max_question_rounds_per_run",
			mutate:  func(m *schemas.HarnessManifest) { m.QuestionBridge.MaxQuestionRoundsPerRun = -1 },
			wantSub: "max_question_rounds_per_run",
		},
		{
			name:    "max_question_rounds_per_run above 10",
			mutate:  func(m *schemas.HarnessManifest) { m.QuestionBridge.MaxQuestionRoundsPerRun = 11 },
			wantSub: "max_question_rounds_per_run",
		},
		{
			name:    "quota_signals.exit_codes below 1",
			mutate:  func(m *schemas.HarnessManifest) { m.QuotaSignals.ExitCodes = []int{0} },
			wantSub: "exit_codes",
		},
		{
			name:    "quota_signals.exit_codes above 255",
			mutate:  func(m *schemas.HarnessManifest) { m.QuotaSignals.ExitCodes = []int{256} },
			wantSub: "exit_codes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := baseValid()
			tt.mutate(&m)
			err := ValidateManifest(m)
			if err == nil {
				t.Fatalf("ValidateManifest accepted invalid struct (%s), want error containing %q", tt.name, tt.wantSub)
			}
			if !strings.Contains(err.Error(), tt.wantSub) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tt.wantSub)
			}
		})
	}
}

func TestRestoreStrippedEntries(t *testing.T) {
	t.Parallel()
	const (
		oid1 = l0.GitOID("1111111111111111111111111111111111111111")
		oid2 = l0.GitOID("2222222222222222222222222222222222222222")
		oid3 = l0.GitOID("3333333333333333333333333333333333333333")
		oid4 = l0.GitOID("4444444444444444444444444444444444444444")
	)
	base := l0.TreeManifest{
		ObjectFormat: l0.GitObjectFormatSHA1,
		Entries: []l0.TreeEntry{
			{Path: ".mcp.json", Kind: l0.TreeEntryKindFile, Mode: 0o100644, GitOID: oid1},
			{Path: "src/a.txt", Kind: l0.TreeEntryKindFile, Mode: 0o100644, GitOID: oid2},
		},
	}
	candidateAbsent := l0.TreeManifest{
		ObjectFormat: l0.GitObjectFormatSHA1,
		Entries: []l0.TreeEntry{
			{Path: "src/a.txt", Kind: l0.TreeEntryKindFile, Mode: 0o100644, GitOID: oid3},
		},
	}
	restored := RestoreStrippedEntries(base, candidateAbsent, []string{".mcp.json"})
	if len(restored.Entries) != 2 || restored.Entries[0].Path != ".mcp.json" ||
		restored.Entries[0].GitOID != base.Entries[0].GitOID {
		t.Fatalf("RestoreStrippedEntries absent = %+v, want .mcp.json restored", restored.Entries)
	}

	// If a delegate recreated .mcp.json with modified content, preserve its entry so scope check catches it.
	candidateRecreated := l0.TreeManifest{
		ObjectFormat: l0.GitObjectFormatSHA1,
		Entries: []l0.TreeEntry{
			{Path: ".mcp.json", Kind: l0.TreeEntryKindFile, Mode: 0o100644, GitOID: oid4},
			{Path: "src/a.txt", Kind: l0.TreeEntryKindFile, Mode: 0o100644, GitOID: oid3},
		},
	}
	kept := RestoreStrippedEntries(base, candidateRecreated, []string{".mcp.json"})
	if len(kept.Entries) != 2 || kept.Entries[0].GitOID != oid4 {
		t.Fatalf("RestoreStrippedEntries recreated = %+v, want delegate entry preserved", kept.Entries)
	}
}
