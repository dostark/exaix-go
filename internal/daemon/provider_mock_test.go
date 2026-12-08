package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	mockRoutePrompt  = "Implement the login page with tests."
	mockRouteTraceID = "trace-1"
)

func newMockRoute(
	t *testing.T, journal daemon.Journal, mockConfig schemas.MockConfig,
) (daemon.ProviderBroker, error) {
	t.Helper()
	selection, err := l0.ResolveProviderSelection(&schemas.AiConfig{Mock: &mockConfig}, l0.SelectionEnv{})
	if err != nil {
		t.Fatal(err)
	}
	mock, err := l0.NewMockProvider(selection.Mock, nil, l0.DefaultMockResponses())
	if err != nil {
		t.Fatal(err)
	}
	var ids atomic.Int64
	return daemon.NewMockProviderBroker(daemon.MockProviderConfig{
		Selection: selection,
		Mock:      mock,
		Journal:   journal,
		Clock:     func() time.Time { return time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC) },
		NewID:     func() (string, error) { return fmt.Sprintf("row-%d", ids.Add(1)), nil },
	})
}

func TestMockPatternRouteJournalsCallRows(t *testing.T) {
	journal := &providerTestJournal{}
	route, err := newMockRoute(t, journal, schemas.MockConfig{Strategy: leaf.MockStrategyPattern})
	if err != nil {
		t.Fatal(err)
	}
	completion, err := route.Complete(context.Background(), daemon.AdmittedCompletion{
		AttemptID: "attempt-1", TraceID: mockRouteTraceID, Mode: attempt.WorkerModeSandboxed, Prompt: mockRoutePrompt,
	})
	if err != nil {
		t.Fatal(err)
	}
	reference, err := l0.NewMockProvider(l0.MockSettings{Strategy: leaf.MockStrategyPattern}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := reference.Reply(l0.MockRequest{Prompt: mockRoutePrompt})
	if err != nil {
		t.Fatal(err)
	}
	if completion != (attempt.ProviderCompletion{
		Model: reply.Model, Content: reply.Content, FinishReason: leaf.ProviderFinishStop,
	}) {
		t.Fatalf("completion = %+v", completion)
	}
	assertMockRouteRows(t, journal, reply)
}

// assertMockRouteRows checks the action, target, trace, payload and token columns of the three kept rows.
func assertMockRouteRows(t *testing.T, journal *providerTestJournal, reply l0.MockReply) {
	t.Helper()
	const providerID = "mock-pattern-mock-model"
	want := []struct {
		action  string
		payload any
		tokens  [2]int64
	}{
		{l0.CompatibleCallStarted, l0.BuildMockCallStarted(providerID, mockRoutePrompt, mockRouteTraceID), [2]int64{}},
		{
			l0.CompatibleCallCompleted, l0.BuildMockCallCompleted(providerID, reply, mockRouteTraceID, 0),
			[2]int64{reply.Usage.PromptTokens, reply.Usage.CompletionTokens},
		},
		{l0.CompatibleUsageRecorded, l0.BuildMockUsage(providerID, reply), [2]int64{}},
	}
	if len(journal.records) != len(want) {
		t.Fatalf("journal actions = %v, want %d rows", journal.actions(), len(want))
	}
	for index, row := range journal.records {
		encoded, err := json.Marshal(want[index].payload)
		if err != nil {
			t.Fatal(err)
		}
		if row.ActionType != want[index].action || row.Target == nil || *row.Target != providerID ||
			row.TraceID != mockRouteTraceID || row.Payload != string(encoded) ||
			[2]int64{row.PromptTokens, row.CompletionTokens} != want[index].tokens {
			t.Fatalf("row %d = %+v, want %s %s", index, row, want[index].action, encoded)
		}
	}
	if completed := journal.recordFor(t, l0.CompatibleCallCompleted); completed.CostUSD != nil {
		t.Fatalf("mock completion cost column = %v, want null", *completed.CostUSD)
	}
}

func TestMockRouteRefusesUnroutedStrategy(t *testing.T) {
	for name, mockConfig := range map[string]schemas.MockConfig{
		"scripted": {Strategy: leaf.MockStrategyScripted},
		"failing":  {Strategy: leaf.MockStrategyFailing},
		"slow":     {Strategy: leaf.MockStrategySlow},
		"recorded": {Strategy: leaf.MockStrategyRecorded, FixturesDir: schemas.Set("fixtures")},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := newMockRoute(t, &providerTestJournal{}, mockConfig); !errors.Is(
				err, daemon.ErrMockStrategyUnrouted,
			) {
				t.Fatalf("err = %v, want %v", err, daemon.ErrMockStrategyUnrouted)
			}
		})
	}
	recorded := schemas.MockConfig{Strategy: leaf.MockStrategyRecorded}
	if _, err := newMockRoute(t, &providerTestJournal{}, recorded); err != nil {
		t.Fatalf("recorded without fixtures: %v", err)
	}
}

func TestMockRouteRefusesWhenJournalFails(t *testing.T) {
	journal := &providerTestJournal{
		intercept: func(int, []l1.JournalInput, l1.JournalAck) (l1.JournalAck, error) {
			return l1.JournalAck{}, errJournalDown
		},
	}
	route, err := newMockRoute(t, journal, schemas.MockConfig{Strategy: leaf.MockStrategyPattern})
	if err != nil {
		t.Fatal(err)
	}
	_, err = route.Complete(context.Background(), daemon.AdmittedCompletion{
		AttemptID: "attempt-1", TraceID: "trace-1", Mode: attempt.WorkerModeSandboxed, Prompt: "hello",
	})
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
}
