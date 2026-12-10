package l0

import (
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

type planXMLTagCase struct {
	Input  string `json:"input"`
	Result struct {
		Thought string `json:"thought"`
		Content string `json:"content"`
		Raw     string `json:"raw"`
	} `json:"result"`
}

type planParseReference struct {
	XMLTags []planXMLTagCase `json:"xml_tags"`
	Parse   []struct {
		Input string          `json:"input"`
		OK    bool            `json:"ok"`
		Plan  json.RawMessage `json:"plan"`
	} `json:"parse"`
}

func loadPlanParseReference(t *testing.T) planParseReference {
	t.Helper()
	raw, err := fs.ReadFile(referenceTree, "testdata/reference/plan_parse.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		planParseReference
		Feedback []string `json:"feedback"`
	}
	if decodeErr := json.Unmarshal(raw, &reference); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	return reference.planParseReference
}

func TestExtractXMLTagsAndParsePlanReplyMatchReference(t *testing.T) {
	reference := loadPlanParseReference(t)
	assertXMLTags(t, reference.XMLTags)
	for index, test := range reference.Parse {
		want := correctedRaw(t, "plan_parse.json", "parse", index, "plan", test.Plan)
		assertParsedPlan(t, index, test.Input, test.OK, want)
	}
}

func assertXMLTags(t *testing.T, cases []planXMLTagCase) {
	t.Helper()
	for _, test := range cases {
		got := ExtractXMLTags(test.Input)
		if got.Thought != test.Result.Thought || got.Content != test.Result.Content || got.Raw != test.Result.Raw {
			t.Errorf("xml %q = %+v", test.Input, got)
		}
	}
}

func assertParsedPlan(t *testing.T, index int, input string, ok bool, want json.RawMessage) {
	t.Helper()
	plan, err := ParsePlanReply(input)
	if !ok {
		if _, invalid := errors.AsType[*PlanValidationError](err); !invalid {
			t.Errorf("case %d: got %v, want a PlanValidationError", index, err)
		}
		return
	}
	if err != nil {
		t.Errorf("case %d: %v", index, err)
		return
	}
	encoded, err := schemas.EncodePlan(plan)
	if err != nil {
		t.Fatalf("case %d encode: %v", index, err)
	}
	var gotAny, wantAny any
	if err = json.Unmarshal(encoded, &gotAny); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(want, &wantAny); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotAny, wantAny) {
		t.Errorf("case %d plan\n got  %s\n want %s", index, encoded, want)
	}
	again, err := schemas.EncodePlan(plan)
	if err != nil || string(again) != string(encoded) {
		t.Errorf("case %d plan is not byte-stable", index)
	}
}

func TestBuildPlanValidationFeedbackPromptPreservesOriginalTask(t *testing.T) {
	raw, err := fs.ReadFile(referenceTree, "testdata/reference/planning_prompt.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		Feedback []string `json:"feedback"`
	}
	if err = json.Unmarshal(raw, &reference); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		task, validationError, invalid string
	}{
		{"Do the task.", "title is required", `{"description":"x"}`},
		{"  Another task.  ", "steps is required", "<plan></plan>"},
	}
	for index, test := range cases {
		got := BuildPlanValidationFeedbackPrompt(test.task, test.validationError, test.invalid)
		if got != reference.Feedback[index] {
			t.Errorf("feedback %d\n got  %s\n want %s", index, got, reference.Feedback[index])
		}
	}
}
