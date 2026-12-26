package schemas

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const validAnalysisCoreJSON = `"goals":[{"description":"g","explicit":true,"priority":1}],` +
	`"requirements":[{"description":"r","confidence":0.5}],"constraints":[],"acceptanceCriteria":["a"],` +
	`"ambiguities":[{"description":"d","impact":"high"}],"actionabilityScore":80,` +
	`"complexity":"medium","taskType":"feature","tags":[],"referencedFiles":["a.ts"]`

const validAnalysisMetaJSON = `"metadata":{"analyzedAt":"2026-01-01T00:00:00Z","durationMs":5,"mode":"heuristic"}`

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
		a.Ambiguities[0].Interpretations == nil || a.Metadata != (RequestAnalysisMetadata{
		AnalyzedAt: "2026-01-01T00:00:00Z", DurationMs: 5, Mode: "heuristic", AnalyzerVersion: "1.0.0",
	}) {
		t.Errorf("defaults = %+v", a)
	}
	want := RequestAnalysisCore{
		Goals:        []RequestGoal{{Description: "g", Explicit: true, Priority: 1}},
		Requirements: []Requirement{{Description: "r", Confidence: 0.5, Type: "functional", Explicit: true}},
		Constraints:  []string{}, AcceptanceCriteria: []string{"a"},
		Ambiguities:        []Ambiguity{{Description: "d", Impact: "high", Interpretations: []string{}}},
		ActionabilityScore: 80, Complexity: "medium", TaskType: "feature", Tags: []string{},
		ReferencedFiles: []string{"a.ts"},
	}
	for _, input := range []string{`{` + validAnalysisCoreJSON + `}`, doc} {
		coreValue, err := decodeAs[RequestAnalysisCore](t, core, input)
		if err != nil || !reflect.DeepEqual(coreValue, want) {
			t.Errorf("core = %+v, want %+v, error %v", coreValue, want, err)
		}
	}
	if !reflect.DeepEqual(a.RequestAnalysisCore, want) {
		t.Errorf("full analysis core = %+v, want %+v", a.RequestAnalysisCore, want)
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

	want := Ambiguity{Description: "d", Impact: "low", Interpretations: []string{"a"}, ClarificationQuestion: Set("q?")}
	got, err := decodeAs[Ambiguity](t, "request_analysis.AmbiguitySchema",
		`{"description":"d","impact":"low","interpretations":["a"],"clarificationQuestion":"q?"}`)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("ambiguity = %+v, want %+v, error %v", got, want, err)
	}
	assertRejected(t, "request_analysis.AmbiguitySchema", `{"description":"","impact":"low"}`, "description")
	req, err := decodeAs[Requirement](t, "request_analysis.RequirementSchema",
		`{"description":"d","confidence":1,"type":"non-functional","explicit":false}`)
	if err != nil || req != (Requirement{Description: "d", Confidence: 1, Type: "non-functional"}) {
		t.Errorf("requirement = %+v, error %v", req, err)
	}
	assertRejected(t, "request_analysis.RequirementSchema", `{"description":"d"}`, "confidence")
	goal, err := decodeAs[RequestGoal](
		t, "request_analysis.RequestGoalSchema", `{"description":"d","explicit":false,"priority":3}`,
	)
	if err != nil || goal != (RequestGoal{Description: "d", Priority: 3}) {
		t.Errorf("goal = %+v, error %v", goal, err)
	}
	assertRejected(
		t, "request_analysis.RequestGoalSchema", `{"description":"d","explicit":"yes","priority":3}`, "explicit",
	)
}
