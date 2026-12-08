package tokenizer_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform/tokenizer"
)

const tokenMeasureReference = "../../core/l0/testdata/reference/token_measure.json"

type tokenReference struct {
	Counts []struct {
		Model  string `json:"model"`
		Text   string `json:"text"`
		Tokens int    `json:"tokens"`
	} `json:"counts"`
	Projections []struct {
		Model            string `json:"model"`
		Prompt           string `json:"prompt"`
		Body             string `json:"body"`
		Projection       string `json:"projection"`
		PromptTokens     int    `json:"prompt_tokens"`
		ProjectionTokens int    `json:"projection_tokens"`
		TotalTokens      int64  `json:"total_tokens"`
	} `json:"projections"`
}

func loadTokenReference(t *testing.T) tokenReference {
	t.Helper()
	data, err := os.ReadFile(tokenMeasureReference)
	if err != nil {
		t.Fatal(err)
	}
	var reference tokenReference
	if err := json.Unmarshal(data, &reference); err != nil {
		t.Fatal(err)
	}
	if len(reference.Counts) == 0 || len(reference.Projections) == 0 {
		t.Fatal("token measure reference lacks counts or projections")
	}
	return reference
}

// TestO200kMatchesReference checks every recorded count of an o200k_base model, every projection count
// and the full measurement with the real tokenizer. Special-token text counts as plain text.
func TestO200kMatchesReference(t *testing.T) {
	reference := loadTokenReference(t)
	tok := tokenizer.NewO200k()
	exact := 0
	for _, item := range reference.Counts {
		if l0.ResolveTokenEncoding(item.Model) != l0.TokenEncodingO200kBase ||
			strings.HasPrefix(item.Model, "claude-") || strings.HasPrefix(item.Model, "gemini-") {
			continue
		}
		exact++
		if got, err := tok.CountTokens(item.Text, item.Model); err != nil || got != item.Tokens {
			t.Errorf("%s %q = %d, %v, want %d", item.Model, item.Text, got, err, item.Tokens)
		}
	}
	if exact == 0 {
		t.Fatal("no recorded o200k_base count")
	}
	assertProjectionCounts(t, tok, reference)
}

// assertProjectionCounts checks the prompt count, the projection count and the measurement of each projection case.
func assertProjectionCounts(t *testing.T, tok l0.Tokenizer, reference tokenReference) {
	t.Helper()
	for _, item := range reference.Projections {
		prompt, promptErr := tok.CountTokens(item.Prompt, item.Model)
		projection, projectionErr := tok.CountTokens(item.Projection, item.Model)
		if promptErr != nil || projectionErr != nil || prompt != item.PromptTokens ||
			projection != item.ProjectionTokens {
			t.Errorf("%s %q = %d and %d, want %d and %d", item.Model, item.Prompt, prompt, projection,
				item.PromptTokens, item.ProjectionTokens)
		}
		measure, err := l0.MeasureCompatibleInput(tok, item.Model, item.Prompt, []byte(item.Body))
		if err != nil || measure.Tokens != item.TotalTokens || measure.TokenizerErr != nil {
			t.Errorf("measure %s %q = %+v, %v, want %d", item.Model, item.Prompt, measure, err, item.TotalTokens)
		}
	}
}

func TestO200kIsSafeForConcurrentUse(t *testing.T) {
	const text, want = "Hello, world!", 4
	tok := tokenizer.NewO200k()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			got, err := tok.CountTokens(text, "gpt-6-luna")
			if err == nil && got != want {
				err = fmt.Errorf("count = %d, want %d", got, want)
			}
			if err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent count failed: %v", err)
	}
}
