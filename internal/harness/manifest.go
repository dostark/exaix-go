package harness

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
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

// PruneStrippedFromManifest returns a copy of base without entries matching any path in stripped
// or any descendant beneath a stripped directory path.
func PruneStrippedFromManifest(base l0.TreeManifest, stripped []string) l0.TreeManifest {
	if len(stripped) == 0 || len(base.Entries) == 0 {
		return base
	}
	kept := make([]l0.TreeEntry, 0, len(base.Entries))
	for _, entry := range base.Entries {
		if isStrippedPath(entry.Path, stripped) {
			continue
		}
		kept = append(kept, entry)
	}
	return l0.TreeManifest{
		ObjectFormat: base.ObjectFormat,
		Entries:      kept,
	}
}

// RestoreStrippedEntries restores stripped base entries into candidate when the harness did not
// recreate them, so post-exit scope diffing and Git commits preserve repo config files untouched.
func RestoreStrippedEntries(base, candidate l0.TreeManifest, stripped []string) l0.TreeManifest {
	if len(stripped) == 0 || len(base.Entries) == 0 {
		return candidate
	}
	present := make(map[string]struct{}, len(candidate.Entries))
	for _, entry := range candidate.Entries {
		present[entry.Path] = struct{}{}
	}
	merged := slices.Clone(candidate.Entries)
	added := false
	for _, entry := range base.Entries {
		if !isStrippedPath(entry.Path, stripped) {
			continue
		}
		if _, exists := present[entry.Path]; exists {
			continue
		}
		merged = append(merged, entry)
		added = true
	}
	if !added {
		return candidate
	}
	slices.SortFunc(merged, func(a, b l0.TreeEntry) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return l0.TreeManifest{
		ObjectFormat: candidate.ObjectFormat,
		Entries:      merged,
	}
}

func isStrippedPath(path string, stripped []string) bool {
	for _, s := range stripped {
		if path == s || strings.HasPrefix(path, s+"/") {
			return true
		}
	}
	return false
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
