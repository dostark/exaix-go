package l0

import (
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

//go:embed testdata/reference/token_measure.json
var tokenMeasureReference []byte

type tokenMeasureFixture struct {
	Encodings []struct {
		Model    string `json:"model"`
		Encoding string `json:"encoding"`
	} `json:"encodings"`
	Counts []struct {
		Model  string `json:"model"`
		Text   string `json:"text"`
		Tokens int64  `json:"tokens"`
	} `json:"counts"`
	Projections []struct {
		Model            string `json:"model"`
		Prompt           string `json:"prompt"`
		Body             string `json:"body"`
		Projection       string `json:"projection"`
		PromptTokens     int64  `json:"prompt_tokens"`
		ProjectionTokens int64  `json:"projection_tokens"`
		TotalTokens      int64  `json:"total_tokens"`
	} `json:"projections"`
}

func loadTokenMeasureReference(t *testing.T) tokenMeasureFixture {
	t.Helper()
	var fixture tokenMeasureFixture
	if err := json.Unmarshal(tokenMeasureReference, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Encodings) == 0 || len(fixture.Counts) == 0 || len(fixture.Projections) == 0 {
		t.Fatal("token measure reference lacks a case group")
	}
	return fixture
}

// recordedTokenizer answers the recorded count of each recorded text and refuses any other text.
type recordedTokenizer struct {
	counts map[string]int
	texts  []string
}

func (r *recordedTokenizer) CountTokens(text, _ string) (int, error) {
	r.texts = append(r.texts, text)
	count, ok := r.counts[text]
	if !ok {
		return 0, errors.New("text is not recorded")
	}
	return count, nil
}

// failingTokenizer fails every count.
type failingTokenizer struct{ calls int }

func (f *failingTokenizer) CountTokens(string, string) (int, error) {
	f.calls++
	return 0, errors.New("tokenizer failed")
}

func TestResolveTokenEncodingMatchesReference(t *testing.T) {
	for _, item := range loadTokenMeasureReference(t).Encodings {
		if got := ResolveTokenEncoding(item.Model); string(got) != item.Encoding {
			t.Errorf("ResolveTokenEncoding(%q) = %q, want %q", item.Model, got, item.Encoding)
		}
	}
}

// TestCountModelTokensUsesTheKeptMethod checks the heuristic models against the recorded counts.
// An o200k_base model asks the tokenizer. Another kept encoding uses the estimate, which no planned route pins.
func TestCountModelTokensUsesTheKeptMethod(t *testing.T) {
	for _, item := range loadTokenMeasureReference(t).Counts {
		tok := &failingTokenizer{}
		got, encoding, err := CountModelTokens(tok, item.Text, item.Model)
		switch {
		case strings.HasPrefix(item.Model, "claude-") || strings.HasPrefix(item.Model, "gemini-"):
			if err != nil || got != item.Tokens || encoding != TokenEncodingHeuristic || tok.calls != 0 {
				t.Errorf("%s %q = %d %s %v, want the recorded heuristic %d", item.Model, item.Text, got, encoding, err,
					item.Tokens)
			}
		case ResolveTokenEncoding(item.Model) != TokenEncodingO200kBase:
			if err != nil || got != int64(EstimateTokens(item.Text)) || tok.calls != 0 {
				t.Errorf("%s %q = %d %v, want the estimate", item.Model, item.Text, got, err)
			}
		case item.Text != "" && (err == nil || tok.calls != 1):
			t.Errorf("%s %q: tokenizer calls = %d, err = %v", item.Model, item.Text, tok.calls, err)
		}
	}
}

func TestMeasureCompatibleInputMatchesReference(t *testing.T) {
	for _, item := range loadTokenMeasureReference(t).Projections {
		projection, err := CompatibleProjection([]byte(item.Body))
		if err != nil || string(projection) != item.Projection {
			t.Fatalf("projection of %s = %s, %v, want %s", item.Body, projection, err, item.Projection)
		}
		tok := &recordedTokenizer{counts: map[string]int{
			item.Prompt: int(item.PromptTokens), item.Projection: int(item.ProjectionTokens),
		}}
		measure, err := MeasureCompatibleInput(tok, item.Model, item.Prompt, []byte(item.Body))
		if err != nil || measure.Tokens != item.TotalTokens || measure.Encoding != TokenEncodingO200kBase ||
			measure.TokenizerErr != nil {
			t.Fatalf("measure %s = %+v, %v, want %d", item.Prompt, measure, err, item.TotalTokens)
		}
		if len(tok.texts) != 2 || tok.texts[0] != item.Prompt || tok.texts[1] != item.Projection {
			t.Fatalf("tokenizer texts = %q", tok.texts)
		}
	}
}

func TestMeasureCompatibleInputFallsBackOnTokenizerError(t *testing.T) {
	const body = `{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"Hello, world!"}]}`
	const projection = `{"messages":[{"role":"user","content":"Hello, world!"}],"tools":[]}`
	tok := &failingTokenizer{}
	measure, err := MeasureCompatibleInput(tok, "deepseek-v4-pro", "Hello, world!", []byte(body))
	if err != nil || measure.TokenizerErr == nil || measure.Encoding != TokenEncodingHeuristic ||
		measure.Tokens != int64(EstimateTokens(projection)) {
		t.Fatalf("fallback measure = %+v, %v", measure, err)
	}
	for _, bad := range []string{``, `[]`, `{"model":"m"}`, `{"messages":{}}`, `{"messages":[],"tools":{}}`} {
		if _, err := MeasureCompatibleInput(tok, "deepseek-v4-pro", "x", []byte(bad)); err == nil {
			t.Errorf("body %q was measured", bad)
		}
	}
}

func TestCompatibleProjectionKeepsTools(t *testing.T) {
	const body = `{"model":"m","tools":[{"type":"function"}],"messages":[{"role":"user","content":"a<b&c"}]}`
	const want = `{"messages":[{"role":"user","content":"a<b&c"}],"tools":[{"type":"function"}]}`
	if got, err := CompatibleProjection([]byte(body)); err != nil || string(got) != want {
		t.Fatalf("projection = %s, %v, want %s", got, err, want)
	}
	// JSON.stringify writes this exact text for the same content: short escapes, lower-case \u escapes,
	// and raw DEL, U+2028, <, > and &.
	const controls = "{\"messages\":[{\"content\":\"\\u0001\\t\\b\\f\\u007f\\u2028<>&\\u001f\\\"\\\\/\"}]}"
	const stringified = "{\"messages\":[{\"content\":" +
		"\"\\u0001\\t\\b\\f\u007f\u2028<>&\\u001f\\\"\\\\/\"}],\"tools\":[]}"
	if got, err := CompatibleProjection([]byte(controls)); err != nil || string(got) != stringified {
		t.Fatalf("control projection = %s, %v, want %s", got, err, stringified)
	}
}
