package schemas

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const validPlanStep = `{"step":1,"title":"t","description":"d"}`

func TestPlanActionDecoder(t *testing.T) {
	t.Parallel()
	const schema = "plan_schema.PlanActionSchema"

	got, err := decodeAs[PlanAction](
		t, schema, `{"tool":"read_file","params":{"path":"a","n":[1,{"x":null}]},"description":"d"}`,
	)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if a := got; a.Tool != "read_file" || len(a.Params) != 2 {
		t.Errorf("action = %+v", a)
	}
	if got, err := decodeAs[PlanAction](t, schema, `{"tool":"grep","params":{}}`); err != nil || got.Tool != "grep" {
		t.Errorf("alias must pass and keep the written name: %v %+v", err, got)
	}
	assertRejected(t, schema, `{"tool":"git_commit","params":{}}`, "tool must be one of")
	assertRejected(t, schema, `{"tool":"","params":{}}`, "tool")
	assertRejected(t, schema, `{"tool":"read_file"}`, "params")
	assertRejected(t, schema, `{"tool":"read_file","params":[]}`, "params")
}

func TestPlanStepDecoder(t *testing.T) {
	t.Parallel()
	const schema = "plan_schema.PlanStepSchema"

	if _, err := decodeNamed(t, schema, `{"step":2,"title":"t","description":"d","actions":[{"tool":"read_file",`+
		`"params":{}}],`+
		`"successCriteria":["c"],"dependencies":[1,"setup"],"rollback":"r","extra":1}`); err != nil {
		t.Fatalf("decode: %v", err)
	}
	assertRejected(t, schema, `{"step":0,"title":"t","description":"d"}`, "step")
	assertRejected(t, schema, `{"step":1.5,"title":"t","description":"d"}`, "step")
	assertRejected(t, schema, `{"step":1,"title":"","description":"d"}`, "title")
	assertRejected(t, schema, `{"step":1,"title":"`+strings.Repeat("t", 201)+`","description":"d"}`, "title")
	assertRejected(t, schema, `{"step":1,"title":"t","description":""}`, "description")
	assertRejected(t, schema, `{"step":1,"title":"t","description":"d","dependencies":[0]}`, "dependencies[0]")
	assertRejected(t, schema, `{"step":1,"title":"t","description":"d","dependencies":[""]}`, "dependencies[0]")
	assertRejected(
		t,
		schema,
		`{"step":1,"title":"t","description":"d","actions":[{"tool":"nope","params":{}}]}`,
		"actions[0].tool",
	)
}

func TestPlanDecoder(t *testing.T) {
	t.Parallel()
	const schema = "plan_schema.PlanSchema"

	got, err := decodeAs[Plan](
		t, schema, `{"subject":"Legacy","description":"d","steps":[`+validPlanStep+`],"unknown":{"a":1}}`,
	)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	plan := got
	if plan.Title.Value != "Legacy" || plan.Subject.Value != "Legacy" || plan.Extra["unknown"].Kind != KindMap {
		t.Errorf("subject must surface as title and extras must be kept: %+v", plan)
	}
	if _, err := decodeNamed(t, schema, `{"description":"d","analysis":{"totalFiles":3,"modules":[{"name":"n",`+
		`"purpose":"p","exports":[],"dependencies":[]}]}}`); err != nil {
		t.Errorf("analysis-only plan: %v", err)
	}
	assertRejected(t, schema, `{"description":"d"}`, "Plan must contain either")
	assertRejected(t, schema, `{"description":"d","steps":[]}`, "steps")
	assertRejected(t, schema, `{"description":"","steps":[`+validPlanStep+`]}`, "description")
	assertRejected(
		t, schema, `{"title":"`+strings.Repeat("x", 201)+`","description":"d","steps":[`+validPlanStep+`]}`, "title",
	)
	assertRejected(
		t, schema, `{"description":"d","steps":[`+strings.Repeat(validPlanStep+",", 50)+validPlanStep+`]}`, "steps",
	)
}

func TestPlanSpecializedSections(t *testing.T) {
	t.Parallel()
	const schema = "plan_schema.PlanSchema"

	base := func(section string) string { return `{"description":"d",` + section + `}` }
	valid := []string{
		`"security":{"findings":[{"title":"t","severity":"HIGH","location":"l","description":"d","impact":"i",` +
			`"remediation":"r"}]}`,
		`"qa":{"testSummary":[{"category":"c","planned":1,"executed":1,"passed":1,"failed":0}],` +
			`"coverage":{"e2e":[{"journey":"j","scenario":"s","preconditions":"p","steps":[],"verificationPoints":[],` +
			`"status":"PASS"}],` +
			`"unit":[{"scenario":"s","setup":"x","steps":["a"],"expectedResult":"e","status":"FAIL","extra":1}]},` +
			`"issues":[{"title":"t","severity":"Low","component":"c","stepsToReproduce":[]}]}`,
		`"performance":{"findings":[{"title":"t","impact":"LOW","category":"IO","location":"l","currentBehavior":"c",` +
			`"expectedImprovement":"e","recommendation":"r"}],"scalability":{"currentCapacity":"c",` +
			`"bottleneckPoints":[],"scalingStrategy":"s"}}`,
		`"analysis":{"metrics":[{"metric":"m","value":3,"assessment":"a"},{"metric":"m","value":"x","assessment":` +
			`"a"}]}`,
	}
	for _, section := range valid {
		if _, err := decodeNamed(t, schema, base(section)); err != nil {
			t.Errorf("%s: %v", section, err)
		}
	}
	invalid := map[string]string{
		`"security":{"findings":[{"title":"t","severity":"SEVERE","location":"l","description":"d","impact":"i",` +
			`"remediation":"r"}]}`: "security.findings[0].severity",
		`"qa":{"issues":[{"title":"t","severity":"HIGH","component":"c","stepsToReproduce":` +
			`[]}]}`: "qa.issues[0].severity",
		`"performance":{"findings":[{"title":"t","impact":"LOW","category":"Network","location":"l",` +
			`"currentBehavior":"c","expectedImprovement":"e",` +
			`"recommendation":"r"}]}`: "performance.findings[0].category",
		`"analysis":{"totalFiles":"many"}`:                      "analysis.totalFiles",
		`"qa":{"coverage":{"e2e":[{"scenario":"s"}]}}`:          "qa.coverage.e2e[0]",
		`"performance":{"scalability":{"currentCapacity":"c"}}`: "performance.scalability",
	}
	for section, want := range invalid {
		assertRejected(t, schema, base(section), want)
	}
}

func TestPlanFrontmatterDecoder(t *testing.T) {
	t.Parallel()
	const schema = "plan_schema.PlanFrontmatterSchema"

	got, err := decodeAs[PlanFrontmatter](
		t, schema, "status: pending\npriority: high\ncreated_at: 2026-01-02T03:04:05Z\ncustom: 1\ninput_tokens: 12\n",
	)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	fm := got
	if fm.RequestID != "unknown" || fm.Status != leaf.PlanStatusPending || !fm.CreatedAt.IsSet() ||
		fm.Extra["custom"].Kind != KindInt {
		t.Errorf("frontmatter = %+v", fm)
	}
	if fm.TraceID.IsSet() {
		t.Errorf("the decoder must not invent a trace id: %+v", fm.TraceID)
	}
	if !fm.Priority.IsSet() || fm.Priority.Value.Text != "high" {
		t.Errorf("priority = %+v", fm.Priority)
	}
	assertRejected(t, schema, "status: later\n", "status")
	assertRejected(t, schema, "priority: high\n", "status")
	assertRejected(t, schema, "status: pending\namendment_id: nope\n", "amendment_id")
	assertRejected(t, schema, "status: pending\npriority: [1]\n", "priority")
	assertRejected(t, schema, "status: pending\nskills: [1]\n", "skills[0]")
	assertRejected(
		t, schema, "status: pending\nresolved_skills: ["+validPinJSON+","+validPinJSON+"]\n", "resolved_skills[1].name",
	)
}
