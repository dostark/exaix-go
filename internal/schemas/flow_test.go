package schemas

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const flowHeader = "id: f\nname: F\ndescription: D\noutput:\n  from: a\n"

func flowDoc(steps string) string { return flowHeader + "steps:\n" + steps }

const agentStep = "  - id: a\n    name: A\n    agent_role: coder\n"

func decodeFlow(t *testing.T, doc string) (Flow, error) {
	t.Helper()
	got, err := decodeAs[Flow](t, "flow.FlowSchema", doc)
	if err != nil {
		return Flow{}, err
	}
	return got, nil
}

func TestFlowDefaults(t *testing.T) {
	t.Parallel()

	flow, err := decodeFlow(t, flowDoc(agentStep))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	assertFlowRootDefaults(t, flow)
	assertFlowStepDefaults(t, flow.Steps[0])
}

func assertFlowRootDefaults(t *testing.T, flow Flow) {
	t.Helper()
	if flow.Version != "1.0.0" || flow.Output.Format != leaf.FlowOutputFormatMarkdown {
		t.Errorf("flow defaults = %+v", flow)
	}
	if flow.Settings.MaxParallelism != 3 || !flow.Settings.FailFast || flow.Settings.IncludeRequestCriteria {
		t.Errorf("settings defaults = %+v", flow.Settings)
	}
}

func assertFlowStepDefaults(t *testing.T, step FlowStep) {
	t.Helper()
	if step.Type != leaf.FlowStepTypeAgent || step.ExecutionMode != leaf.FlowStepExecutionDeclared ||
		step.DependsOn == nil {
		t.Errorf("step defaults = %+v", step)
	}
	if step.Input.Source != leaf.FlowInputSourceRequest || step.Input.Transform != "passthrough" {
		t.Errorf("input defaults = %+v", step.Input)
	}
	if step.Retry.MaxAttempts != 1 || step.Retry.BackoffMs != 1000 {
		t.Errorf("retry defaults = %+v", step.Retry)
	}
	if step.OnError.IsSet() || step.Evaluate.IsSet() {
		t.Errorf("absent optional groups must stay absent: %+v", step)
	}
}

func TestOmittedFlowOnErrorDiffersFromSuppliedZero(t *testing.T) {
	t.Parallel()

	omitted, err := decodeFlow(t, flowDoc(agentStep))
	if err != nil || omitted.Steps[0].OnError.IsSet() {
		t.Fatalf("omitted onError must stay absent: %v %+v", err, omitted.Steps[0].OnError)
	}
	supplied, err := decodeFlow(t, flowDoc(agentStep+"    onError:\n      action: retry\n"))
	if err != nil {
		t.Fatalf("supplied onError: %v", err)
	}
	policy := supplied.Steps[0].OnError.Value
	if !supplied.Steps[0].OnError.IsSet() || policy.MaxRetries != 1 ||
		policy.BackoffMs != 1000 {
		t.Errorf("supplied onError must apply defaults: %+v", policy)
	}
	for _, zero := range []string{"maxRetries: 0", "backoffMs: 0"} {
		_, err := decodeFlow(t, flowDoc(agentStep+"    onError:\n      action: retry\n      "+zero+"\n"))
		if err == nil || !strings.Contains(err.Error(), "onError") {
			t.Errorf("supplied zero %q must be rejected, not defaulted: %v", zero, err)
		}
	}
}

func TestFlowStepOnErrorDecoder(t *testing.T) {
	t.Parallel()
	const schema = "flow.ZFlowStepOnError"

	if _, err := decodeNamed(t, schema, `{"action":"compensate","fallbackStep":"b","maxRetries":5,"backoffMs":10,`+
		`"compensate":[{"tool":"git_status","args":{}},{"tool":"git_log","params":{"n":1},"description":`+
		`"d"}]}`); err != nil {
		t.Fatalf("decode: %v", err)
	}
	assertRejected(t, schema, `{"action":"retry","maxRetries":6}`, "maxRetries")
	assertRejected(t, schema, `{"action":"explode"}`, "action")
	assertRejected(t, schema, `{"action":"compensate","compensate":[{"tool":"git_status"}]}`, "compensate[0]")
	assertRejected(
		t, schema, `{"action":"compensate","compensate":[{"tool":"fetch_url","args":{}}]}`, "compensate[0].tool",
	)
	assertRejected(t, schema, `{"action":"retry","backoffMs":-5}`, "backoffMs")
}

func TestFlowStepRefinements(t *testing.T) {
	t.Parallel()

	gate := "  - id: g\n    name: G\n    type: gate\n    agent_role: judge\n"
	eval := "    evaluate:\n      agent_role: judge\n      criteria: [ok]\n"
	cases := map[string]struct{ step, want string }{
		"loop off gate": {agentStep + "    loop: {maxIterations: 2}\n", "loop is valid on gate steps only"},
		"loop fields on gate": {
			gate + eval + "    loop: {maxIterations: 2}\n", "gate loops use evaluate.maxRetries",
		},
		"retry gate needs two": {
			gate + "    evaluate:\n      agent_role: j\n      criteria: [c]\n      onFail: retry\n      maxRetries: " +
				"1\n",
			"maxRetries >= 2",
		},
		"branch policy": {
			"  - id: b\n    name: B\n    type: branch\n    agent_role: r\n    condition: x\n",
			"Invalid control policy: condition",
		},
		"branches off branch": {
			agentStep + "    branches: [{condition: x, goto: y}]\n", "Invalid control policy: branches",
		},
		"branch retry": {
			"  - id: b\n    name: B\n    type: branch\n    agent_role: r\n    retry: {maxAttempts: 2}\n",
			"Invalid control policy: retry",
		},
		"strategy on dynamic": {
			agentStep + "    execution_mode: dynamic\n    strategy: react\n", "strategy is invalid on a DYNAMIC step",
		},
		"strategy off agent": {gate + "    strategy: react\n", "strategy is only valid on an agent-type step"},
		"effort off agent":   {gate + "    effort: high\n", "effort is only valid on an agent-type step"},
		"thinking off agent": {gate + "    thinking: true\n", "thinking is only valid on an agent-type step"},
		"cycle needs config": {
			"  - id: c\n    name: C\n    type: session_delegate_cycle\n    agent_role: r\n",
			"delegateCycle config is required",
		},
		"cycle config elsewhere": {
			agentStep + "    delegateCycle:\n      review:\n        agent_role: j\n        criteria: [c]\n",
			"delegateCycle is only valid",
		},
		"cycle review retry": {
			"  - id: c\n    name: C\n    type: session_delegate_cycle\n    agent_role: r\n    delegateCycle:\n      " +
				"review:\n        agent_role: j\n        criteria: [c]\n        onFail: retry\n        maxRetries: 3\n",
			"review.onFail only supports",
		},
		"pin without binding": {
			agentStep + "    pin: {fields: [model], reason: compliance}\n", "pin requires a binding",
		},
		"binding off agent": {
			"  - id: v\n    name: V\n    type: voting_group\n    agent_role: r\n    binding: {service: openai}\n",
			"binding and pin are only valid",
		},
		"pinned field unset": {
			agentStep + "    binding: {service: openai}\n    pin: {fields: [model], reason: compliance}\n",
			`pinned field "model" must be set`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := decodeFlow(t, flowDoc(tc.step))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestFlowStepAcceptsValidControlSteps(t *testing.T) {
	t.Parallel()

	doc := flowDoc(agentStep +
		"  - id: g\n    name: G\n    type: gate\n    agent_role: j\n    dependsOn: [a]\n    evaluate:\n      " +
		"agent_role: j\n      criteria:\n        - ok\n        - {name: n, description: d, category: quality}\n   " +
		"   onFail: retry\n      maxRetries: 3\n" +
		"  - id: b\n    name: B\n    type: branch\n    agent_role: r\n    dependsOn: [g]\n    branches: [{condition: " +
		"x, goto: y}]\n    default: z\n" +
		"  - id: y\n    name: Y\n    agent_role: r\n    dependsOn: [b]\n    binding: {service: openai, model: " +
		"openai/gpt-5}\n    pin: {fields: [model], reason: compliance}\n" +
		"  - id: z\n    name: Z\n    agent_role: r\n    dependsOn: [b]\n    effort: auto\n    thinking: false\n    " +
		"strategy: mcp\n    permitted_tools: [read_file]\n" +
		"  - id: v\n    name: V\n    type: voting_group\n    agent_role: r\n    voting:\n      runners: [{blueprint: " +
		"a}, {blueprint: b}]\n" +
		"  - id: c\n    name: C\n    type: session_delegate_cycle\n    agent_role: r\n    delegateCycle:\n      " +
		"review:\n        agent_role: j\n        criteria: [ok]\n")
	flow, err := decodeFlow(t, doc)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(flow.Steps) != 7 || !flow.Steps[6].DelegateCycle.Value.RequireChangedPaths {
		t.Errorf("steps = %d, cycle = %+v", len(flow.Steps), flow.Steps[len(flow.Steps)-1].DelegateCycle)
	}
}

func TestFlowBranchTargetsMustDependOnBranch(t *testing.T) {
	t.Parallel()

	for _, target := range []string{"xyz", "implementation", "short"} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			branch := fmt.Sprintf(
				"  - id: b\n    name: B\n    type: branch\n    agent_role: r\n"+
					"    branches: [{condition: x, goto: %s}]\n",
				target,
			)
			targetStep := fmt.Sprintf("  - id: %s\n    name: T\n    agent_role: r\n", target)
			for _, steps := range []string{branch + targetStep, branch} {
				_, err := decodeFlow(t, flowDoc(steps))
				assertIssueAt(t, err, "steps[0].branches", IssueCustom)
			}
			accepted, err := decodeFlow(t, flowDoc(branch+targetStep+"    dependsOn: [b]\n"))
			if err != nil || len(accepted.Steps) != 2 || accepted.Steps[1].ID != target ||
				!slices.Equal(accepted.Steps[1].DependsOn, []string{"b"}) {
				t.Errorf("dependent target: got %+v, error %v", accepted, err)
			}
		})
	}
}

func TestFlowRootRejections(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ doc, want string }{
		"no steps":         {flowHeader + "steps: []\n", "at least one step"},
		"empty id":         {strings.Replace(flowDoc(agentStep), "id: f", "id: ''", 1), "id"},
		"bad capability":   {"requires_capabilities: [telepathy]\n" + flowDoc(agentStep), "requires_capabilities"},
		"zero parallelism": {flowDoc(agentStep) + "settings:\n  maxParallelism: 0\n", "settings.maxParallelism"},
		"bad format": {
			strings.Replace(flowDoc(agentStep), "from: a", "from: a\n  format: pdf", 1), "output.format",
		},
		"empty step id": {flowHeader + "steps:\n  - id: ''\n    name: A\n    agent_role: c\n", "steps[0].id"},
		"bad namespace": {flowDoc(agentStep) + "namespace:\n  format: json\n", "namespace.format"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := decodeFlow(t, tc.doc)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestFlowNamespaceAndParallelDecoders(t *testing.T) {
	t.Parallel()

	got, err := decodeAs[FlowNamespaceConfig](t, "flow.ZFlowNamespaceConfig", `{}`)
	if err != nil || got.Format != leaf.FlowOutputFormatMarkdown || got.MaxBytes != 65536 {
		t.Errorf("namespace config defaults: %v %+v", err, got)
	}
	assertRejected(t, "flow.ZFlowNamespaceConfig", `{"format":"json"}`, "format")
	assertRejected(t, "flow.ZFlowNamespaceConfig", `{"maxBytes":0}`, "maxBytes")
	if _, err := decodeNamed(t, "flow.ZFlowNamespaceRead", `{"key":"k"}`); err != nil {
		t.Errorf("read: %v", err)
	}
	assertRejected(t, "flow.ZFlowNamespaceRead", `{"key":""}`, "key")
	if got, err := decodeAs[FlowNamespaceWrite](t, "flow.ZFlowNamespaceWrite", `{"key":"k"}`); err != nil ||
		got.Mode != "write" {
		t.Errorf("write default: %v %+v", err, got)
	}
	assertRejected(t, "flow.ZFlowNamespaceWrite", `{"key":"k","mode":"prepend"}`, "mode")
	assertRejected(t, "flow.ZFlowNamespaceWrite", `{"key":"k","from":""}`, "from")
	if got, err := decodeAs[FlowStepNamespace](t, "flow.ZFlowStepNamespace", `{}`); err != nil || got.Reads == nil ||
		got.Writes == nil {
		t.Errorf("step namespace defaults: %v %+v", err, got)
	}
	if _, err := decodeNamed(t, "flow.ZFlowNamespaceEntry", `{"key":"k","value":"v","authorStepId":"a","updatedAt":`+
		`"2026-01-01T00:00:00Z"}`); err != nil {
		t.Errorf("entry: %v", err)
	}
	assertRejected(
		t, "flow.ZFlowNamespaceEntry", `{"key":"k","value":"v","authorStepId":"a","updatedAt":"soon"}`, "updatedAt",
	)
	if got, err := decodeAs[FlowParallelConfig](t, "flow.ZFlowParallelConfig", `{"group":"g"}`); err != nil ||
		got.MergeMode != "all" {
		t.Errorf("parallel defaults: %v %+v", err, got)
	}
	assertRejected(t, "flow.ZFlowParallelConfig", `{"group":"g","mergeMode":"zip"}`, "mergeMode")
	assertRejected(t, "flow.ZFlowParallelConfig", `{"group":"g","timeout_ms":0}`, "timeout_ms")
	if _, err := decodeNamed(t, "flow.ZParallelMergeMode", `"manual"`); err != nil {
		t.Errorf("merge mode: %v", err)
	}
	assertRejected(t, "flow.ZParallelMergeMode", `"zip"`, "parallel merge mode")
}

func TestGateEvaluateDecoder(t *testing.T) {
	t.Parallel()
	const schema = "flow.GateEvaluateSchema"

	got, err := decodeAs[GateEvaluate](
		t, schema, `{"agent_role":"j","criteria":["a",{"name":"n","description":"d","category":"security"}]}`,
	)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	g := got
	if g.Threshold != 0.8 || g.OnFail != leaf.FlowGateOnFailHalt || g.MaxRetries != 3 || g.IncludeRequestCriteria ||
		len(g.Criteria) != 2 {
		t.Errorf("defaults = %+v", g)
	}
	if c := g.Criteria[1]; c.Criterion.Value.Weight != 1 || c.Criterion.Value.Required {
		t.Errorf("criterion defaults = %+v", c)
	}
	assertRejected(t, schema, `{"agent_role":"j","criteria":[],"threshold":1.5}`, "threshold")
	assertRejected(t, schema, `{"agent_role":"j","criteria":[],"maxRetries":11}`, "maxRetries")
	assertRejected(t, schema, `{"agent_role":"j","criteria":[],"maxRetries":0}`, "maxRetries")
	assertRejected(t, schema, `{"agent_role":"j","criteria":[7]}`, "criteria[0]")
	assertRejected(
		t, schema, `{"agent_role":"j","criteria":[{"name":"n","description":"d","category":"mood"}]}`, "criteria[0]",
	)
	assertRejected(t, schema, `{"criteria":[]}`, "agent_role")
}

func TestRealWorkflowAndRequestFilesDecode(t *testing.T) {
	t.Parallel()

	t.Run("flows", func(t *testing.T) {
		t.Parallel()
		decodeAllFixtures(t, "flow.FlowSchema", "flows", "*.flow.yaml", readFile)
	})
	t.Run("blueprints", func(t *testing.T) {
		t.Parallel()
		decodeAllFixtures(t, "blueprint.BlueprintFrontmatterSchema", "blueprints", "*.md", frontmatterOf)
	})
	t.Run("skill frontmatter", func(t *testing.T) {
		t.Parallel()
		skills := filepath.Join("skills", "*")
		decodeAllFixtures(t, "skill_folder.SkillFrontmatterSchema", skills, "SKILL.md", frontmatterOf)
	})
	t.Run("skill sidecars", func(t *testing.T) {
		t.Parallel()
		decodeAllFixtures(t, "skill_folder.SkillSidecarSchema", filepath.Join("skills", "*"), "exaix.yaml", readFile)
	})
	t.Run("plans", func(t *testing.T) {
		t.Parallel()
		decodeAllFixtures(t, "plan_schema.PlanFrontmatterSchema", "plans", "*.md", frontmatterOf)
	})
	t.Run("documented request shape is rejected", func(t *testing.T) {
		t.Parallel()
		// The documented user guide request uses a text priority. RequestSchema takes a number from 0 to 10.
		doc := "trace_id: 550e8400-e29b-41d4-a716-446655440000\ncreated: 2025-11-28T10:30:00.000Z\nstatus: pending\n" +
			"priority: normal\nagent_role: default\nsource: cli\ncreated_by: user@example.com\ntags: [feature, api]\n"
		assertRejected(t, "request.RequestSchema", doc, "priority")
	})
}

// decodeAllFixtures decodes every fixture that matches dir and pattern. Blueprint folders keep a
// README.md that is not a blueprint, so that file is skipped.
func decodeAllFixtures(t *testing.T, schema, dir, pattern string, read func(*testing.T, string) string) {
	t.Helper()
	base := filepath.Join("testdata", "authored")
	// This reference projection was produced by the corresponding TypeScript schemas at a956e0c8.
	var reference map[string]map[string]any
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(base, "reference.json"))), &reference); err != nil {
		t.Fatal(err)
	}
	for _, path := range globFiles(t, dir, pattern) {
		if filepath.Base(path) == "README.md" {
			continue
		}
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			key, err := filepath.Rel(base, path)
			if err != nil {
				t.Fatal(err)
			}
			want, ok := reference[filepath.ToSlash(key)]
			if !ok {
				t.Fatalf("fixture has no pinned reference")
			}
			got, err := decodeNamed(t, schema, read(t, path))
			if err != nil {
				t.Fatal(err)
			}
			assertOperationalValues(t, authoredProjection(t, got), want)
		})
	}
}

func authoredProjection(t *testing.T, value any) map[string]any {
	t.Helper()
	switch v := value.(type) {
	case Flow:
		steps := make([][]any, 0, len(v.Steps))
		for _, step := range v.Steps {
			steps = append(steps, []any{step.ID, step.Name, step.Type, step.AgentRole, step.DependsOn})
		}
		return map[string]any{
			"id": v.ID, "name": v.Name, "version": v.Version, "steps": steps,
			"output": map[string]any{"from": valueToAny(v.Output.From), "format": v.Output.Format},
		}
	case BlueprintFrontmatter:
		return map[string]any{
			"role": v.AgentRole, "name": v.Name, "version": v.Version,
			"capabilities": v.Capabilities, "creator": v.CreatedBy,
		}
	case SkillFrontmatter:
		return map[string]any{
			"name": v.Name, "description": v.Description, "tools": append([]string{}, v.AllowedTools...),
		}
	case SkillSidecar:
		var status any
		if v.Status.IsSet() {
			status = v.Status.Value
		}
		return map[string]any{
			"status": status, "triggers": append([]string{}, v.Triggers.Value.Keywords.Value...),
			"constraints": append([]string{}, v.Constraints.Value...),
		}
	case PlanFrontmatter:
		var branch any
		if v.TargetBranch.IsSet() {
			branch = v.TargetBranch.Value
		}
		return map[string]any{"status": v.Status, "request": v.RequestID, "targetBranch": branch}
	default:
		t.Fatalf("unsupported fixture projection %T", v)
		return nil
	}
}

func globFiles(t *testing.T, dir, pattern string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "authored", dir, pattern))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures under %s/%s: %v", dir, pattern, err)
	}
	return files
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func frontmatterOf(t *testing.T, path string) string {
	t.Helper()
	text := readFile(t, path)
	rest, found := strings.CutPrefix(text, "---\n")
	if !found {
		t.Fatalf("%s has no frontmatter", path)
	}
	block, _, found := strings.Cut(rest, "\n---")
	if !found {
		t.Fatalf("%s frontmatter is not closed", path)
	}
	return block
}

func TestStep8DecodersRegistered(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "port", "inventory", "schemas.json"))
	if err != nil {
		t.Fatalf("read inventory: %v", err)
	}
	var inv struct {
		Entries []struct {
			Step     int `json:"step"`
			Evidence struct {
				Decoder string `json:"decoder"`
			} `json:"evidence"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &inv); err != nil {
		t.Fatalf("parse inventory: %v", err)
	}
	decoders := Decoders()
	checked := 0
	for _, entry := range inv.Entries {
		if entry.Step != 8 {
			continue
		}
		checked++
		if _, ok := decoders[entry.Evidence.Decoder]; !ok {
			t.Errorf("Step 8 decoder %q is not registered in Decoders()", entry.Evidence.Decoder)
		}
	}
	if checked == 0 {
		t.Fatal("inventory contains zero Step 8 entries")
	}
}

// TestFlowStepInputKeepsTheAuthoredStepReference checks the camel-case members of a step input, which the real flow
// files author and the decoder once dropped.
func TestFlowStepInputKeepsTheAuthoredStepReference(t *testing.T) {
	t.Parallel()

	steps := "  - id: a\n    name: A\n    agent_role: r\n" +
		"  - id: b\n    name: B\n    agent_role: r\n    dependsOn: [a]\n" +
		"    input:\n      source: step\n      stepId: a\n      transformArgs: {depth: 2}\n      feedbackStepId: a\n"
	flow, err := decodeAs[Flow](t, "flow.FlowSchema", flowDoc(steps))
	if err != nil {
		t.Fatal(err)
	}
	input := flow.Steps[1].Input
	if input.StepID != Set("a") || input.FeedbackStepID != Set("a") || !input.TransformArgs.IsSet() {
		t.Errorf("step input = %+v, want the authored step references", input)
	}
}
