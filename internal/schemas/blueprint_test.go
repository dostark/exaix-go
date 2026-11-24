package schemas

import (
	"slices"
	"strings"
	"testing"
)

const validBlueprintYAML = "agent_role: code-analyst\nname: Code Analyst\ncreated: 2026-01-02T03:04:05Z\ncreated_by: " +
	"me\n"

func TestBlueprintFrontmatterDefaults(t *testing.T) {
	t.Parallel()

	got, err := decodeAs[BlueprintFrontmatter](t, "blueprint.BlueprintFrontmatterSchema", validBlueprintYAML)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	bp := got
	if bp.Version != "1.0.0" || bp.Capabilities == nil || len(bp.Capabilities) != 0 ||
		bp.Model.IsSet() {
		t.Errorf("defaults = %+v", bp)
	}
}

func TestBlueprintFrontmatterAcceptsFullDocument(t *testing.T) {
	t.Parallel()

	doc := validBlueprintYAML + "model: anthropic:claude-sonnet-4-6\nmodel_size: XL\ncharacteristics: " +
		"[fast]\nthinking: auto\n" +
		"effort: high\npreferred_provider: anthropic\ncapabilities: [code]\ndeprecated: true\nversion: " +
		"2.1.0\ndescription: d\n" +
		"routing_hint: h\ndefault_skills: [s]\noutput_contract: analysis\npermitted_tools: [read_file, grep]\n" +
		"hitl:\n  require_secondary_approval:\n    - tool: write_file\n      path_pattern: 'src/.*'\nunknown: 1\n"
	got, err := decodeAs[BlueprintFrontmatter](t, "blueprint.BlueprintFrontmatterSchema", doc)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	assertFullBlueprintScalars(t, got)
	assertFullBlueprintLists(t, got)
}

func assertFullBlueprintScalars(t *testing.T, bp BlueprintFrontmatter) {
	t.Helper()
	if bp.AgentRole != "code-analyst" || bp.Name != "Code Analyst" || bp.Created != "2026-01-02T03:04:05Z" ||
		bp.CreatedBy != "me" || bp.Model != Set("anthropic:claude-sonnet-4-6") || bp.ModelSize != Set(ModelSizeXL) ||
		bp.Version != "2.1.0" || bp.Description != Set("d") || bp.RoutingHint != Set("h") ||
		bp.Deprecated != Set(true) {
		t.Errorf("blueprint = %+v", bp)
	}
}

func assertFullBlueprintLists(t *testing.T, bp BlueprintFrontmatter) {
	t.Helper()
	if !slices.Equal(bp.PermittedTools.Value, []string{"read_file", "search_text"}) ||
		!slices.Equal(bp.Capabilities, []string{"code"}) || !slices.Equal(bp.DefaultSkills.Value, []string{"s"}) ||
		!slices.Equal(bp.Characteristics.Value, []string{"fast"}) || !bp.Hitl.IsSet() {
		t.Errorf("blueprint lists or hitl = %+v", bp)
	}
}

func TestBlueprintFrontmatterEmptyModelIsAbsent(t *testing.T) {
	t.Parallel()

	got, err := decodeAs[BlueprintFrontmatter](
		t, "blueprint.BlueprintFrontmatterSchema", validBlueprintYAML+"model: \"\"\n",
	)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Model.IsSet() {
		t.Errorf("empty model must resolve through the model resolver: %+v", got)
	}
}

func TestBlueprintFrontmatterRejections(t *testing.T) {
	t.Parallel()
	const schema = "blueprint.BlueprintFrontmatterSchema"

	cases := map[string]struct{ doc, want string }{
		"role uppercase": {strings.Replace(validBlueprintYAML, "code-analyst", "Code_Analyst", 1), "agent_role"},
		"name too long": {
			strings.Replace(validBlueprintYAML, "Code Analyst", strings.Repeat("n", 101), 1), "name",
		},
		"missing created":   {"agent_role: a\nname: n\ncreated_by: me\n", "created"},
		"bad created":       {strings.Replace(validBlueprintYAML, "2026-01-02T03:04:05Z", "yesterday", 1), "created"},
		"model no provider": {validBlueprintYAML + "model: claude\n", "model"},
		"model size":        {validBlueprintYAML + "model_size: XXL\n", "model_size"},
		"version shape":     {validBlueprintYAML + "version: v1\n", "version"},
		"retired tool":      {validBlueprintYAML + "permitted_tools: [not_a_tool]\n", "permitted_tools[0]"},
		"bad effort":        {validBlueprintYAML + "effort: extreme\n", "effort"},
		"bad contract":      {validBlueprintYAML + "output_contract: xml\n", "output_contract"},
		"hitl rule tool": {
			validBlueprintYAML + "hitl:\n  require_secondary_approval:\n    - tool: nope\n",
			"hitl.require_secondary_approval[0]",
		},
		"hitl not a list": {
			validBlueprintYAML + "hitl:\n  require_secondary_approval: x\n", "hitl.require_secondary_approval",
		},
		"delegate bad field": {validBlueprintYAML + "session_delegate:\n  enabled: maybe\n", "session_delegate"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertRejected(t, schema, tc.doc, tc.want)
		})
	}
}

func TestBlueprintPermittedToolsCanonicalize(t *testing.T) {
	t.Parallel()

	got, err := decodeAs[BlueprintFrontmatter](
		t, "blueprint.BlueprintFrontmatterSchema", validBlueprintYAML+"permitted_tools: [READ_FILE, ripgrep]\n",
	)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	tools := got.PermittedTools.Value
	if len(tools) != 2 || tools[0] != "read_file" || tools[1] != "search_text" {
		t.Errorf("tools = %v, want canonical names", tools)
	}
}

func TestReservedAgentRoles(t *testing.T) {
	t.Parallel()

	for _, role := range []string{"system", "test"} {
		if !IsReservedAgentRole(role) {
			t.Errorf("%q must be reserved", role)
		}
	}
	for _, role := range []string{"coder", "", "System"} {
		if IsReservedAgentRole(role) {
			t.Errorf("%q must not be reserved", role)
		}
	}
}
