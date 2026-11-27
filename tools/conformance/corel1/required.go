// Package corel1 defines the published Core Layer 1 replay obligations.
//
// Boundary: tool. Both replay and inventory close verify the same exact case set.
package corel1

// RequiredCaseIDs lists the exact seeded generation cases.
func RequiredCaseIDs() []string {
	return []string{
		"config-explicit-root",
		"config-explicit-root-alternate",
		"config-invalid-field",
		"journal-chained-rows",
		"blueprint-yaml-optional",
		"blueprint-yaml-configured-model",
		"blueprint-yaml-explicit",
		"blueprint-plain-markdown",
		"blueprint-retired-toml",
		"blueprint-unknown-fields",
		"blueprint-invalid-frontmatter",
		"blueprint-invalid-yaml",
		"blueprint-empty-frontmatter",
		"blueprint-crlf-is-plain",
		"blueprint-frontmatter-list",
		"blueprint-missing-role",
		"context-budget-and-order",
		"context-drop-largest",
		"context-drop-oldest",
		"context-truncate-each",
		"context-truncate-each-partial",
		"context-truncate-each-insufficient",
		"context-truncate-each-exact-100",
		"context-exact-fit",
		"context-per-file-cap",
		"context-fractional-margin",
		"context-local-agent",
		"context-unicode-estimate",
		"context-missing-and-empty",
		"process-request-outcomes",
		"config-toml-writes",
		"prompt-budget-enforced",
		"prompt-budget-disabled",
		"blueprint-fragments",
		"context-card-notes",
	}
}
