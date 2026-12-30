package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	recordMockReply   = "mock.reply"
	fieldMockStrategy = "strategy"
	// The drift warning record and its fields.
	recordMockDriftThreshold = "mock.drift.threshold"
	fieldDriftLookups        = "call_site_lookups"
	fieldDriftedCalls        = "drifted_calls"
	fieldDriftRate           = "drift_rate"
	fieldDriftThreshold      = "threshold"
	fieldDriftCallSites      = "call_sites"
)

// mockProviderBroker answers admitted completions from the mock. It opens no credential, sender or permit.
type mockProviderBroker struct {
	audit       *providerBroker
	selection   l0.ProviderSelection
	mock        *l0.MockProvider
	driftWarned atomic.Bool
}

// SelectedProviderConfig applies the boot selection to a copy of the compatible route settings.
func SelectedProviderConfig(cfg schemas.Config, selection l0.ProviderSelection) schemas.Config {
	if selection.Provider != leaf.ProviderOpenAIChat || cfg.AI == nil || cfg.AI.Compatible == nil {
		return cfg
	}
	aiCopy := *cfg.AI
	aiCopy.Provider = string(selection.Provider)
	if selection.Model != "" {
		aiCopy.Model = schemas.Set(selection.Model)
		compatCopy := *aiCopy.Compatible
		compatCopy.Model = aiCopy.Model
		aiCopy.Compatible = &compatCopy
	}
	cfg.AI = &aiCopy
	return cfg
}

// NewSelectedProviderBroker builds the route of the selected provider.
// A mock selection uses the rate limits, journal, clock, wait, ID and logger of cfg.
// It ignores the sender and the egress policy.
// A compatible selection projects its resolved provider and model onto cfg before opening NewProviderBroker.
func NewSelectedProviderBroker(
	selection l0.ProviderSelection, mock *l0.MockProvider, cfg ProviderConfig,
) (ProviderBroker, error) {
	cfg.Selection = selection
	if selection.Provider != leaf.ProviderMock {
		cfg.Config = SelectedProviderConfig(cfg.Config, selection)
		return NewProviderBroker(cfg)
	}
	if mock == nil || cfg.Journal == nil || cfg.Clock == nil || cfg.NewID == nil || selection.ID == "" {
		return nil, ErrInvalidProviderConfig
	}
	audit := ProviderConfig{
		Journal: cfg.Journal, Clock: cfg.Clock, NewID: cfg.NewID, Logger: cfg.Logger, Wait: cfg.Wait,
		Config: schemas.Config{RateLimiting: cfg.Config.RateLimiting},
	}
	if audit.Logger == nil {
		audit.Logger = slog.New(slog.DiscardHandler)
	}
	if audit.Wait == nil {
		audit.Wait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	}
	return &mockProviderBroker{
		audit: &providerBroker{cfg: audit, admission: newProviderAdmission(audit)}, selection: selection, mock: mock,
	}, nil
}

// CompleteRound journals pending tool rows with the call start, answers from the mock, then records the terminal rows.
func (b *mockProviderBroker) CompleteRound(
	ctx context.Context, call AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	if ctx.Err() != nil {
		return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderCancelled)
	}
	if !validAdmittedRound(call) {
		return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if err := b.checkRoundInput(call); err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	admitted := admittedRoundCompletion(call)
	target := admissionTarget{provider: b.selection.ID, model: b.selection.Model}
	if err := b.audit.checkCallLimit(ctx, admitted, target); err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	tokens := int64(l0.EstimateTokens(call.Request.Prompt))
	measure := l0.InputMeasure{Tokens: tokens, Encoding: l0.TokenEncodingHeuristic}
	b.audit.logInputMeasure(ctx, admitted, target.provider, target.model, measure)
	reservation, err := b.audit.admit(ctx, admitted, target, min(tokens, leaf.TokenEstimationMaxTokens), 0)
	if err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	defer reservation.release()
	return b.replyRound(ctx, call, admitted, reservation)
}

// checkRoundInput holds the input limit of a round on the request that a compatible provider would get. The mock has
// no tokenizer, so this is the length estimate.
func (b *mockProviderBroker) checkRoundInput(call AdmittedRound) error {
	if call.InputTokenLimit == 0 {
		return nil
	}
	request, err := l0.BuildCompatibleChatToolRequest(l0.CompatibleRoute{
		Profile: schemas.CompatibleProfileOpenAI, Model: b.selection.Model,
	}, call.Request)
	if err != nil {
		return providerReasonErr(mapRoundBuildError(err))
	}
	measure, err := l0.MeasureCompatibleInput(nil, b.selection.Model, call.Request.Prompt, request.Body)
	if err != nil {
		return providerReasonErr(leaf.ProviderResponseInvalid)
	}
	if call.overInputLimit(measure) {
		return providerReasonErr(leaf.ProviderContextBudgetExceeded)
	}
	return nil
}

func validAdmittedRound(call AdmittedRound) bool {
	task := call.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	classification := call.Classification
	return call.AttemptID != "" && call.TraceID != "" && call.Mode == attempt.WorkerModeSandboxed &&
		validAdmittedPrompt(task, call.Request.Prompt) &&
		(classification == leaf.DataClassificationInternal || classification == leaf.DataClassificationRestricted)
}

func admittedRoundCompletion(call AdmittedRound) AdmittedCompletion {
	return AdmittedCompletion{
		AttemptID: call.AttemptID, TraceID: call.TraceID, Mode: call.Mode, Prompt: call.Request.Prompt,
		CallSite: call.CallSite, Task: call.Task, Classification: call.Classification,
	}
}

func (b *mockProviderBroker) replyRound(
	ctx context.Context, call AdmittedRound, admitted AdmittedCompletion,
	reservation *providerReservation,
) (l0.ProviderRoundResponse, error) {
	providerID := b.selection.ID
	startedAt := b.audit.cfg.Clock().UTC()
	started := l0.BuildMockCallStarted(providerID, call.Request.Prompt, call.TraceID)
	startedInput, err := b.audit.newJournalInput(call.TraceID, providerID, l0.CompatibleCallStarted, started)
	if err != nil {
		return l0.ProviderRoundResponse{}, b.audit.auditUnavailable(admitted, l0.CompatibleCallStarted)
	}
	inputs := make([]l1.JournalInput, 0, len(call.PendingInputs)+1)
	inputs = append(inputs, slices.Clone(call.PendingInputs)...)
	inputs = append(inputs, startedInput)
	ack, err := b.audit.cfg.Journal.AppendInputs(ctx, inputs)
	if err != nil || !validJournalAck(ack, len(inputs)) {
		return l0.ProviderRoundResponse{}, b.audit.auditUnavailable(admitted, l0.CompatibleCallStarted)
	}
	reply, err := b.mock.Reply(l0.MockRequest{
		Prompt: call.Request.Prompt, CallSite: mockCallSite(call.CallSite), Tools: call.Request.Tools,
	})
	if err == nil && call.Task == AttemptTaskPlan {
		reply.Content = adaptMockPlanReply(reply.Content)
	}
	if call.CallSite != nil {
		b.warnDriftOverThreshold(admitted)
	}
	if err != nil {
		var refusal *l0.MockRefusalError
		if !errors.As(err, &refusal) {
			refusal = &l0.MockRefusalError{Reason: l0.MockReason(leaf.ProviderErrorReason)}
		}
		failure := b.recordFailure(
			ctx, admitted, string(refusal.Reason), leaf.ProviderErrorReason, refusal.Drift, startedAt,
		)
		return l0.ProviderRoundResponse{}, failure
	}
	if reply.Wait > 0 {
		if err := b.audit.cfg.Wait(ctx, reply.Wait); err != nil {
			failure := b.recordFailure(
				ctx, admitted, string(leaf.ProviderCancelled), leaf.ProviderCancelled, reply.Drift, startedAt,
			)
			return l0.ProviderRoundResponse{}, failure
		}
	}
	reservation.settle()
	elapsed := b.audit.cfg.Clock().UTC().Sub(startedAt)
	if _, terminalErr := b.recordReply(ctx, admitted, reply, elapsed); terminalErr != nil {
		return l0.ProviderRoundResponse{}, terminalErr
	}
	return mockRoundResponse(reply), nil
}

func mockRoundResponse(reply l0.MockReply) l0.ProviderRoundResponse {
	return l0.ProviderRoundResponse{
		Model: reply.Model, Content: reply.Content, FinishReason: leaf.ProviderFinishStop,
		ToolCalls:        mockRoundToolCalls(reply.ToolCalls),
		PromptTokens:     int(reply.Usage.PromptTokens),
		CompletionTokens: int(reply.Usage.CompletionTokens),
	}
}

func mockRoundToolCalls(calls []l0.MockToolCall) []l0.ProviderToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]l0.ProviderToolCall, 0, len(calls))
	for _, call := range calls {
		var input l0.ToolParams
		if err := json.Unmarshal(call.Input, &input); err != nil {
			input = nil
		}
		out = append(out, l0.ProviderToolCall{
			ID: call.ID, Name: call.Name, Input: input, RawArguments: string(call.Input),
		})
	}
	return out
}

// Complete journals the kept started row, answers from the mock, then journals the terminal rows.
// A mock refusal reaches the worker as provider_error. The failed row keeps the mock reason.
func (b *mockProviderBroker) Complete(
	ctx context.Context, call AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	if ctx.Err() != nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderCancelled)
	}
	target := admissionTarget{provider: b.selection.ID, model: b.selection.Model}
	if err := b.audit.checkCallLimit(ctx, call, target); err != nil {
		return attempt.ProviderCompletion{}, err
	}
	tokens := int64(l0.EstimateTokens(call.Prompt))
	measure := l0.InputMeasure{Tokens: tokens, Encoding: l0.TokenEncodingHeuristic}
	b.audit.logInputMeasure(ctx, call, target.provider, target.model, measure)
	reservation, err := b.audit.admit(ctx, call, target, min(tokens, leaf.TokenEstimationMaxTokens), 0)
	if err != nil {
		return attempt.ProviderCompletion{}, err
	}
	defer reservation.release()
	return b.replyAdmitted(ctx, call, reservation)
}

func (b *mockProviderBroker) replyAdmitted(
	ctx context.Context, call AdmittedCompletion, reservation *providerReservation,
) (attempt.ProviderCompletion, error) {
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
	reply, err := b.mock.Reply(l0.MockRequest{Prompt: call.Prompt, CallSite: mockCallSite(call.CallSite)})
	if err == nil && call.Task == AttemptTaskPlan {
		reply.Content = adaptMockPlanReply(reply.Content)
	}
	if call.CallSite != nil {
		b.warnDriftOverThreshold(call)
	}
	if err != nil {
		var refusal *l0.MockRefusalError
		if !errors.As(err, &refusal) {
			refusal = &l0.MockRefusalError{Reason: l0.MockReason(leaf.ProviderErrorReason)}
		}
		return attempt.ProviderCompletion{}, b.recordFailure(
			ctx, call, string(refusal.Reason), leaf.ProviderErrorReason, refusal.Drift, startedAt,
		)
	}
	if reply.Wait > 0 {
		if err := b.audit.cfg.Wait(ctx, reply.Wait); err != nil {
			return attempt.ProviderCompletion{}, b.recordFailure(
				ctx, call, string(leaf.ProviderCancelled), leaf.ProviderCancelled, reply.Drift, startedAt,
			)
		}
	}
	reservation.settle()
	return b.recordReply(ctx, call, reply, b.audit.cfg.Clock().UTC().Sub(startedAt))
}

// warnDriftOverThreshold logs one warning in the daemon run when the call-site drift rate passes the threshold.
func (b *mockProviderBroker) warnDriftOverThreshold(call AdmittedCompletion) {
	summary := b.mock.DriftSummary()
	if !summary.OverThreshold || !b.driftWarned.CompareAndSwap(false, true) {
		return
	}
	b.audit.cfg.Logger.Warn(
		recordMockDriftThreshold,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldDriftLookups, summary.TotalCallSiteLookups,
		fieldDriftedCalls, summary.DriftedCalls,
		fieldDriftRate, summary.DriftRate,
		fieldDriftThreshold, l0.MockDriftRecaptureThreshold,
		fieldDriftCallSites, summary.Fixtures,
	)
}

// mockCallSite converts the admitted call site to the fixture lookup key.
func mockCallSite(site *attempt.CallSite) *l0.CallSite {
	if site == nil {
		return nil
	}
	converted := l0.CallSite{ScenarioID: site.ScenarioID, StepID: site.StepID, CallIndex: float64(site.CallIndex)}
	if site.FlowStepID != nil {
		converted.FlowStepID = schemas.Set(*site.FlowStepID)
	}
	return &converted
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
	if reply.CostUSD.IsSet() {
		completedInput.CostUSD = schemas.Set(reply.CostUSD.Value)
	}
	usage := l0.BuildMockUsage(providerID, reply)
	usageInput, err := b.audit.newJournalInput(call.TraceID, providerID, l0.CompatibleUsageRecorded, usage)
	if err != nil {
		return attempt.ProviderCompletion{}, b.audit.auditUnavailable(call, l0.CompatibleUsageRecorded)
	}
	inputs, err := b.withDrift(call, []l1.JournalInput{completedInput, usageInput}, reply.Drift)
	if err != nil {
		return attempt.ProviderCompletion{}, b.audit.auditUnavailable(call, l0.EventMockFixtureDrift)
	}
	if !b.appendTerminal(ctx, inputs) {
		return attempt.ProviderCompletion{}, b.audit.auditUnavailable(call, l0.CompatibleCallCompleted)
	}
	b.audit.cfg.Logger.Debug(
		recordMockReply,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldMockStrategy, string(b.selection.EffectiveMockStrategy()),
		fieldProviderOutcome, providerOutcomeCompleted,
	)
	return attempt.ProviderCompletion{
		Model: reply.Model, Content: reply.Content, FinishReason: leaf.ProviderFinishStop,
	}, nil
}

// recordFailure journals the failed row with the mock code, then the drift row when there is drift.
func (b *mockProviderBroker) recordFailure(
	ctx context.Context, call AdmittedCompletion, code string, reason leaf.ProviderReason, drift *l0.MockDrift,
	startedAt time.Time,
) error {
	providerID := b.selection.ID
	elapsed := b.audit.cfg.Clock().UTC().Sub(startedAt)
	failed := l0.BuildMockCallFailed(providerID, code, reason, call.TraceID, elapsed)
	failedInput, err := b.audit.newJournalInput(call.TraceID, providerID, l0.CompatibleCallFailed, failed)
	if err != nil {
		return b.audit.auditUnavailable(call, l0.CompatibleCallFailed)
	}
	inputs, err := b.withDrift(call, []l1.JournalInput{failedInput}, drift)
	if err != nil {
		return b.audit.auditUnavailable(call, l0.EventMockFixtureDrift)
	}
	if !b.appendTerminal(ctx, inputs) {
		return b.audit.auditUnavailable(call, l0.CompatibleCallFailed)
	}
	b.audit.cfg.Logger.Warn(
		recordMockReply,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldMockStrategy, string(b.selection.EffectiveMockStrategy()),
		fieldProviderOutcome, providerOutcomeFailed,
		fieldReason, code,
	)
	return providerReasonErr(reason)
}

func (b *mockProviderBroker) withDrift(
	call AdmittedCompletion, inputs []l1.JournalInput, drift *l0.MockDrift,
) ([]l1.JournalInput, error) {
	if drift == nil {
		return inputs, nil
	}
	payload := l0.BuildMockFixtureDrift(call.AttemptID, *drift)
	input, err := b.audit.newJournalInput(call.TraceID, b.selection.ID, l0.EventMockFixtureDrift, payload)
	if err != nil {
		return nil, err
	}
	return append(inputs, input), nil
}

func (b *mockProviderBroker) appendTerminal(ctx context.Context, inputs []l1.JournalInput) bool {
	auditCtx, cancel := b.audit.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.audit.cfg.Journal.AppendInputs(auditCtx, inputs)
	return err == nil && validJournalAck(ack, len(inputs))
}
