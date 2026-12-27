package tokenizer_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tiktoken-go/tokenizer/codec"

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

// TestCountTokensBoundsWhitespaceRuns checks that a long whitespace run needs linear time, that the count of a run
// up to the bound is the count of the library, and that a cut run differs by a few tokens only.
func TestCountTokensBoundsWhitespaceRuns(t *testing.T) {
	tok, library := tokenizer.NewO200k(), codec.NewO200kBase()
	count := func(text string) int {
		t.Helper()
		got, err := tok.CountTokens(text, "")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	want := func(text string) int {
		t.Helper()
		got, err := library.Count(text)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	count("load the vocabulary")

	units := []string{" \n", "\n ", "\t\n", " \r", "\r\n", " ", "\n", "\u00a0\n", "\u2028\n", "   \n\t", ".\n\n"}
	for _, unit := range units {
		for _, runes := range []int{1023, 1024} {
			text := "a" + firstRunes(strings.Repeat(unit, runes), runes) + "b"
			if got, exact := count(text), want(text); got != exact {
				t.Errorf("run of %d runes of %q = %d tokens, want %d", runes, unit, got, exact)
			}
		}
		text := "word" + firstRunes(strings.Repeat(unit, 4000), 4000) + "word"
		if got, exact := count(text), want(text); max(got-exact, exact-got) > 8 {
			t.Errorf("run of 4000 runes of %q = %d tokens, want %d with a difference of at most 8", unit, got, exact)
		}
	}

	// A linear count needs 16 times the time of the small text and a quadratic count 256 times.
	elapsed := func(size int) time.Duration {
		start := time.Now()
		count(strings.Repeat(" \n", size/len(" \n")))
		return time.Since(start)
	}
	small := elapsed(16 << 10)
	if large, limit := elapsed(256<<10), max(5*time.Second, 64*small); large > limit {
		t.Errorf("256 KiB of space and line feed took %v, want at most %v", large, limit)
	}
}

func firstRunes(text string, limit int) string { return string([]rune(text)[:limit]) }
