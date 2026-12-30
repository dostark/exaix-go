package harness

import (
	"slices"
	"strings"
	"testing"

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
