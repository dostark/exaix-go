package schemas

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const validRequestJSON = `{"trace_id":"123e4567-e89b-42d3-a456-426614174000","agent_role":"coder","status":"pending"}`

const validAnalysisCoreJSON = `"goals":[{"description":"g","explicit":true,"priority":1}],` +
	`"requirements":[{"description":"r","confidence":0.5}],"constraints":[],"acceptanceCriteria":["a"],` +
	`"ambiguities":[{"description":"d","impact":"high"}],"actionabilityScore":80,` +
	`"complexity":"medium","taskType":"feature","tags":[],"referencedFiles":["a.ts"]`

const validAnalysisMetaJSON = `"metadata":{"analyzedAt":"2026-01-01T00:00:00Z","durationMs":5,"mode":"heuristic"}`

func TestRequestDecoder(t *testing.T) {
	t.Parallel()
	const schema = "request.RequestSchema"

	got, err := decodeAs[Request](t, schema, validRequestJSON)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	req := got
	if req.Priority != 5 || req.Tags == nil || len(req.Tags) != 0 || req.Status != leaf.RequestStatusPending {
		t.Errorf("defaults = %+v", req)
	}
	full := strings.TrimSuffix(validRequestJSON, "}") + `,"priority":10,"tags":["x"],"skills":["s"],"runner_kind":"",` +
		`"created_at":"2026-01-01T00:00:00Z","plan_context_ref":".exa/PlanContext/a-b.md","extra":1}`
	if _, err := decodeNamed(t, schema, full); err != nil {
		t.Errorf("full request: %v", err)
	}
	assertRejected(
		t, schema, strings.Replace(validRequestJSON, "123e4567-e89b-42d3-a456-426614174000", "nope", 1), "trace_id",
	)
	assertRejected(t, schema, strings.Replace(validRequestJSON, `"coder"`, `""`, 1), "agent_role")
	assertRejected(t, schema, strings.Replace(validRequestJSON, `"pending"`, `"later"`, 1), "status")
	assertRejected(t, schema, strings.TrimSuffix(validRequestJSON, "}")+`,"priority":11}`, "priority")
	assertRejected(t, schema, strings.TrimSuffix(validRequestJSON, "}")+`,"priority":"normal"}`, "priority")
	assertRejected(
		t, schema, strings.TrimSuffix(validRequestJSON, "}")+`,"plan_context_ref":"../x.md"}`, "plan_context_ref",
	)
	assertRejected(t, schema, strings.TrimSuffix(validRequestJSON, "}")+`,"created_at":"yesterday"}`, "created_at")
}

func TestPlanContextRefDecoder(t *testing.T) {
	t.Parallel()
	const schema = "request.PlanContextRefSchema"
	if _, err := decodeNamed(t, schema, `".exa/PlanContext/phase-1.md"`); err != nil {
		t.Fatalf("decode: %v", err)
	}
	assertRejected(t, schema, `".exa/PlanContext/a/b.md"`, "invalid string format")
	assertRejected(t, schema, `7`, "expected string")
}

func TestRequestSpecificationDecoder(t *testing.T) {
	t.Parallel()
	const schema = "request_specification.RequestSpecificationSchema"

	valid := `{"summary":"s","goals":[],"successCriteria":[],"scope":{"includes":[],"excludes":["x"]},` +
		`"constraints":[],"context":[],"originalBody":""}`
	if _, err := decodeNamed(t, schema, valid); err != nil {
		t.Fatalf("decode: %v", err)
	}
	assertRejected(t, schema, strings.Replace(valid, `"summary":"s"`, `"summary":""`, 1), "summary")
	assertRejected(
		t,
		schema,
		strings.Replace(valid, `"scope":{"includes":[],"excludes":["x"]}`, `"scope":{"includes":[]}`, 1),
		"scope.excludes",
	)
	assertRejected(t, schema, strings.Replace(valid, `"originalBody":""`, `"originalBody":1`, 1), "originalBody")
	assertRejected(t, schema, strings.Replace(valid, `"goals":[]`, `"goals":[1]`, 1), "goals[0]")
}

func TestRequestQualityDecoders(t *testing.T) {
	t.Parallel()
	const (
		issue  = "request_quality_assessment.RequestQualityIssueSchema"
		assess = "request_quality_assessment.RequestQualityAssessmentSchema"
	)

	validIssue := `{"type":"vague","description":"d","severity":"minor","suggestion":"s"}`
	if _, err := decodeNamed(t, issue, validIssue); err != nil {
		t.Fatalf("issue: %v", err)
	}
	assertRejected(t, issue, strings.Replace(validIssue, `"vague"`, `"fuzzy"`, 1), "type")
	assertRejected(t, issue, strings.Replace(validIssue, `"minor"`, `"huge"`, 1), "severity")
	assertRejected(t, issue, strings.Replace(validIssue, `"suggestion":"s"`, `"suggestion":""`, 1), "suggestion")

	valid := `{"score":70,"level":"good","issues":[` + validIssue + `],"recommendation":"auto-enrich","enrichedBody":` +
		`"b",` +
		`"metadata":{"assessedAt":"now","mode":"hybrid","durationMs":0}}`
	got, err := decodeAs[RequestQualityAssessment](t, assess, valid)
	if err != nil {
		t.Fatalf("assessment: %v", err)
	}
	if got.Recommendation != RequestQualityRecommendationAutoEnrich || got.Metadata.Mode != leaf.QualityGateHybrid {
		t.Errorf("assessment = %+v", got)
	}
	assertRejected(t, assess, strings.Replace(valid, `"score":70`, `"score":101`, 1), "score")
	assertRejected(t, assess, strings.Replace(valid, `"score":70`, `"score":7.5`, 1), "score")
	assertRejected(t, assess, strings.Replace(valid, `"level":"good"`, `"level":"fine"`, 1), "level")
	assertRejected(t, assess, strings.Replace(valid, `"durationMs":0`, `"durationMs":-1`, 1), "metadata.durationMs")
	assertRejected(t, assess, strings.Replace(valid, `"mode":"hybrid"`, `"mode":"other"`, 1), "metadata.mode")
	assertRejected(
		t,
		assess,
		strings.Replace(valid, `"recommendation":"auto-enrich"`, `"recommendation":"auto_enrich"`, 1),
		"recommendation",
	)
}

func TestRequestAnalysisDecoders(t *testing.T) {
	t.Parallel()
	const full, core = "request_analysis.RequestAnalysisSchema", "request_analysis.RequestAnalysisCoreSchema"

	doc := `{` + validAnalysisCoreJSON + `,` + validAnalysisMetaJSON + `}`
	got, err := decodeAs[RequestAnalysis](t, full, doc)
	if err != nil {
		t.Fatalf("analysis: %v", err)
	}
	a := got
	if a.Requirements[0].Type != RequirementTypeFunctional || !a.Requirements[0].Explicit ||
		a.Ambiguities[0].Interpretations == nil || a.Metadata.AnalyzerVersion != defaultAnalyzerVersion {
		t.Errorf("defaults = %+v", a)
	}
	if _, err := decodeNamed(t, core, `{`+validAnalysisCoreJSON+`}`); err != nil {
		t.Errorf("core: %v", err)
	}
	if _, err := decodeNamed(t, core, doc); err != nil {
		t.Errorf("core strips metadata: %v", err)
	}
	assertRejected(t, full, `{`+validAnalysisCoreJSON+`}`, "metadata")
	assertRejected(t, full, strings.Replace(doc, `"priority":1`, `"priority":0`, 1), "goals[0].priority")
	assertRejected(
		t, full, strings.Replace(doc, `"confidence":0.5`, `"confidence":1.5`, 1), "requirements[0].confidence",
	)
	assertRejected(
		t, full, strings.Replace(doc, `"confidence":0.5`, `"confidence":0.5,"type":"wish"`, 1), "requirements[0].type",
	)
	assertRejected(t, full, strings.Replace(doc, `"impact":"high"`, `"impact":"huge"`, 1), "ambiguities[0].impact")
	assertRejected(t, full, strings.Replace(doc, `"complexity":"medium"`, `"complexity":"gigantic"`, 1), "complexity")
	assertRejected(t, full, strings.Replace(doc, `"taskType":"feature"`, `"taskType":"magic"`, 1), "taskType")
	assertRejected(
		t, full, strings.Replace(doc, `"actionabilityScore":80`, `"actionabilityScore":-1`, 1), "actionabilityScore",
	)
	assertRejected(
		t,
		full,
		strings.Replace(doc, `"analyzedAt":"2026-01-01T00:00:00Z"`, `"analyzedAt":"x"`, 1),
		"metadata.analyzedAt",
	)
	assertRejected(t, full, strings.Replace(doc, `"mode":"heuristic"`, `"mode":"psychic"`, 1), "metadata.mode")
}

func TestAmbiguityRequirementAndGoalDecoders(t *testing.T) {
	t.Parallel()

	if _, err := decodeNamed(t, "request_analysis.AmbiguitySchema",
		`{"description":"d","impact":"low","interpretations":["a"],"clarificationQuestion":"q?"}`); err != nil {
		t.Errorf("ambiguity: %v", err)
	}
	assertRejected(t, "request_analysis.AmbiguitySchema", `{"description":"","impact":"low"}`, "description")
	if _, err := decodeNamed(t, "request_analysis.RequirementSchema",
		`{"description":"d","confidence":1,"type":"non-functional","explicit":false}`); err != nil {
		t.Errorf("requirement: %v", err)
	}
	assertRejected(t, "request_analysis.RequirementSchema", `{"description":"d"}`, "confidence")
	if _, err := decodeNamed(t, "request_analysis.RequestGoalSchema", `{"description":"d","explicit":false,"priority":`+
		`3}`); err != nil {
		t.Errorf("goal: %v", err)
	}
	assertRejected(
		t, "request_analysis.RequestGoalSchema", `{"description":"d","explicit":"yes","priority":3}`, "explicit",
	)
}
