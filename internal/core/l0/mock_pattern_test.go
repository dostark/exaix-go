package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

type mockCallReference struct {
	Result *struct {
		Content *string  `json:"content"`
		Model   string   `json:"model"`
		CostUSD *float64 `json:"cost_usd"`
		Usage   struct {
			PromptTokens     int64 `json:"promptTokens"`
			CompletionTokens int64 `json:"completionTokens"`
			TotalTokens      int64 `json:"totalTokens"`
		} `json:"usage"`
	} `json:"result"`
	ErrorName string `json:"error_name"`
	Error     string `json:"error"`
}

type mockTracedRow struct {
	Action  string          `json:"action"`
	Target  string          `json:"target"`
	Payload json.RawMessage `json:"payload"`
}

type mockReferenceFixture struct {
	mockProviderProvenance
	Patterns []struct {
		Prompt string `json:"prompt"`
		mockCallReference
	} `json:"patterns"`
	Strategies []struct {
		Strategy string              `json:"strategy"`
		Calls    []mockCallReference `json:"calls"`
	} `json:"strategies"`
	Constructed []struct {
		ID           string              `json:"id"`
		Strategy     string              `json:"strategy"`
		Responses    []string            `json:"responses"`
		ErrorMessage *string             `json:"error_message"`
		Calls        []mockCallReference `json:"calls"`
		Go           *struct {
			Reason string `json:"reason"`
		} `json:"go"`
	} `json:"constructed"`
	Traced map[string][]mockTracedRow `json:"traced"`
}

func loadMockReference(t *testing.T) mockReferenceFixture {
	t.Helper()
	var fixture mockReferenceFixture
	loadMockProviderReference(t, mockFixture, &fixture)
	if len(fixture.Patterns) == 0 || len(fixture.Constructed) == 0 || len(fixture.Strategies) == 0 {
		t.Fatal("mock reference lacks pattern, strategy or constructed cases")
	}
	return fixture
}

// checkMockCall compares one reply or refusal with the recorded call. A non-empty goReason replaces the recording.
func checkMockCall(reply MockReply, err error, want mockCallReference, goReason string) error {
	var refusal *MockRefusalError
	switch {
	case goReason != "":
		if !errors.As(err, &refusal) || string(refusal.Reason) != goReason {
			return fmt.Errorf("got %+v, %w; want refusal %s", reply, err, goReason)
		}
	case want.Result == nil:
		if !errors.As(err, &refusal) || refusal.Reason != MockReasonFailing || refusal.Message != want.Error {
			return fmt.Errorf("got %+v, %w; want failure %q", reply, err, want.Error)
		}
	default:
		usage := want.Result.Usage
		if err != nil || want.Result.Content == nil || reply.Content != *want.Result.Content ||
			reply.Model != want.Result.Model || reply.Usage.PromptTokens != usage.PromptTokens ||
			reply.Usage.CompletionTokens != usage.CompletionTokens || reply.Usage.TotalTokens != usage.TotalTokens {
			return fmt.Errorf("got %+v, %w; want %+v", reply, err, *want.Result)
		}
	}
	return nil
}

func TestDefaultMockPatternsMatchReference(t *testing.T) {
	fixture := loadMockReference(t)
	provider, err := NewMockProvider(MockSettings{Strategy: leaf.MockStrategyPattern}, nil, DefaultMockResponses())
	if err != nil {
		t.Fatal(err)
	}
	for index, test := range fixture.Patterns {
		t.Run(strconv.Itoa(index), func(t *testing.T) {
			reply, replyErr := provider.Reply(MockRequest{Prompt: test.Prompt})
			if checkErr := checkMockCall(reply, replyErr, test.mockCallReference, ""); checkErr != nil {
				t.Fatalf("prompt %q: %v", test.Prompt, checkErr)
			}
		})
	}
	recorded, err := NewMockProvider(MockSettings{Strategy: leaf.MockStrategyRecorded}, nil, DefaultMockResponses())
	if err != nil {
		t.Fatal(err)
	}
	reply, err := recorded.Reply(MockRequest{Prompt: fixture.Patterns[0].Prompt})
	if checkErr := checkMockCall(reply, err, fixture.Patterns[0].mockCallReference, ""); checkErr != nil {
		t.Fatalf("recorded without fixtures: %v", checkErr)
	}
}

func TestDefaultMockPatternsCompileInRE2(t *testing.T) {
	patterns := DefaultMockPatterns()
	if len(patterns) == 0 {
		t.Fatal("no default patterns")
	}
	for _, pattern := range patterns {
		compiled, err := regexp.Compile(pattern.Source)
		if err != nil || pattern.Expr == nil || compiled.String() != pattern.Expr.String() || pattern.Reply == nil {
			t.Fatalf("pattern %q does not compile in RE2: %v", pattern.Source, err)
		}
	}
	if patterns[len(patterns)-1].Source != mockFallbackSource {
		t.Fatal("the fallback pattern is not last")
	}
}
