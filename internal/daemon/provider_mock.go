package daemon

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const recordMockReply = "mock.reply"

// ErrMockStrategyUnrouted reports a mock strategy that the daemon route does not answer yet.
var ErrMockStrategyUnrouted = errors.New("mock_strategy_unrouted")

// MockProviderConfig supplies the selection, the mock and the journal of the mock provider route.
type MockProviderConfig struct {
	Selection l0.ProviderSelection
	Mock      *l0.MockProvider
	Journal   Journal
	Clock     func() time.Time
	NewID     func() (string, error)
	Logger    *slog.Logger
}

// mockProviderBroker answers admitted completions from the mock. It opens no credential, sender or permit.
type mockProviderBroker struct {
	audit     *providerBroker
	selection l0.ProviderSelection
	mock      *l0.MockProvider
}

// NewMockProviderBroker builds the mock route. It answers only the pattern strategy.
func NewMockProviderBroker(cfg MockProviderConfig) (ProviderBroker, error) {
	if cfg.Mock == nil || cfg.Journal == nil || cfg.Clock == nil || cfg.NewID == nil ||
		cfg.Selection.Provider != leaf.ProviderMock || cfg.Selection.ID == "" {
		return nil, ErrInvalidProviderConfig
	}
	if cfg.Selection.EffectiveMockStrategy() != leaf.MockStrategyPattern {
		return nil, ErrMockStrategyUnrouted
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	audit := &providerBroker{cfg: ProviderConfig{
		Journal: cfg.Journal, Clock: cfg.Clock, NewID: cfg.NewID, Logger: cfg.Logger,
	}}
	return &mockProviderBroker{audit: audit, selection: cfg.Selection, mock: cfg.Mock}, nil
}

// Complete journals the kept started row, answers from the mock, then journals the completed and usage rows.
func (b *mockProviderBroker) Complete(
	ctx context.Context, call AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	if ctx.Err() != nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderCancelled)
	}
	providerID := b.selection.ID
	startedAt := b.audit.cfg.Clock().UTC()
	started := l0.BuildMockCallStarted(providerID, call.Prompt, call.TraceID)
	startedInput, err := b.audit.newJournalInput(call.TraceID, providerID, l0.CompatibleCallStarted, started)
	if err != nil {
		return attempt.ProviderCompletion{}, b.audit.auditUnavailable(call, l0.CompatibleCallStarted)
	}
	ack, err := b.audit.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{startedInput})
	if err != nil || !validJournalAck(ack, singleRowAckCount) {
		return attempt.ProviderCompletion{}, b.audit.auditUnavailable(call, l0.CompatibleCallStarted)
	}
	reply, err := b.mock.Reply(l0.MockRequest{Prompt: call.Prompt})
	if err != nil {
		// The pattern table ends with a pattern that matches every prompt, so the pattern strategy never refuses.
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderErrorReason)
	}
	return b.recordReply(ctx, call, reply, b.audit.cfg.Clock().UTC().Sub(startedAt))
}

func (b *mockProviderBroker) recordReply(
	ctx context.Context, call AdmittedCompletion, reply l0.MockReply, elapsed time.Duration,
) (attempt.ProviderCompletion, error) {
	providerID := b.selection.ID
	completed := l0.BuildMockCallCompleted(providerID, reply, call.TraceID, elapsed)
	completedInput, err := b.audit.newJournalInput(call.TraceID, providerID, l0.CompatibleCallCompleted, completed)
	if err != nil {
		return attempt.ProviderCompletion{}, b.audit.auditUnavailable(call, l0.CompatibleCallCompleted)
	}
	completedInput.PromptTokens = reply.Usage.PromptTokens
	completedInput.CompletionTokens = reply.Usage.CompletionTokens
	completedInput.CostUSD = schemas.Null[float64]()
	usage := l0.BuildMockUsage(providerID, reply)
	usageInput, err := b.audit.newJournalInput(call.TraceID, providerID, l0.CompatibleUsageRecorded, usage)
	if err != nil {
		return attempt.ProviderCompletion{}, b.audit.auditUnavailable(call, l0.CompatibleUsageRecorded)
	}
	auditCtx, cancel := b.audit.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.audit.cfg.Journal.AppendInputs(auditCtx, []l1.JournalInput{completedInput, usageInput})
	if err != nil || !validJournalAck(ack, doubleRowAckCount) {
		return attempt.ProviderCompletion{}, b.audit.auditUnavailable(call, l0.CompatibleCallCompleted)
	}
	b.audit.cfg.Logger.Debug(
		recordMockReply,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldProviderOutcome, providerOutcomeCompleted,
	)
	return attempt.ProviderCompletion{
		Model: reply.Model, Content: reply.Content, FinishReason: leaf.ProviderFinishStop,
	}, nil
}
