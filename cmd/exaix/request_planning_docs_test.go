package main

import (
	"os"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestRequestPlanningGuideExamples(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../docs/request-planning.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	request := fencedBlock(t, text, "markdown")
	if parsed, err := l0.ParseRequestFile(request); err != nil || parsed.Frontmatter.AgentRole == nil ||
		*parsed.Frontmatter.AgentRole != "default" || parsed.Frontmatter.Portal == nil {
		t.Fatalf("request example does not parse: %v (%+v)", err, parsed.Frontmatter)
	}
	planJSON := fencedBlock(t, text, "json")
	if _, err := schemas.DecodePlan([]byte(planJSON), schemas.DefaultLimits()); err != nil {
		t.Fatalf("plan example does not decode: %v", err)
	}
	for _, reason := range []string{
		"flow_unsupported", "request_empty", "request_too_large", "frontmatter_invalid",
		"missing_trace_id", "portal_binding_missing", "symlink_refused", "duplicate_ingress",
		"planning_unavailable", "plan_image_invalid", "plan_validation_failed",
		"backend_unqualified", "budget_exceeded", "classification_exceeds_destination",
		"prompt_budget_exceeded", "skill_load_failed", "portal_binding_stale", "awaiting_plan_approval",
	} {
		if !strings.Contains(text, reason) {
			t.Fatalf("guide omits refusal reason %q", reason)
		}
	}
}

// fencedBlock returns the body of the first fenced block with one language.
func fencedBlock(t *testing.T, text, language string) string {
	t.Helper()
	marker := "```" + language + "\n"
	start := strings.Index(text, marker)
	if start < 0 {
		t.Fatalf("missing %s block", language)
	}
	rest := text[start+len(marker):]
	body, _, found := strings.Cut(rest, "```")
	if !found {
		t.Fatalf("unterminated %s block", language)
	}
	return body
}
