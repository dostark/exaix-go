package schemas_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func decodeRuntime(t *testing.T, yamlText string) (schemas.RuntimeBlueprintFrontmatter, error) {
	t.Helper()
	return schemas.DecodeRuntimeBlueprintFrontmatter([]byte(yamlText), schemas.DefaultLimits())
}

func TestRuntimeBlueprintFrontmatterAppliesDefaultsToAnEmptyObject(t *testing.T) {
	got, err := decodeRuntime(t, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "1.0.0" || got.Capabilities == nil || len(got.Capabilities) != 0 || got.Reflexive ||
		got.MaxReflexionIterations != 3 || got.MemoryEnabled || got.Deprecated {
		t.Errorf("defaults = %+v", got)
	}
	for name, absent := range map[string]bool{
		"agent role": got.AgentRole.IsAbsent(), "name": got.Name.IsAbsent(), "model": got.Model.IsAbsent(),
		"provider": got.Provider.IsAbsent(), "created": got.Created.IsAbsent(), "created by": got.CreatedBy.IsAbsent(),
		"hitl": got.Hitl.IsAbsent(), "session delegate": got.SessionDelegate.IsAbsent(),
		"permitted tools": got.PermittedTools.IsAbsent(), "output contract": got.OutputContract.IsAbsent(),
	} {
		if !absent {
			t.Errorf("%s must stay absent when the file omits it", name)
		}
	}
}

func TestRuntimeBlueprintFrontmatterKeepsAuthoredValuesAndRuntimeOnlyFields(t *testing.T) {
	const document = `
agent_role: explicit-agent
name: Explicit Agent
model: ""
provider: anthropic
model_size: M
thinking: "true"
effort: auto
capabilities: [code, review]
version: 2.3.4
created: "2026-01-01T00:00:00Z"
created_by: owner
reflexive: true
max_reflexion_iterations: 5
confidence_required: 80
memory_enabled: true
routing_prefer_local: true
language: en
task_type: review
portal_type: app
permitted_tools: [Read, read_file]
output_contract: verdict
hitl:
  require_secondary_approval:
    - tool: Write
      reason: Writes need review
session_delegate:
  enabled: true
  tool: claude
  extra_key: kept
`
	got, err := schemas.DecodeRuntimeBlueprintFrontmatter([]byte(document), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	checkAuthoredScalars(t, got)
	checkAccessDeclarations(t, got)
}

func checkAuthoredScalars(t *testing.T, got schemas.RuntimeBlueprintFrontmatter) {
	t.Helper()
	if got.Model.IsAbsent() || got.Model.Value != "" {
		t.Errorf("an authored empty model must stay present and empty: %+v", got.Model)
	}
	if got.Provider.Value != "anthropic" || got.Language.Value != "en" || got.TaskType.Value != "review" ||
		got.PortalType.Value != "app" || got.Created.Value != "2026-01-01T00:00:00Z" || got.CreatedBy.Value != "owner" {
		t.Errorf("authored strings = %+v", got)
	}
	if !got.Reflexive || got.MaxReflexionIterations != 5 || !got.MemoryEnabled ||
		got.ConfidenceRequired.Value != 80 || !got.RoutingPreferLocal.Value {
		t.Errorf("authored numbers and flags = %+v", got)
	}
}

func checkAccessDeclarations(t *testing.T, got schemas.RuntimeBlueprintFrontmatter) {
	t.Helper()
	if !slices.Equal(got.PermittedTools.Value, []string{"read_file", "read_file"}) {
		t.Errorf("permitted tools = %v, want aliases canonicalized", got.PermittedTools.Value)
	}
	if got.OutputContract.Value != leaf.OutputContract("verdict") || !got.Hitl.IsSet() || !got.SessionDelegate.IsSet() {
		t.Fatalf("access declarations = %+v", got)
	}
	rule := got.Hitl.Value.RequireSecondaryApproval[0]
	if rule.Tool != "write_file" || rule.Reason != "Writes need review" {
		t.Errorf("hitl rule = %+v, want the canonical tool and its reason", rule)
	}
	delegate := got.SessionDelegate.Value
	if !delegate.Enabled || delegate.Tool != "claude" || delegate.Extra["extra_key"].Text != "kept" {
		t.Errorf("session delegate = %+v, want the tool and the extra key kept", delegate)
	}
}

func TestRuntimeBlueprintFrontmatterListsUnknownKeysInSortedOrderWithoutTheirValues(t *testing.T) {
	const document = "zeta: secret-value\nname: Named\nalpha: 2\n"
	got, err := schemas.DecodeRuntimeBlueprintFrontmatter([]byte(document), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.UnknownKeys, []string{"alpha", "zeta"}) {
		t.Errorf("unknown keys = %v, want [alpha zeta]", got.UnknownKeys)
	}
}

func TestRuntimeBlueprintFrontmatterRejectionsNameTheFieldPaths(t *testing.T) {
	tests := []struct {
		name  string
		input string
		paths []string
	}{
		{"empty name", "name: \"\"\n", []string{"name"}},
		{"unknown model size", "model_size: XXL\n", []string{"model_size"}},
		{"iterations above the limit", "max_reflexion_iterations: 99\n", []string{"max_reflexion_iterations"}},
		{"iterations below the limit", "max_reflexion_iterations: 0\n", []string{"max_reflexion_iterations"}},
		{"confidence above 100", "confidence_required: 101\n", []string{"confidence_required"}},
		{"unknown output contract", "output_contract: code-change\n", []string{"output_contract"}},
		{"unknown tool name", "permitted_tools: [no_such_tool]\n", []string{"permitted_tools[0]"}},
		{"string flag", "reflexive: \"yes\"\n", []string{"reflexive"}},
		{
			"hitl rule without a reason", "hitl:\n  require_secondary_approval:\n    - tool: Write\n",
			[]string{"hitl.require_secondary_approval[0].reason"},
		},
		{
			"hitl rule with an unknown tool",
			"hitl:\n  require_secondary_approval:\n    - tool: nothing\n      reason: r\n",
			[]string{"hitl.require_secondary_approval[0].tool"},
		},
		{"session delegate without a tool", "session_delegate:\n  enabled: true\n", []string{"session_delegate.tool"}},
		{"not an object", "- a\n- b\n", []string{""}},
		{
			"several fields", "name: \"\"\nmodel_size: XXL\nmax_reflexion_iterations: 99\n",
			[]string{"max_reflexion_iterations", "model_size", "name"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := schemas.DecodeRuntimeBlueprintFrontmatter([]byte(tt.input), schemas.DefaultLimits())
			invalid, ok := errors.AsType[*schemas.ValidationError](err)
			if !ok {
				t.Fatalf("error = %v, want a validation error", err)
			}
			var paths []string
			for _, issue := range invalid.Issues {
				paths = append(paths, issue.Path.String())
			}
			slices.Sort(paths)
			if !slices.Equal(paths, tt.paths) {
				t.Errorf("paths = %v, want %v", paths, tt.paths)
			}
		})
	}
}

func TestRuntimeBlueprintFrontmatterRejectsMalformedAndOversizedDocuments(t *testing.T) {
	if _, err := decodeRuntime(t, "name: [unclosed\n"); err == nil {
		t.Error("malformed YAML was accepted")
	}
	if _, err := schemas.DecodeRuntimeBlueprintFrontmatter(
		[]byte("name: x\n"), schemas.Limits{MaxDocumentBytes: 4},
	); err == nil {
		t.Error("a document over the byte limit was accepted")
	}
}

func TestRuntimeBlueprintFrontmatterNumericLimitsAreInclusive(t *testing.T) {
	for _, accepted := range []string{
		"max_reflexion_iterations: 1\n", "max_reflexion_iterations: 10\n", "max_reflexion_iterations: 2.5\n",
		"confidence_required: 0\n", "confidence_required: 100\n", "confidence_required: 99.5\n",
	} {
		if _, err := decodeRuntime(t, accepted); err != nil {
			t.Errorf("%q: %v", accepted, err)
		}
	}
	for _, rejected := range []string{
		"max_reflexion_iterations: 0.99\n", "max_reflexion_iterations: 10.01\n", "max_reflexion_iterations: 11\n",
		"confidence_required: -0.01\n", "confidence_required: 100.01\n",
	} {
		if _, err := decodeRuntime(t, rejected); err == nil {
			t.Errorf("%q was accepted", rejected)
		}
	}
}
