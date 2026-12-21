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

func TestRenderPlanMarkdownNextStepsApprovalBoundary(t *testing.T) {
	_, view, err := RenderPlanMarkdown(PlanRenderInput{
		Plan:      schemas.Plan{Description: "Do it."},
		RequestID: "request-0", TraceID: "12345678-1234-4123-8123-1234567890ab",
		CreatedAt: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Next Steps",
		"Review this plan for correctness and completeness",
		"`awaiting_plan_approval`",
		"stored for approval with `exactl plan approve`",
		"this release does not execute the plan",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("review view omits %q", want)
		}
	}
	if strings.Contains(strings.ToLower(view), "does not approve") {
		t.Errorf("review view still claims approval is unavailable")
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

// TestPlanViewRoundTripsKeptValues renders YAML-sensitive frontmatter values and TOML-sensitive action params,
// then decodes them back from the view. The exact scalar forms are the @std/yaml stringify outputs of the
// frozen PlanWriter.
func TestPlanViewRoundTripsKeptValues(t *testing.T) {
	t.Run("frozen scalar styles", assertPlanViewScalarStyles)
	t.Run("frontmatter round trip", assertPlanViewFrontmatterRoundTrip)
	t.Run("action params round trip", assertPlanViewActionsRoundTrip)
}

func assertPlanViewScalarStyles(t *testing.T) {
	plain := []string{
		"Keep the request subject", "it's fine", "日本語の件名", "12345678-1234-4123-8123-1234567890ab",
		"mock/model", "a'b", "nan", "0o17", "TrUe", "=", "+", "x y", "é",
	}
	for _, value := range plain {
		if got := planViewScalar(value); got != value {
			t.Errorf("planViewScalar(%q) = %s, want plain", value, got)
		}
	}
	singleQuoted := []string{
		`Fix "login": #1`, "true", "123", "- item", "a # b", "{x}", "[x]", "@owner", "null", "~", "*alias", "!tag",
		"%directive", "> folded", "| literal", "ends with:", "yes", "on", "2026-12-08T10:30:00.000Z", "a: b",
		" lead", "trail ", "`tick", "#hash", "-", "?", "1e3", "0x1F", "feature/#1", `"dq"`, "Yes", "YES", "y", "n",
		"off", "Off", "NO", "no", "Null", "NULL", ".nan", ".inf", "-.inf", "0b101", "1_000", "+1", "-2", "3.5",
		"2026-12-08", "12:30", "True", "FALSE", "<<", "2026-12-08 10:30", "0", "007", "1,5", "a,b",
	}
	for _, value := range singleQuoted {
		want := "'" + strings.ReplaceAll(value, "'", "''") + "'"
		if got := planViewScalar(value); got != want {
			t.Errorf("planViewScalar(%q) = %s, want %s", value, got, want)
		}
	}
	if got := planViewScalar("'quoted'"); got != "'''quoted'''" {
		t.Errorf("planViewScalar('quoted') = %s", got)
	}
	for _, value := range []string{"tab\there", "x\u007fy", "\u00a0lead", "a\u00a0b", "\u2028", "line1\nline2"} {
		if got := planViewScalar(value); !strings.HasPrefix(got, `"`) {
			t.Errorf("planViewScalar(%q) = %s, want a double-quoted scalar", value, got)
		}
	}
}

func assertPlanViewFrontmatterRoundTrip(t *testing.T) {
	values := []string{
		`Fix "login": #1`, "true", "123", "- item", "@owner", "yes", "a # b", "feature/#1", "tab\there",
		"x\u007fy", "line1\nline2", "'quoted'", "日本語の件名",
	}
	for _, value := range values {
		_, view, err := RenderPlanMarkdown(PlanRenderInput{
			Plan: schemas.Plan{Description: "Do it."}, RequestID: "request-0",
			TraceID: "12345678-1234-4123-8123-1234567890ab", AgentRole: value, Model: value, Portal: value,
			TargetBranch: value, Subject: value, CreatedAt: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatal(err)
		}
		frontmatter := decodeViewFrontmatter(t, view)
		for _, key := range []string{"agent_role", "model", "portal", "target_branch", "subject"} {
			field := frontmatter.Fields[key]
			if field.Kind != schemas.KindString || field.Text != value {
				t.Errorf("value %q: %s decoded as %+v", value, key, field)
			}
		}
	}
}

func decodeViewFrontmatter(t *testing.T, view string) schemas.Value {
	t.Helper()
	body, ok := strings.CutPrefix(view, "---\n")
	if !ok {
		t.Fatalf("view has no frontmatter: %q", view)
	}
	block, _, ok := strings.Cut(body, "\n---\n")
	if !ok {
		t.Fatalf("view frontmatter is not closed: %q", view)
	}
	value, err := schemas.DecodeYAML([]byte(block), schemas.DefaultLimits())
	if err != nil || value.Kind != schemas.KindMap {
		t.Fatalf("frontmatter does not decode: %v\n%s", err, block)
	}
	return value
}

func assertPlanViewActionsRoundTrip(t *testing.T) {
	params := map[string]schemas.Value{
		"path":    {Kind: schemas.KindString, Text: "a.go"},
		"content": {Kind: schemas.KindString, Text: "line1\nline2\n"},
		"ctrl":    {Kind: schemas.KindString, Text: "a\nb\rc"},
		"del":     {Kind: schemas.KindString, Text: "x\u007fy\nz"},
		"html":    {Kind: schemas.KindString, Text: "<a & b>"},
		"count":   {Kind: schemas.KindInt, Number: "42"},
		"flag":    {Kind: schemas.KindBool, Bool: true},
		"list": {Kind: schemas.KindList, Items: []schemas.Value{
			{Kind: schemas.KindString, Text: "a"}, {Kind: schemas.KindString, Text: "b"},
		}},
	}
	description := `say "hi" <b>`
	plan := schemas.Plan{Description: "Do it.", Steps: schemas.Set([]schemas.PlanStep{{
		Step: 1, Title: "One", Description: "First.",
		Actions: schemas.Set([]schemas.PlanAction{{
			Tool: "write_file", Description: schemas.Set(description), Params: params,
		}}),
	}})}
	_, view, err := RenderPlanMarkdown(PlanRenderInput{
		Plan: plan, RequestID: "request-0", TraceID: "12345678-1234-4123-8123-1234567890ab",
		CreatedAt: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(view, `html = "<a & b>"`) || !strings.Contains(view, `description = "say \"hi\" <b>"`) {
		t.Errorf("TOML strings are not in JSON.stringify form:\n%s", view)
	}
	_, rest, _ := strings.Cut(view, "```toml\n")
	block, _, ok := strings.Cut(rest, "\n```")
	if !ok {
		t.Fatalf("no TOML block in view:\n%s", view)
	}
	decoded, err := schemas.DecodeTOML([]byte(block), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("TOML block does not decode: %v\n%s", err, block)
	}
	if decoded.Fields["tool"].Text != "write_file" || decoded.Fields["description"].Text != description {
		t.Errorf("tool or description changed: %+v", decoded.Fields)
	}
	got := decoded.Fields["params"].Fields
	for key, want := range params {
		value := got[key]
		same := value.Kind == want.Kind && value.Text == want.Text && value.Number == want.Number &&
			value.Bool == want.Bool && len(value.Items) == len(want.Items)
		if !same {
			t.Errorf("param %s = %+v, want %+v", key, value, want)
		}
	}
}
