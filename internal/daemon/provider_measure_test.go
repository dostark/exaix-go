package daemon_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// sampleProjection is the kept projection of the sample call: the request messages and an empty tool list.
const sampleProjection = `{"messages":[{"role":"user","content":"summarize fixture"}],"tools":[]}`

// measureEvents records the tokenizer calls and the sends in one ordered list.
type measureEvents struct {
	mu     sync.Mutex
	events []string
	fail   bool
}

func (e *measureEvents) add(event string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, event)
}

func (e *measureEvents) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.events)
}

// CountTokens records the text and answers its byte length, or fails when fail is set.
func (e *measureEvents) CountTokens(text, _ string) (int, error) {
	e.add("count:" + text)
	if e.fail {
		return 0, errors.New("tokenizer failed")
	}
	return len(text), nil
}

type measureRecord struct {
	Msg         string `json:"msg"`
	Level       string `json:"level"`
	AttemptID   string `json:"attempt_id"`
	Provider    string `json:"provider"`
	Model       string `json:"model"`
	Encoding    string `json:"encoding"`
	InputTokens int64  `json:"input_tokens"`
}

func measureRecords(t *testing.T, logs *logBuffer) []measureRecord {
	t.Helper()
	var records []measureRecord
	scanner := bufio.NewScanner(strings.NewReader(logs.String()))
	for scanner.Scan() {
		var record measureRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatal(err)
		}
		if record.Msg == "provider.measure" {
			records = append(records, record)
		}
	}
	return records
}

func measuredRoute(t *testing.T, events *measureEvents, logs *logBuffer) daemon.ProviderBroker {
	t.Helper()
	succeed := &fakeProviderSender{}
	sender := &fakeProviderSender{onSend: func(ctx context.Context, permit broker.EgressPermit) (
		daemon.ProviderHTTPResult, error,
	) {
		events.add("send:" + string(permit.Body()))
		return succeed.Send(ctx, permit, time.Minute)
	}}
	cfg := validProviderConfig(&providerTestJournal{}, sender, logs)
	cfg.Tokenizer = events
	route, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return route
}

// TestRemoteCallMeasuredBeforeSend checks that the tokenizer counts the prompt and the projection of the sent body
// before the send, and that the daemon records the measurement.
func TestRemoteCallMeasuredBeforeSend(t *testing.T) {
	events := &measureEvents{}
	logs := &logBuffer{}
	call := sampleAdmittedCall()
	if _, err := measuredRoute(t, events, logs).Complete(context.Background(), call); err != nil {
		t.Fatal(err)
	}
	got := events.list()
	if len(got) != 3 || got[0] != "count:"+call.Prompt || got[1] != "count:"+sampleProjection ||
		!strings.HasPrefix(got[2], "send:") {
		t.Fatalf("events = %q", got)
	}
	projection, err := l0.CompatibleProjection([]byte(strings.TrimPrefix(got[2], "send:")))
	if err != nil || string(projection) != sampleProjection {
		t.Fatalf("projection of the sent body = %s, %v", projection, err)
	}
	want := measureRecord{
		Msg: "provider.measure", Level: "DEBUG", AttemptID: call.AttemptID, Provider: "openai-chat-compat-fixture-v1",
		Model: "compat-fixture-v1", Encoding: string(l0.TokenEncodingO200kBase),
		InputTokens: int64(len(sampleProjection)),
	}
	if records := measureRecords(t, logs); len(records) != 1 || records[0] != want {
		t.Fatalf("measure records = %+v, want %+v", records, want)
	}
}

func TestTokenizerErrorFallsBackToEstimate(t *testing.T) {
	events := &measureEvents{fail: true}
	logs := &logBuffer{}
	if _, err := measuredRoute(t, events, logs).Complete(context.Background(), sampleAdmittedCall()); err != nil {
		t.Fatal(err)
	}
	records := measureRecords(t, logs)
	if len(records) != 1 || records[0].Level != "WARN" || records[0].Encoding != string(l0.TokenEncodingHeuristic) ||
		records[0].InputTokens != int64(l0.EstimateTokens(sampleProjection)) {
		t.Fatalf("fallback records = %+v", records)
	}
}

func TestMockCallMeasuredByEstimate(t *testing.T) {
	events := &measureEvents{}
	logs := &logBuffer{}
	cfg := validProviderConfig(&providerTestJournal{}, &fakeProviderSender{}, logs)
	cfg.Tokenizer = events
	selection, err := l0.ResolveProviderSelection(&schemas.AiConfig{}, l0.SelectionEnv{
		Provider: schemas.Set(string(leaf.ProviderMock)),
	})
	if err != nil {
		t.Fatal(err)
	}
	mock, err := l0.NewMockProvider(selection.Mock, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	route, err := daemon.NewSelectedProviderBroker(selection, mock, cfg)
	if err != nil {
		t.Fatal(err)
	}
	call := sampleAdmittedCall()
	if _, err := route.Complete(context.Background(), call); err != nil {
		t.Fatal(err)
	}
	records := measureRecords(t, logs)
	if len(events.list()) != 0 || len(records) != 1 || records[0].Encoding != string(l0.TokenEncodingHeuristic) ||
		records[0].InputTokens != int64(l0.EstimateTokens(call.Prompt)) || records[0].Provider != selection.ID {
		t.Fatalf("tokenizer calls = %q, records = %+v", events.list(), records)
	}
}

func TestOpenRouterTokenizerMap(t *testing.T) {
	t.Parallel()
	table := l0.DefaultOpenRouterCapabilities()
	gpt, ok := table.Lookup("openai/gpt-4o-mini")
	if !ok || gpt.Tokenizer != "GPT" || gpt.EstimatorModel("openai/gpt-4o-mini") != "gpt-4o" {
		t.Fatalf("recorded GPT capability = %+v", gpt)
	}
	cases := []struct {
		name       string
		capability l0.OpenRouterCapability
		configured string
		want       string
	}{
		{"claude family", l0.OpenRouterCapability{Tokenizer: "Claude"}, "anthropic/claude-sonnet-4", "claude-sonnet-4"},
		{"gemini family", l0.OpenRouterCapability{Tokenizer: "Gemini"}, "google/gemini-2.5-pro", "gemini-2.5-flash"},
		{"other family", l0.OpenRouterCapability{Tokenizer: "Other"}, "vendor/model", "vendor/model"},
		{"unknown family", l0.OpenRouterCapability{Tokenizer: "Router"}, "vendor/router", "vendor/router"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.capability.EstimatorModel(tc.configured); got != tc.want {
				t.Fatalf("EstimatorModel = %q, want %q", got, tc.want)
			}
		})
	}
	if got := daemon.MeasureModelForRoute(l0.CompatibleRoute{
		Kind: l0.RouteKindOpenRouter, Model: "openai/gpt-4o-mini",
	}); got != "gpt-4o" {
		t.Fatalf("measured OpenRouter model = %q, want gpt-4o", got)
	}
	if got := daemon.MeasureModelForRoute(l0.CompatibleRoute{
		Kind: l0.RouteKindOpenRouter, Model: "vendor/unknown",
	}); got != "vendor/unknown" {
		t.Fatalf("unknown OpenRouter model = %q", got)
	}
	if got := daemon.MeasureModelForRoute(l0.CompatibleRoute{
		Kind: l0.RouteKindCompatibleChat, Model: "deepseek-flash",
	}); got != "deepseek-flash" {
		t.Fatalf("compatible model = %q", got)
	}
}
