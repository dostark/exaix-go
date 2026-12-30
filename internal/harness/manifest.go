package harness

import (
	"fmt"
	"regexp"

	"github.com/dostark/exaix-go/internal/schemas"
)

// DefaultStripRepoPaths returns the default set of untrusted repository config paths
// stripped from an isolated worktree before launching any external harness.
func DefaultStripRepoPaths() []string {
	return []string{
		".claude",
		".codex",
		".cursorrules",
		".clinerules",
		".mcp.json",
		".opencode",
	}
}

// EffectiveStripRepoPaths returns the deduplicated union of DefaultStripRepoPaths and
// the manifest's configured StripRepoPaths in deterministic order.
func EffectiveStripRepoPaths(m schemas.HarnessManifest) []string {
	defaults := DefaultStripRepoPaths()
	seen := make(map[string]struct{}, len(defaults)+len(m.StripRepoPaths))
	out := make([]string, 0, len(defaults)+len(m.StripRepoPaths))
	for _, p := range defaults {
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	for _, p := range m.StripRepoPaths {
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}

// LoadManifest decodes a YAML HarnessManifest and runs pure semantic validation.
func LoadManifest(raw []byte) (schemas.HarnessManifest, error) {
	m, err := schemas.DecodeHarnessManifest(raw, schemas.DefaultLimits())
	if err != nil {
		return schemas.HarnessManifest{}, fmt.Errorf("decode harness manifest: %w", err)
	}
	if err := ValidateManifest(m); err != nil {
		return schemas.HarnessManifest{}, err
	}
	return m, nil
}

// ValidateManifest validates structural and semantic invariants of a HarnessManifest.
func ValidateManifest(m schemas.HarnessManifest) error {
	if err := schemas.ValidateHarnessManifest(m); err != nil {
		return fmt.Errorf("validate harness manifest: %w", err)
	}
	if m.Transport == schemas.HarnessTransportCLIExec &&
		m.PromptDelivery == schemas.HarnessPromptDeliveryACPSession {
		return fmt.Errorf(
			"validate harness manifest %q: prompt_delivery %q is incompatible with transport %q",
			m.ID, m.PromptDelivery, m.Transport,
		)
	}
	for i, pattern := range m.QuotaSignals.StderrFooterRegex {
		if pattern == "" {
			return fmt.Errorf(
				"validate harness manifest %q: quota_signals.stderr_footer_regex[%d] must be non-empty",
				m.ID, i,
			)
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf(
				"validate harness manifest %q: quota_signals.stderr_footer_regex[%d]: %w",
				m.ID, i, err,
			)
		}
	}
	return nil
}
