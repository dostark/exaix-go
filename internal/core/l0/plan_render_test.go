package l0

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/schemas"
)

func TestRenderPlanMarkdownMatchesReference(t *testing.T) {
	raw, err := fs.ReadFile(referenceTree, "testdata/reference/plan_render.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		Render []struct {
			Plan     json.RawMessage `json:"plan"`
			Markdown string          `json:"markdown"`
			View     string          `json:"view"`
		} `json:"render"`
	}
	if err = json.Unmarshal(raw, &reference); err != nil {
		t.Fatal(err)
	}
	created, err := time.Parse(time.RFC3339Nano, "2026-12-08T10:30:00.000Z")
	if err != nil {
		t.Fatal(err)
	}
	for index, test := range reference.Render {
		plan, decodeErr := schemas.DecodePlan(test.Plan, schemas.DefaultLimits())
		if decodeErr != nil {
			t.Fatalf("case %d plan: %v", index, decodeErr)
		}
		wantBody := correctedString(t, "plan_render.json", "render", index, "markdown", test.Markdown)
		if body := renderPlanBody(plan); body != wantBody {
			t.Errorf("case %d body\n got  %q\n want %q", index, body, wantBody)
		}
		filename, view, renderErr := RenderPlanMarkdown(PlanRenderInput{
			Plan: plan, Thought: "Reasoning.", RequestID: "request-" + string(rune('0'+index)),
			TraceID: "12345678-1234-4123-8123-1234567890ab", AgentRole: "coder",
			Subject: "Keep the request subject", CreatedAt: created, IncludeReasoning: true,
			GenerateWikiLinks: true, ContextFiles: []string{"src/main.go"},
		})
		if renderErr != nil {
			t.Fatalf("case %d: %v", index, renderErr)
		}
		if filename != "request-"+string(rune('0'+index))+"_plan.md" {
			t.Errorf("case %d filename = %q", index, filename)
		}
		if wantView := correctedString(t, "plan_render.json", "render", index, "view", test.View); view != wantView {
			t.Errorf("case %d view\n got  %q\n want %q", index, view, wantView)
		}
	}
}

func TestEncodePlanRoundTripsOptionalAndReportPlans(t *testing.T) {
	plan := schemas.Plan{
		Title: schemas.Set("Plan"), Subject: schemas.Set("Subject"), Description: "Do it.",
		Steps: schemas.Set([]schemas.PlanStep{{
			Step: 1, Title: "One", Description: "First.",
			Actions: schemas.Set([]schemas.PlanAction{{
				Tool: "run_command",
				Params: map[string]schemas.Value{
					"command": {Kind: schemas.KindString, Text: "echo hi"},
				},
				Description: schemas.Set("Run it"),
			}}),
			SuccessCriteria: schemas.Set([]string{"done"}),
			Dependencies:    schemas.Set([]schemas.Value{{Kind: schemas.KindInt, Number: "1"}}),
			Rollback:        schemas.Set("revert"),
		}}),
		EstimatedDuration: schemas.Set("10m"), Risks: schemas.Set([]string{"risk"}),
		Security: schemas.Set(schemas.Value{Kind: schemas.KindMap, Fields: map[string]schemas.Value{
			"executiveSummary": {Kind: schemas.KindString, Text: "Safe."},
		}}),
		Extra: map[string]schemas.Value{"custom": {Kind: schemas.KindString, Text: "x"}},
	}
	encoded, err := schemas.EncodePlan(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{
		`{"title":"Plan","subject":"Subject","description":"Do it.","steps":[`,
		`"estimatedDuration":"10m","risks":["risk"]`,
		`"security":{"executiveSummary":"Safe."},"custom":"x"`,
	} {
		if !strings.Contains(string(encoded), fragment) {
			t.Fatalf("encoded plan misses %s:\n%s", fragment, encoded)
		}
	}
	decoded, err := schemas.DecodePlan(encoded, schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	again, err := schemas.EncodePlan(decoded)
	if err != nil || string(again) != string(encoded) {
		t.Fatalf("plan is not byte-stable:\n%s\n%s", encoded, again)
	}
	minimal := schemas.Plan{Description: "Only.", Steps: schemas.Set([]schemas.PlanStep{{
		Step: 1, Title: "One", Description: "First.",
	}})}
	minimalBytes, err := schemas.EncodePlan(minimal)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(string(minimalBytes), `{"title":`) || strings.Contains(string(minimalBytes), `"risks"`) ||
		strings.Contains(string(minimalBytes), `"security"`) {
		t.Fatalf("absent optional plan fields were emitted: %s", minimalBytes)
	}
	report := schemas.Plan{
		Description: "Report.",
		Analysis: schemas.Set(schemas.Value{Kind: schemas.KindMap, Fields: map[string]schemas.Value{
			"totalFiles": {Kind: schemas.KindInt, Number: "12"},
		}}),
	}
	reportBytes, err := schemas.EncodePlan(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(reportBytes), `"analysis":{"totalFiles":12}`) {
		t.Fatalf("report bytes = %s", reportBytes)
	}
}
