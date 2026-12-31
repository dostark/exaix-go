package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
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
	assertTomlEnvelopeMatchesJSON(t)
	assertTomlEnvelopeIsStrict(t)
}

// tomlActionBlock is one marked action block with an integer above 2^53 and a string param.
const tomlActionBlock = "\n\n```toml\n# TOML_BLOCK:1\ntool = \"read_file\"\n[params]\n" +
	"path = \"a.go\"\nlimit = 9007199254740993\n```"

// inlineActions is the JSON form of tomlActionBlock.
const inlineActions = `[{"tool":"read_file","params":{"path":"a.go","limit":9007199254740993}}]`

// assertTomlEnvelopeMatchesJSON parses each envelope through the TOML block path and through plain JSON with the
// same actions inline. Both must give the same canonical plan, so exact numbers and an explicit null extra key
// survive. The kept decoder refuses null for title and subject on both paths.
func assertTomlEnvelopeMatchesJSON(t *testing.T) {
	t.Helper()
	envelopes := []string{
		`{"description":"Do it.","budget":9007199254740993,"steps":[{"step":1,"title":"One","description":"First.",` +
			`"actions":%s}]}`,
		`{"description":"Do it.","review":null,"steps":[{"step":1,"title":"One","description":"First.",` +
			`"actions":%s}]}`,
		`{"description":"Do it.","note":{"deep":[1,2.50,-0]},"steps":[{"step":1,"title":"One",` +
			`"description":"First.","actions":%s}]}`,
	}
	for index, envelope := range envelopes {
		viaToml, err := ParsePlanReply(fmt.Sprintf(envelope, `"TOML_BLOCK:1"`) + tomlActionBlock)
		if err != nil {
			t.Fatalf("envelope %d TOML path: %v", index, err)
		}
		viaJSON, err := ParsePlanReply(fmt.Sprintf(envelope, inlineActions))
		if err != nil {
			t.Fatalf("envelope %d JSON path: %v", index, err)
		}
		tomlBytes, tomlErr := schemas.EncodePlan(viaToml)
		jsonBytes, jsonErr := schemas.EncodePlan(viaJSON)
		if tomlErr != nil || jsonErr != nil || string(tomlBytes) != string(jsonBytes) {
			t.Errorf("envelope %d:\n TOML %s %v\n JSON %s %v", index, tomlBytes, tomlErr, jsonBytes, jsonErr)
		}
		if !strings.Contains(string(tomlBytes), "9007199254740993") {
			t.Errorf("envelope %d lost the exact integer: %s", index, tomlBytes)
		}
		if index == 1 && !strings.Contains(string(tomlBytes), `"review":null`) {
			t.Errorf("the explicit null extra key was lost: %s", tomlBytes)
		}
	}
}

// assertTomlEnvelopeIsStrict refuses an envelope with a duplicate key, as the plain JSON path does.
func assertTomlEnvelopeIsStrict(t *testing.T) {
	t.Helper()
	duplicate := `{"description":"a","description":"b","steps":[{"step":1,"title":"One","description":"First.",` +
		`"actions":%s}]}`
	for name, input := range map[string]string{
		"TOML": fmt.Sprintf(duplicate, `"TOML_BLOCK:1"`) + tomlActionBlock,
		"JSON": fmt.Sprintf(duplicate, inlineActions),
	} {
		if _, err := ParsePlanReply(input); err == nil {
			t.Errorf("%s path accepted a duplicate key", name)
		} else if _, ok := errors.AsType[*PlanValidationError](err); !ok {
			t.Errorf("%s path error %v is not a PlanValidationError", name, err)
		}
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
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	var reference struct {
		Feedback []string `json:"feedback"`
	}
	feedbackRaw := correctedRaw(t, "planning_prompt.json", "", 0, "feedback", fields["feedback"])
	if err = json.Unmarshal(feedbackRaw, &reference.Feedback); err != nil {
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

// TestFitPlanValidationFeedback bounds the retry prompt by bytes and, when set, by tokens, and keeps valid UTF-8.
func TestFitPlanValidationFeedback(t *testing.T) {
	const task, message = "Plan the task.", "invalid plan JSON"
	bytesOnly := func(limit int) PlanFeedbackLimits { return PlanFeedbackLimits{MaxBytes: limit} }
	fitting, err := FitPlanValidationFeedback(task, message, "not a plan", bytesOnly(1<<20))
	if err != nil || fitting != BuildPlanValidationFeedbackPrompt(task, message, "not a plan") {
		t.Fatalf("fitting feedback = %q, %v", fitting, err)
	}
	content := strings.Repeat("ü", 4000)
	empty := BuildPlanValidationFeedbackPrompt(task, message, "")
	limit := len(empty) + len(PlanFeedbackTruncatedMarker) + 1001
	cut, err := FitPlanValidationFeedback(task, message, content, bytesOnly(limit))
	if err != nil {
		t.Fatal(err)
	}
	if len(cut) > limit || !utf8.ValidString(cut) || !strings.Contains(cut, "ü"+PlanFeedbackTruncatedMarker) {
		t.Fatalf("cut feedback has %d bytes for limit %d, valid %t", len(cut), limit, utf8.ValidString(cut))
	}
	if !strings.HasPrefix(cut, task) {
		t.Fatal("the cut feedback lost the original task")
	}
	_, err = FitPlanValidationFeedback(task, message, content, bytesOnly(len(empty)))
	if !errors.Is(err, ErrPlanFeedbackTooLarge) {
		t.Fatalf("too small a bound = %v, want ErrPlanFeedbackTooLarge", err)
	}
	fixedTokens := int64(EstimateTokens(BuildPlanValidationFeedbackPrompt(task, message, PlanFeedbackTruncatedMarker)))
	tokenLimit := fixedTokens + 100
	byTokens, err := FitPlanValidationFeedback(task, message, strings.Repeat("word ", 20000),
		PlanFeedbackLimits{MaxBytes: 1 << 20, MaxTokens: tokenLimit})
	if err != nil {
		t.Fatal(err)
	}
	if got := int64(EstimateTokens(byTokens)); got > tokenLimit || !strings.HasSuffix(
		strings.SplitN(byTokens, "\n\nRe-attempt", 2)[0], PlanFeedbackTruncatedMarker) {
		t.Fatalf("token-bounded feedback has %d tokens for limit %d", got, tokenLimit)
	}
	_, err = FitPlanValidationFeedback(task, message, strings.Repeat("word ", 20000),
		PlanFeedbackLimits{MaxBytes: 1 << 20, MaxTokens: fixedTokens - 1})
	if !errors.Is(err, ErrPlanFeedbackTooLarge) {
		t.Fatalf("a token limit below the fixed feedback text = %v, want ErrPlanFeedbackTooLarge", err)
	}
}

// TestPlanReplyStructureBound refuses a plan reply with too many keys or values before the TOML decoder builds them.
func TestPlanReplyStructureBound(t *testing.T) {
	const first = "tool = \"read_file\"\ndescription = \"a.b=[1,2]\" # x.y={}\n[params]\npath = \"a.txt\"\nlimit = 1"
	block := func(number int, body string) string {
		return fmt.Sprintf("```toml\n# TOML_BLOCK:%d\n%s\n```\n", number, body)
	}
	reply := func(list string) string {
		return `{"title":"T","description":"D","steps":[{"step":1,"title":"A","description":"B",` +
			`"actions":"TOML_BLOCK:1"},{"step":2,"title":"C","description":"D","actions":"TOML_BLOCK:2"}]}` + "\n" +
			block(1, first) +
			block(2, "tool = \"read_file\"\n[params]\npath = \"b.txt\"\nlist = ["+list+"]")
	}
	// Each block has five marks without the values.
	const values = reactMaxStructureMarks - 5 - 5
	plan, err := ParsePlanReply(reply(strings.Repeat("0,", values)))
	if err != nil || len(plan.Steps.Value) != 2 {
		t.Fatalf("a reply with %d marks: %d steps, %v", reactMaxStructureMarks, len(plan.Steps.Value), err)
	}
	if list := plan.Steps.Value[1].Actions.Value[0].Params["list"]; len(list.Items) != values {
		t.Errorf("the second block has %d values, want %d", len(list.Items), values)
	}
	assertStructureRefused(t, "one mark over the bound", reply(strings.Repeat("0,", values+1)))

	var keys strings.Builder
	for index := range 60_000 {
		fmt.Fprintf(&keys, "k%d=1\n", index)
	}
	large := `{"title":"T"}` + "\n" + block(1, keys.String())
	// The best of three calls counts, because another process can hold the host.
	best := time.Hour
	for range 3 {
		start := time.Now()
		assertStructureRefused(t, "60000 keys", large)
		if best = min(best, time.Since(start)); best <= time.Second {
			return
		}
	}
	t.Errorf("the refusal of 60000 keys took %v, want at most 1 s", best)
}

func assertStructureRefused(t *testing.T, name, reply string) {
	t.Helper()
	_, err := ParsePlanReply(reply)
	invalid, ok := errors.AsType[*PlanValidationError](err)
	if !ok || invalid.Message != reactTOMLBlockErrorMessage {
		t.Errorf("%s: error %v, want %s", name, err, reactTOMLBlockErrorMessage)
	}
}

// TestPlanReplyOpenCommentsStayLinear parses the largest reply of open block comments. A scan to the end of the
// reply for each comment needs more than ten seconds.
func TestPlanReplyOpenCommentsStayLinear(t *testing.T) {
	const open = "/*x"
	content := strings.Repeat(open, (leaf.MaxPlanningReplyBytes-2)/len(open))
	elapsed := func(text string) time.Duration {
		start := time.Now()
		if _, err := ParsePlanReply("{" + text + "}"); err == nil {
			t.Error("a reply of open comments is a plan")
		}
		return time.Since(start)
	}
	// A linear scan needs 16 times the time of the small reply and a quadratic scan 256 times.
	small := elapsed(content[:len(content)/16])
	if large, limit := elapsed(content), max(time.Second, 64*small); large > limit {
		t.Errorf("the reply took %v, want at most %v", large, limit)
	}

	const mixed = `{"a":"/*x",/*c*/"b":1/*d}`
	if got, want := stripBlockComments(mixed), `{"a":"/*x","b":1/*d}`; got != want {
		t.Errorf("stripBlockComments(%s) = %s, want %s", mixed, got, want)
	}
}
