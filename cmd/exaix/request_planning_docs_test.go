package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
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

func TestRequestPlanningDocsMatchTheBinary(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../docs/request-planning.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	assertDocumentedRequestInvocations(t, text)
	assertDocumentedRequestRuns(t, buildBinary(t))
	assertDocumentedSkipReasons(t, text)
	assertDocumentedToolNames(t, text)
	assertDocumentedAnalysisModesAndFlags(t, text)
}

func assertDocumentedRequestInvocations(t *testing.T, text string) {
	t.Helper()
	documented := 0
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "exactl request create ") {
			continue
		}
		documented++
		args := strings.Fields(strings.TrimPrefix(line, "exactl "))
		if _, ok := parseRequestCreateOptions(args[2:]); !ok {
			t.Errorf("documented invocation does not parse: %q", line)
		}
	}
	if documented < 5 {
		t.Fatalf("documented request create invocations = %d, want at least 5", documented)
	}
}

func assertDocumentedRequestRuns(t *testing.T, binary string) {
	t.Helper()
	for _, invocation := range [][]string{
		{"request", "create", "--file", "request.md", "--agent", "default"},
		{"request", "create", "--file", "request.md", "--agent", "default", "--analyze", "--engine", "llm"},
	} {
		assertDocumentedRequestRun(t, binary, invocation)
	}
}

func assertDocumentedRequestRun(t *testing.T, binary string, invocation []string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "exa.config.toml"),
		[]byte("[system]\nroot = \".\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "request.md"),
		[]byte("Implement the login page with tests.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), controllerBinary(binary), invocation...)
	command.Dir = root
	output, runErr := command.CombinedOutput()
	if runErr != nil || !strings.Contains(string(output), "request.created") {
		t.Fatalf("documented %v failed: %v\n%s", invocation, runErr, output)
	}
}

func assertDocumentedSkipReasons(t *testing.T, text string) {
	t.Helper()
	for _, reason := range []string{
		"provider_unsupported", "no_portal", "portal_read_denied", "guardrail_unported",
		"no_granted_tools", "classification_exceeds_destination",
	} {
		if !strings.Contains(text, reason) {
			t.Errorf("guide omits planning tool skip reason %q", reason)
		}
	}
	for _, kept := range []leaf.PlanningToolsSkipReason{
		leaf.PlanningToolsSkipReasonProviderUnsupported, leaf.PlanningToolsSkipReasonNoPortal,
		leaf.PlanningToolsSkipReasonPortalReadDenied,
	} {
		if _, parseErr := leaf.ParsePlanningToolsSkipReason(string(kept)); parseErr != nil {
			t.Errorf("leaf vocabulary rejects documented skip reason %q: %v", kept, parseErr)
		}
	}
}

func assertDocumentedToolNames(t *testing.T, text string) {
	t.Helper()
	for _, tool := range l0.PlanningToolCatalog() {
		markdown := "`" + tool.Name + "`"
		if !strings.Contains(text, markdown) {
			t.Errorf("guide omits planning tool %s", markdown)
		}
	}
}

func assertDocumentedAnalysisModesAndFlags(t *testing.T, text string) {
	t.Helper()
	for _, mode := range []leaf.AnalysisMode{
		leaf.AnalysisModeHeuristic, leaf.AnalysisModeLLM, leaf.AnalysisModeHybrid,
	} {
		if !strings.Contains(text, string(mode)) {
			t.Errorf("guide omits analysis mode %q", mode)
		}
	}
	for _, flag := range []string{"--analyze", "--engine"} {
		if !strings.Contains(requestCreateSyntax, flag) || !strings.Contains(text, flag) {
			t.Errorf("binary syntax or guide omits request create flag %q", flag)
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
