package schemas

import (
	"encoding/json"
	"strings"
	"testing"
)

func quoteJSON(t *testing.T, s string) string {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

func TestInputNameSchemas(t *testing.T) {
	t.Parallel()

	type rule struct {
		schema string
		max    int
		extra  []string
	}
	rules := []rule{
		{"input_validation.BlueprintNameSchema", 100, []string{"a..b", "a<b", "a:b", "a/b"}},
		{"input_validation.PortalNameSchema", 50, []string{"a b", "a/b", "a.b"}},
		{"input_validation.AgentIdSchema", 50, []string{"a b", "a/b", "a..b"}},
	}
	for _, r := range rules {
		for _, ok := range []string{"a", "My-Name_1", strings.Repeat("a", r.max)} {
			if got, err := decodeAs[string](t, r.schema, quoteJSON(t, ok)); err != nil || got != ok {
				t.Errorf("%s: got %q, want %q, error %v", r.schema, got, ok, err)
			}
		}
		bad := append([]string{"", strings.Repeat("a", r.max+1), "a\x00b", "a\nb", "a\x7fb", "../etc"}, r.extra...)
		for _, in := range bad {
			if _, err := decodeAs[string](t, r.schema, quoteJSON(t, in)); err == nil {
				t.Errorf("%s must reject %q", r.schema, in)
			}
		}
		assertRejected(t, r.schema, `7`, "expected string")
	}
}

func TestTraceIDSchema(t *testing.T) {
	t.Parallel()
	const schema = "input_validation.TraceIdSchema"

	const authored = "123e4567-e89b-12d3-a456-426614174000"
	if got, err := decodeAs[string](t, schema, quoteJSON(t, authored)); err != nil || got != authored {
		t.Fatalf("trace ID: got %q, want %q, error %v", got, authored, err)
	}
	for _, bad := range []string{
		"", "123E4567-E89B-12D3-A456-426614174000", "123e4567e89b12d3a456426614174000", "trace-1",
		"123e4567-e89b-12d3-a456-42661417400g",
	} {
		assertRejected(t, schema, quoteJSON(t, bad), "Invalid trace ID format")
	}
}

func TestUserRequestAndPlanTextRules(t *testing.T) {
	t.Parallel()
	const request, plan = "input_validation.UserRequestSchema", "input_validation.PlanSchema"

	for _, ok := range []string{
		"Build a thing", "multi\nline\r\ntext\twith tabs", "π ≈ 3.14", strings.Repeat("x", 10000),
	} {
		if got, err := decodeAs[string](t, request, quoteJSON(t, ok)); err != nil || got != ok {
			t.Errorf("request %q was not preserved: %v", ok[:min(len(ok), 20)], err)
		}
	}
	bad := map[string]string{
		"<script>x</script>":       "Script tags not allowed",
		"<SCRIPT\n>x\n</ScRiPt>":   "Script tags not allowed",
		"<iframe src=x></iframe>":  "Iframe tags not allowed",
		"<img src=x onerror=y>":    "Image tags not allowed",
		"bell\x07":                 "control characters",
		"del\x7f":                  "control characters",
		"":                         "Request cannot be empty",
		strings.Repeat("x", 10001): "too long",
	}
	for in, want := range bad {
		assertRejected(t, request, quoteJSON(t, in), want)
	}
	if _, err := decodeAs[string](t, plan, quoteJSON(t, "<iframe></iframe><img src=x>")); err != nil {
		t.Errorf("a plan may hold iframe and image markup: %v", err)
	}
	assertRejected(t, plan, quoteJSON(t, "<script>x</script>"), "Script tags not allowed")
	assertRejected(t, plan, quoteJSON(t, "x\x01"), "control characters")
	assertRejected(t, plan, quoteJSON(t, strings.Repeat("x", 50001)), "too long")
	assertRejected(t, plan, quoteJSON(t, ""), "Plan cannot be empty")
}

func TestInputLengthCountsUTF16Units(t *testing.T) {
	t.Parallel()

	const schema = "input_validation.UserRequestSchema"
	// Astral characters take two UTF-16 units and BMP characters take one.
	for _, numAstral := range []int{0, 1, 2499, 4999, 5000} {
		atLimit := strings.Repeat("😀", numAstral) + strings.Repeat("π", 10000-2*numAstral)
		if got, err := decodeAs[string](t, schema, quoteJSON(t, atLimit)); err != nil || got != atLimit {
			t.Errorf("10,000 UTF-16 units with %d astral characters: %v", numAstral, err)
		}
		assertValidationIssueAt(t, schema, quoteJSON(t, atLimit+"x"), "", IssueTooBig)
	}
}

func TestModelConfigRules(t *testing.T) {
	t.Parallel()
	const schema = "input_validation.ModelConfigSchema"

	valid := `{"provider":"anthropic","model":"m","temperature":1.5,"max_tokens":100000,"base_url":"https://x.test",` +
		`"timeout_ms":1000,"mock":{"strategy":"recorded","delay_ms":5}}`
	got, err := decodeAs[ModelConfig](t, schema, valid)
	if err != nil || got.Provider != "anthropic" || got.Model != Set("m") || got.Temp != Set(1.5) ||
		got.MaxTokens != Set(100000) || got.BaseURL != Set("https://x.test") || got.TimeoutMs != Set(1000) ||
		!got.Mock.IsSet() || got.Mock.Value.DelayMs != Set(5) {
		t.Fatalf("model config = %+v, error %v", got, err)
	}
	for _, provider := range []string{"gpt-4o", " LLAMA3 ", "Ollama"} {
		doc := `{"provider":` + quoteJSON(t, provider) + `,"model":"m"}`
		if _, err := decodeAs[ModelConfig](t, schema, doc); err != nil {
			t.Errorf("provider %q must pass the lenient check: %v", provider, err)
		}
	}
	if _, err := decodeAs[ModelConfig](t, schema, `{"provider":"openai-chat"}`); err != nil {
		t.Errorf("openai-chat may omit the model: %v", err)
	}
	cases := map[string]string{
		`{"provider":"carrier-pigeon","model":"m"}`: "provider",
		`{"provider":"anthropic"}`: "Model is required for this " +
			"provider",
		`{"provider":"OPENAI-CHAT"}`:                                                  "Model is required",
		`{"provider":"mock","model":""}`:                                              "model",
		`{"provider":"mock","model":"` + strings.Repeat("m", 101) + `"}`:              "model",
		`{"provider":"mock","model":"m","temperature":2.5}`:                           "temperature",
		`{"provider":"mock","model":"m","max_tokens":0}`:                              "max_tokens",
		`{"provider":"mock","model":"m","max_tokens":100001}`:                         "max_tokens",
		`{"provider":"mock","model":"m","base_url":"not a url"}`:                      "base_url",
		`{"provider":"mock","model":"m","timeout_ms":999}`:                            "timeout_ms",
		`{"provider":"mock","model":"m","timeout_ms":300001}`:                         "timeout_ms",
		`{"provider":"mock","model":"m","mock":{"strategy":"chaos"}}`:                 "mock.strategy",
		`{"provider":"mock","model":"m","mock":{"strategy":"recorded","delay_ms":0}}`: "mock.delay_ms",
		`{"provider":"mock","model":"m","unknown":1}`:                                 "unrecognized",
	}
	for doc, want := range cases {
		assertRejected(t, schema, doc, want)
	}
}
