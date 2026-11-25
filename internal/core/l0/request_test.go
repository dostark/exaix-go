package l0

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

const requestMilestoneDecoder = "milestone_event.ExecutionMilestoneSchema"

type retryConfigCase struct {
	Input  PartialRetryPolicyConfig `json:"input"`
	Valid  bool                     `json:"valid"`
	Config RetryPolicyConfig        `json:"config"`
}

type retryDelayCase struct {
	Config       RetryPolicyConfig `json:"config"`
	Attempt      int               `json:"attempt"`
	JitterSample float64           `json:"jitter_sample"`
	DelayMs      int64             `json:"delay_ms"`
}

type milestoneProjection struct {
	Milestone json.RawMessage `json:"milestone"`
	Event     struct {
		EventID   string          `json:"eventId"`
		TraceID   string          `json:"traceId"`
		Timestamp string          `json:"timestamp"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
	} `json:"event"`
}

type requestFixture struct {
	MinPrefix          int               `json:"min_request_id_prefix_chars"`
	FrontmatterSamples []json.RawMessage `json:"frontmatter_samples"`
	ParsedFileSamples  []json.RawMessage `json:"parsed_file_samples"`
	CancelSamples      []json.RawMessage `json:"cancel_result_samples"`
	RetrySamples       struct {
		Context []json.RawMessage `json:"context"`
		Result  []json.RawMessage `json:"result"`
	} `json:"retry_samples"`
	RetryConfigs []retryConfigCase `json:"retry_configs"`
	RetryPresets struct {
		Default RetryPolicyConfig `json:"default"`
		LLM     RetryPolicyConfig `json:"llm"`
		API     RetryPolicyConfig `json:"api"`
	} `json:"retry_presets"`
	RetryDelays []retryDelayCase      `json:"retry_delays"`
	Milestones  []milestoneProjection `json:"milestone_projections"`
}

func loadRequestFixture(t *testing.T) requestFixture {
	t.Helper()
	var ref requestFixture
	loadBehaviorFixture(t, "request", &ref)
	return ref
}

func TestKeptRequestAndObservabilityMatchReference(t *testing.T) {
	ref := loadRequestFixture(t)
	if MinRequestIdPrefixChars != ref.MinPrefix {
		t.Fatalf("got %d, want %d", MinRequestIdPrefixChars, ref.MinPrefix)
	}
	for _, sample := range ref.FrontmatterSamples {
		assertRoundTrip[RequestFrontmatter](t, sample)
	}
	for _, sample := range ref.ParsedFileSamples {
		assertRoundTrip[ParsedRequestFile](t, sample)
	}
	for _, sample := range ref.CancelSamples {
		assertRoundTrip[RequestCancelResult](t, sample)
	}
	for _, sample := range ref.RetrySamples.Context {
		assertRoundTrip[RetryContext](t, sample)
	}
	for _, sample := range ref.RetrySamples.Result {
		assertRoundTrip[RetryResult[string]](t, sample)
	}
	for _, tc := range ref.Milestones {
		checkMilestoneProjection(t, tc)
	}
}

func checkMilestoneProjection(t *testing.T, tc milestoneProjection) {
	t.Helper()
	decoded, err := schemas.Decoders()[requestMilestoneDecoder](tc.Milestone, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode milestone: %v", err)
	}
	milestone, ok := decoded.(schemas.ExecutionMilestone)
	if !ok {
		t.Fatalf("decoder returned %T", decoded)
	}
	got := MilestoneStreamingEvent(milestone, tc.Event.EventID, tc.Event.Timestamp)
	if got.EventID != tc.Event.EventID || got.TraceID != tc.Event.TraceID ||
		got.Timestamp != tc.Event.Timestamp || string(got.Type) != tc.Event.Type {
		t.Fatalf("envelope: got %+v, want %+v", got, tc.Event)
	}
	payload, err := json.Marshal(valueToAny(schemas.Value{Kind: schemas.KindMap, Fields: got.Payload}))
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	requireSameJSON(t, payload, tc.Event.Payload)
}

// valueToAny converts a normalized value to plain JSON data.
func valueToAny(value schemas.Value) any {
	switch value.Kind {
	case schemas.KindMap:
		out := map[string]any{}
		for key, field := range value.Fields {
			if field.Kind != schemas.KindAbsent {
				out[key] = valueToAny(field)
			}
		}
		return out
	case schemas.KindList:
		out := make([]any, len(value.Items))
		for i, item := range value.Items {
			out[i] = valueToAny(item)
		}
		return out
	case schemas.KindBool:
		return value.Bool
	case schemas.KindInt, schemas.KindFloat:
		return json.Number(value.Number)
	case schemas.KindNull, schemas.KindAbsent:
		return nil
	case schemas.KindString, schemas.KindDatetime, schemas.KindLocalDatetime, schemas.KindDate, schemas.KindTime:
		return value.Text
	}
	return nil
}

func TestRetryPolicyConfigMatchesReference(t *testing.T) {
	ref := loadRequestFixture(t)
	for _, tc := range ref.RetryConfigs {
		got, err := NewRetryPolicyConfig(tc.Input)
		if tc.Valid != (err == nil) {
			t.Errorf("%+v: got error %v, want valid %v", tc.Input, err, tc.Valid)
			continue
		}
		if tc.Valid && !equalRetryConfig(got, tc.Config) {
			t.Errorf("%+v: got %+v, want %+v", tc.Input, got, tc.Config)
		}
	}
	checks := map[string][2]RetryPolicyConfig{
		"default": {CreateRetryPolicy(), ref.RetryPresets.Default},
		"llm":     {CreateLLMRetryPolicy(), ref.RetryPresets.LLM},
		"api":     {CreateAPIRetryPolicy(), ref.RetryPresets.API},
	}
	for name, pair := range checks {
		if !equalRetryConfig(pair[0], pair[1]) {
			t.Errorf("%s preset: got %+v, want %+v", name, pair[0], pair[1])
		}
	}
}

func equalRetryConfig(a, b RetryPolicyConfig) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ja) == string(jb)
}

func TestRetryDelayMatchesReference(t *testing.T) {
	for _, tc := range loadRequestFixture(t).RetryDelays {
		if got := CalculateRetryDelay(tc.Config, tc.Attempt, tc.JitterSample); got != tc.DelayMs {
			t.Errorf("attempt %d sample %v: got %d, want %d", tc.Attempt, tc.JitterSample, got, tc.DelayMs)
		}
	}
}

func TestRetryPresetsReturnFreshConfigs(t *testing.T) {
	first := CreateRetryPolicy()
	first.RetryableErrors[0] = "Changed"
	if CreateRetryPolicy().RetryableErrors[0] == "Changed" {
		t.Fatal("a caller changed the shared retryable error list")
	}
}

func FuzzCalculateRetryDelay(f *testing.F) {
	f.Add(3, 0.5)
	f.Add(0, 0.0)
	f.Add(1000, 1.0)
	config := CreateLLMRetryPolicy()
	f.Fuzz(func(t *testing.T, attempt int, sample float64) {
		if math.IsNaN(sample) || sample < 0 || sample > 1 {
			t.Skip()
		}
		delay := CalculateRetryDelay(config, attempt, sample)
		maxDelay := int64(config.MaxDelayMs * (1 + config.JitterFactor))
		if delay < 0 || delay > maxDelay {
			t.Fatalf("delay %d is outside 0..%d", delay, maxDelay)
		}
	})
}
