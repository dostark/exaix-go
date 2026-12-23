package daemon

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventEgressAllowed records a committed outbound provider permit.
	EventEgressAllowed = "broker.egress.allowed"
	// EventEgressDenied records a denied outbound provider request.
	EventEgressDenied = "broker.egress.denied"
	// ProviderTerminalAuditBudget bounds one terminal provider journal append after cancellation.
	ProviderTerminalAuditBudget = 2 * time.Second
	// ProviderEgressBrokered reports an active local provider mediation policy.
	ProviderEgressBrokered = "brokered"

	recordProviderCall          = "provider.call"
	recordProviderAuditDegraded = "broker.audit.degraded"
	fieldProviderOutcome        = "outcome"
	fieldProviderOrdinal        = "ordinal"
	fieldProviderDest           = "destination_id"
	egressOutcomeAllowed        = "allowed"
	egressOutcomeDenied         = "denied"
	providerOutcomeCompleted    = "completed"
	providerOutcomeFailed       = "failed"
	initialPermitOrdinal        = 1
	singleRowAckCount           = 1
	doubleRowAckCount           = 2
	roundStartExtraRows         = 2
	httpStatusOKMin             = 200
	httpStatusRedirectMin       = 300
	httpStatusClientErrorMin    = 400
	httpStatusServerErrorMin    = 500
	zeroAckDigest               = "0000000000000000000000000000000000000000000000000000000000000000"
)

// ErrInvalidProviderConfig reports missing dependencies on ProviderConfig.
var ErrInvalidProviderConfig = errors.New("invalid_provider_config")

// ProviderEgressConfigured checks the startup policy without credential lookup or network access.
func ProviderEgressConfigured(cfg schemas.Config) bool {
	route, err := l0.ResolveCompatibleRoute(cfg.AI)
	return err == nil && cfg.System.HasAllowNet && broker.EgressConfigured(
		cfg.Security.Egress, cfg.System.AllowNet, broker.EgressRequest{
			Route: route, Purpose: leaf.EgressPurposeGeneration, Classification: leaf.DataClassificationInternal,
		},
	)
}

// ProviderSendStage identifies the transport boundary reached before a send completes or fails.
type ProviderSendStage string

const (
	// ProviderSendStagePolicy reports a pre-send permit, credential, DNS, or TLS refusal.
	ProviderSendStagePolicy ProviderSendStage = "pre_send_policy"
	// ProviderSendStageDial reports a transient connection setup failure before any request write.
	ProviderSendStageDial ProviderSendStage = "pre_send_dial"
	// ProviderSendStagePostWrite reports that RoundTrip began or an HTTP response arrived.
	ProviderSendStagePostWrite ProviderSendStage = "post_write"
)

// ProviderHTTPResult carries the numeric status, parsed completion, and bounded retry metadata.
type ProviderHTTPResult struct {
	StatusCode int
	Result     l0.CompatibleChatResult
	RetryAfter time.Duration
	Stage      ProviderSendStage
}

// ProviderSendError classifies an adapter refusal or failure without exposing raw wire details.
type ProviderSendError struct {
	Reason            leaf.ProviderReason
	StatusCode        int
	RetryAfter        time.Duration
	Stage             ProviderSendStage
	WriteMayHaveBegun bool
}

// Error returns the closed provider reason text.
func (e *ProviderSendError) Error() string {
	if e == nil || !e.Reason.Valid() {
		return string(leaf.ProviderErrorReason)
	}
	return string(e.Reason)
}

// ProviderRoundHTTPResult carries the numeric status, parsed tool round, and bounded retry metadata.
type ProviderRoundHTTPResult struct {
	StatusCode int
	Result     l0.CompatibleChatToolRoundResult
	RetryAfter time.Duration
	Stage      ProviderSendStage
}

// ProviderSender executes one broker-authorized HTTP send.
type ProviderSender interface {
	Send(ctx context.Context, permit broker.EgressPermit) (ProviderHTTPResult, error)
	SendRound(ctx context.Context, permit broker.EgressPermit) (ProviderRoundHTTPResult, error)
}

// AdmittedCompletion binds one provider completion request to an admitted attempt.
// CallSite is the admitted call site. Only the mock route reads it.
type AdmittedCompletion struct {
	AttemptID      string
	TraceID        string
	Mode           attempt.WorkerMode
	Prompt         string
	CallSite       *attempt.CallSite
	Task           string
	Classification leaf.DataClassification
	MaxTokens      *int64
	Temperature    *float64
}

// ProviderConfig supplies the trusted configuration and dependencies of a provider broker.
type ProviderConfig struct {
	Config           schemas.Config
	ConfigGeneration string
	// CurrentGeneration returns the active config generation for egress rows. Nil uses ConfigGeneration.
	CurrentGeneration func() string
	Sender            ProviderSender
	Journal           Journal
	Clock             func() time.Time
	Wait              func(ctx context.Context, delay time.Duration) error
	Jitter            func() float64
	NewID             func() (string, error)
	Logger            *slog.Logger
	// Tokenizer counts o200k_base input tokens. Nil measures every call with l0.EstimateTokens.
	Tokenizer l0.Tokenizer
	// Usage reads the journaled paid ledger. A capped paid call without it is refused audit_unavailable.
	Usage UsageReader
}

// AdmittedRound binds one planning tool round to an admitted attempt and its pending journal rows.
type AdmittedRound struct {
	AttemptID      string
	TraceID        string
	Mode           attempt.WorkerMode
	Task           string
	Classification leaf.DataClassification
	CallSite       *attempt.CallSite
	PendingInputs  []l1.JournalInput
	Request        l0.ProviderRoundRequest
}

// ProviderBroker authorizes, journals, and executes bounded provider completions and tool rounds.
type ProviderBroker interface {
	Complete(ctx context.Context, call AdmittedCompletion) (attempt.ProviderCompletion, error)
	CompleteRound(ctx context.Context, call AdmittedRound) (l0.ProviderRoundResponse, error)
}

type egressAuditPayload struct {
	AttemptID        string                  `json:"attempt_id"`
	ConfigGeneration string                  `json:"config_generation"`
	DestinationID    string                  `json:"destination_id,omitempty"`
	Origin           string                  `json:"origin,omitempty"`
	Purpose          leaf.EgressPurpose      `json:"purpose,omitempty"`
	Classification   leaf.DataClassification `json:"classification,omitempty"`
	PayloadBytes     *int                    `json:"payload_bytes,omitempty"`
	PayloadDigest    string                  `json:"payload_digest,omitempty"`
	ProviderID       string                  `json:"provider_id,omitempty"`
	Model            string                  `json:"model,omitempty"`
	CredentialRef    string                  `json:"credential_ref,omitempty"`
	Ordinal          int                     `json:"ordinal,omitempty"`
	CallID           string                  `json:"call_id,omitempty"`
	Billing          string                  `json:"billing,omitempty"`
	Profile          string                  `json:"profile,omitempty"`
	EstimateNUSD     *int64                  `json:"estimate_nusd,omitempty"`
	BudgetDay        string                  `json:"budget_day,omitempty"`
	Reason           leaf.ProviderReason     `json:"reason,omitempty"`
	Outcome          string                  `json:"outcome"`
}

type providerBroker struct {
	cfg       ProviderConfig
	prices    map[string]l0.ModelPricing
	admission *providerAdmission
}

// NewProviderBroker binds an immutable configuration snapshot to a journaled provider sender.
func NewProviderBroker(cfg ProviderConfig) (ProviderBroker, error) {
	if cfg.ConfigGeneration == "" || cfg.Sender == nil || cfg.Journal == nil ||
		cfg.Clock == nil || cfg.NewID == nil {
		return nil, ErrInvalidProviderConfig
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Wait == nil {
		cfg.Wait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	}
	if cfg.Jitter == nil {
		cfg.Jitter = func() float64 { return 0 }
	}
	cfg.Config = cloneProviderConfigSnapshot(cfg.Config)
	return &providerBroker{cfg: cfg, prices: l0.PricingOverlay(), admission: newProviderAdmission(cfg)}, nil
}

func cloneProviderConfigSnapshot(cfg schemas.Config) schemas.Config {
	cfg.System.AllowNet = slices.Clone(cfg.System.AllowNet)
	cfg.AIRetry.Providers = maps.Clone(cfg.AIRetry.Providers)
	cfg.AITimeout.Providers = maps.Clone(cfg.AITimeout.Providers)
	dests := make([]schemas.EgressDestination, len(cfg.Security.Egress.Destinations))
	for i, dest := range cfg.Security.Egress.Destinations {
		dest.Purposes = slices.Clone(dest.Purposes)
		if dest.MaxCostPerDay != nil {
			maxCost := *dest.MaxCostPerDay
			dest.MaxCostPerDay = &maxCost
		}
		dests[i] = dest
	}
	cfg.Security.Egress.Destinations = dests
	if cfg.AI != nil {
		aiCopy := *cfg.AI
		if aiCopy.Compatible != nil {
			compatCopy := *aiCopy.Compatible
			aiCopy.Compatible = &compatCopy
		}
		cfg.AI = &aiCopy
	}
	return cfg
}

type ordinalOnePlan struct {
	permit broker.EgressPermit
	route  l0.CompatibleRoute
	denied egressAuditPayload
	reason leaf.ProviderReason
}

type providerDispatch struct {
	route       l0.CompatibleRoute
	startedAt   time.Time
	reservation *providerReservation
}

// CompleteRound authorizes and executes one admitted remote planning tool round.
func (b *providerBroker) CompleteRound(
	ctx context.Context, call AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, attempt.MaxAttemptTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderCancelled)
	}
	if call.AttemptID == "" || call.TraceID == "" {
		return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	completion := roundCompletion(call)
	plan, allowed := b.authorizeRoundOrdinal(call, initialPermitOrdinal)
	if !allowed {
		return l0.ProviderRoundResponse{}, b.recordDenial(ctx, completion, plan.denied, plan.reason)
	}
	if ctx.Err() != nil {
		return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderCancelled)
	}
	return b.dispatchAdmittedRound(ctx, call, completion, plan)
}

func roundCompletion(call AdmittedRound) AdmittedCompletion {
	task := call.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	classification := call.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	return AdmittedCompletion{
		AttemptID: call.AttemptID, TraceID: call.TraceID, Mode: call.Mode,
		Prompt: call.Request.Prompt, CallSite: call.CallSite, Task: task, Classification: classification,
	}
}

func (b *providerBroker) activeConfigGeneration() string {
	if b.cfg.CurrentGeneration != nil {
		if generation := b.cfg.CurrentGeneration(); generation != "" {
			return generation
		}
	}
	return b.cfg.ConfigGeneration
}

func (b *providerBroker) authorizeRoundOrdinal(call AdmittedRound, ordinal int) (ordinalOnePlan, bool) {
	denied := egressAuditPayload{
		AttemptID: call.AttemptID, ConfigGeneration: b.activeConfigGeneration(),
		Purpose: leaf.EgressPurposeGeneration,
	}
	task := call.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	classification := call.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	if call.Mode != attempt.WorkerModeSandboxed || !validAdmittedPrompt(task, call.Request.Prompt) ||
		(classification != leaf.DataClassificationInternal && classification != leaf.DataClassificationRestricted) {
		return ordinalOnePlan{denied: denied, reason: leaf.ProviderScopeDenied}, false
	}
	denied.Classification = classification
	resolved, err := l0.ResolveCompatibleRoute(b.cfg.Config.AI)
	if err != nil {
		return ordinalOnePlan{denied: denied, reason: mapRouteError(err)}, false
	}
	denied.Origin = resolved.Origin
	denied.ProviderID = resolved.ProviderID
	denied.Model = resolved.Model
	denied.CredentialRef = resolved.KeyEnv
	resolved, overridesOK := applyRoundOverrides(resolved, call.Request)
	if !overridesOK {
		return ordinalOnePlan{denied: denied, reason: leaf.ProviderScopeDenied}, false
	}
	chatReq, err := l0.BuildCompatibleChatToolRequest(resolved, call.Request)
	if err != nil {
		return ordinalOnePlan{denied: denied, reason: mapRoundBuildError(err)}, false
	}
	size := len(chatReq.Body)
	denied.PayloadBytes = &size
	denied.PayloadDigest = string(chatReq.SHA256)
	denied.Ordinal = ordinal
	var allowNet []string
	if b.cfg.Config.System.HasAllowNet {
		allowNet = b.cfg.Config.System.AllowNet
	}
	permit, decision := broker.AuthorizeEgress(
		b.cfg.Config.Security.Egress,
		allowNet,
		broker.EgressRequest{
			AttemptID:        call.AttemptID,
			TraceID:          call.TraceID,
			ConfigGeneration: b.activeConfigGeneration(),
			Route:            resolved,
			Purpose:          leaf.EgressPurposeGeneration,
			Classification:   classification,
			Ordinal:          ordinal,
			Body:             chatReq.Body,
			BodySHA256:       chatReq.SHA256,
		},
	)
	denied.DestinationID = decision.DestinationID
	if !decision.Allowed || !permit.Valid() {
		reason := decision.Reason
		if !reason.Valid() {
			reason = leaf.ProviderScopeDenied
		}
		return ordinalOnePlan{denied: denied, reason: reason}, false
	}
	return ordinalOnePlan{permit: permit, route: resolved}, true
}

func applyRoundOverrides(
	route l0.CompatibleRoute, request l0.ProviderRoundRequest,
) (l0.CompatibleRoute, bool) {
	if request.MaxTokens != nil {
		maxTokens := *request.MaxTokens
		if maxTokens < minExecutionMaxTokens || maxTokens > maxExecutionMaxTokens ||
			(route.MaxCompletionTokens > 0 && maxTokens > route.MaxCompletionTokens) {
			return route, false
		}
		route.MaxCompletionTokens = maxTokens
	}
	if request.Temperature != nil {
		temperature := *request.Temperature
		if math.IsNaN(temperature) || math.IsInf(temperature, 0) ||
			temperature < 0 || temperature > maxExecutionTemperature ||
			(route.Temperature.IsSet() && temperature > route.Temperature.Value) {
			return route, false
		}
		route.Temperature = schemas.Set(temperature)
	}
	return route, true
}

func mapRoundBuildError(err error) leaf.ProviderReason {
	switch {
	case errors.Is(err, l0.ErrCompatibleProfileUnsupported):
		return leaf.ProviderProfileUnsupported
	case errors.Is(err, l0.ErrCompatiblePromptInvalid), errors.Is(err, l0.ErrCompatibleRequestInvalid):
		return leaf.ProviderScopeDenied
	default:
		return mapBuildError(err)
	}
}

func (b *providerBroker) dispatchAdmittedRound(
	ctx context.Context, call AdmittedRound, completion AdmittedCompletion, plan ordinalOnePlan,
) (l0.ProviderRoundResponse, error) {
	target := admissionTarget{
		provider: plan.route.ProviderID, model: plan.route.Model, profile: plan.route.Profile,
		destinationID: plan.permit.DestinationID(),
	}
	if err := b.checkCallLimit(ctx, completion, target); err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	measure := b.measureRemoteInput(plan.route.Model, call.Request.Prompt, plan.permit.Body())
	b.logInputMeasure(ctx, completion, plan.route.ProviderID, plan.route.Model, measure)
	reservation, err := b.admit(ctx, completion, target, measure.Tokens, plan.route.MaxCompletionTokens)
	if err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	defer reservation.release()
	run := providerDispatch{route: plan.route, startedAt: b.cfg.Clock().UTC(), reservation: reservation}
	if err := b.commitInitialRoundPermit(ctx, call, completion, plan.permit, run); err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	return b.executeRoundWithRetries(ctx, call, completion, plan.permit, run)
}

func (b *providerBroker) commitInitialRoundPermit(
	ctx context.Context, call AdmittedRound, completion AdmittedCompletion,
	permit broker.EgressPermit, run providerDispatch,
) error {
	permitInput, err := b.buildPermitInput(completion, permit, run)
	if err != nil {
		return b.auditUnavailable(completion, EventEgressAllowed)
	}
	startedPayload := l0.BuildCompatibleCallStarted(run.route, call.Request.Prompt, call.TraceID)
	startedInput, err := b.newJournalInput(call.TraceID, run.route.ProviderID, l0.CompatibleCallStarted, startedPayload)
	if err != nil {
		return b.auditUnavailable(completion, l0.CompatibleCallStarted)
	}
	inputs := make([]l1.JournalInput, 0, len(call.PendingInputs)+roundStartExtraRows)
	inputs = append(inputs, slices.Clone(call.PendingInputs)...)
	inputs = append(inputs, permitInput, startedInput)
	ack, err := b.cfg.Journal.AppendInputs(ctx, inputs)
	if err != nil || !validJournalAck(ack, len(inputs)) {
		return b.auditUnavailable(completion, EventEgressAllowed)
	}
	return nil
}

func (b *providerBroker) executeRoundWithRetries(
	ctx context.Context, call AdmittedRound, completion AdmittedCompletion,
	permit broker.EgressPermit, run providerDispatch,
) (l0.ProviderRoundResponse, error) {
	settings := resolveProviderRetrySettings(b.cfg.Config)
	current := permit
	for ordinal := initialPermitOrdinal; ; ordinal++ {
		if ordinal > initialPermitOrdinal {
			nextPermit, err := b.prepareRoundRetryOrdinal(ctx, call, completion, current, run, ordinal)
			if err != nil {
				return l0.ProviderRoundResponse{}, err
			}
			current = nextPermit
		}
		if ctx.Err() != nil {
			return l0.ProviderRoundResponse{}, b.recordTerminalFailure(
				ctx, completion, current, run, leaf.ProviderCancelled,
			)
		}
		sendCtx, sendCancel := context.WithTimeout(ctx, settings.requestTimeout)
		httpRes, sendErr := b.cfg.Sender.SendRound(sendCtx, current)
		sendCancel()
		retryAfter, cause, retryable := retryableRoundSendFailure(httpRes, sendErr)
		if retryable && ordinal < settings.maxAttempts && ctx.Err() == nil {
			retry := retryStep{delay: settings.nextDelay(ordinal, b.cfg.Jitter(), retryAfter), cause: cause}
			if err := b.waitBeforeRetry(ctx, completion, current, run, retry); err != nil {
				return l0.ProviderRoundResponse{}, err
			}
			continue
		}
		return b.finishRoundSend(ctx, completion, current, run, httpRes, sendErr)
	}
}

func (b *providerBroker) prepareRoundRetryOrdinal(
	ctx context.Context, call AdmittedRound, completion AdmittedCompletion,
	current broker.EgressPermit, run providerDispatch, ordinal int,
) (broker.EgressPermit, error) {
	if ctx.Err() != nil {
		return broker.EgressPermit{}, b.recordTerminalFailure(
			ctx, completion, current, run, leaf.ProviderCancelled,
		)
	}
	nextPlan, ok := b.authorizeRoundOrdinal(call, ordinal)
	if !ok {
		return broker.EgressPermit{}, b.recordTerminalFailure(
			ctx, completion, current, run, nextPlan.reason,
		)
	}
	if err := b.commitLaterPermit(ctx, completion, nextPlan.permit, run); err != nil {
		return broker.EgressPermit{}, err
	}
	return nextPlan.permit, nil
}

func (b *providerBroker) finishRoundSend(
	ctx context.Context, completion AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
	httpRes ProviderRoundHTTPResult, sendErr error,
) (l0.ProviderRoundResponse, error) {
	if sendErr != nil {
		reason := classifySendError(ctx, sendErr)
		_, err := b.recordDispatchFailure(ctx, completion, permit, run, reason)
		return l0.ProviderRoundResponse{}, err
	}
	if statusReason, failed := classifyHTTPStatus(httpRes.StatusCode); failed {
		_, err := b.recordDispatchFailure(ctx, completion, permit, run, statusReason)
		return l0.ProviderRoundResponse{}, err
	}
	compat := l0.CompatibleChatResult{
		Model: httpRes.Result.Model, FinishReason: httpRes.Result.FinishReason, Usage: httpRes.Result.Usage,
	}
	_, err := b.recordTerminalSuccess(
		ctx, completion, permit, run, compat, attempt.ProviderCompletion{},
	)
	if err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	return providerRoundResponse(httpRes.Result), nil
}

func providerRoundResponse(result l0.CompatibleChatToolRoundResult) l0.ProviderRoundResponse {
	content := ""
	if result.Content != nil {
		content = *result.Content
	}
	var reasoning *string
	if result.ReasoningContent != nil {
		value := *result.ReasoningContent
		reasoning = &value
	}
	return l0.ProviderRoundResponse{
		Model: result.Model, Content: content, FinishReason: result.FinishReason,
		ReasoningContent: reasoning, ReasoningDetails: slices.Clone(result.ReasoningDetails),
		RawToolCalls: slices.Clone(result.RawToolCalls), ToolCalls: slices.Clone(result.ToolCalls),
		PromptTokens: int(result.Usage.PromptTokens), CompletionTokens: int(result.Usage.CompletionTokens),
	}
}

func (b *providerBroker) Complete(
	ctx context.Context, call AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	ctx, cancel := context.WithTimeout(ctx, attempt.MaxAttemptTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderCancelled)
	}
	if call.AttemptID == "" || call.TraceID == "" {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	plan, allowed := b.authorizeOrdinalOne(call)
	if !allowed {
		return attempt.ProviderCompletion{}, b.recordDenial(ctx, call, plan.denied, plan.reason)
	}
	if ctx.Err() != nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderCancelled)
	}
	return b.dispatchAdmittedCall(ctx, call, plan)
}

func (b *providerBroker) dispatchAdmittedCall(
	ctx context.Context, call AdmittedCompletion, plan ordinalOnePlan,
) (attempt.ProviderCompletion, error) {
	target := admissionTarget{
		provider: plan.route.ProviderID, model: plan.route.Model, profile: plan.route.Profile,
		destinationID: plan.permit.DestinationID(),
	}
	if err := b.checkCallLimit(ctx, call, target); err != nil {
		return attempt.ProviderCompletion{}, err
	}
	measure := b.measureRemoteInput(plan.route.Model, call.Prompt, plan.permit.Body())
	b.logInputMeasure(ctx, call, plan.route.ProviderID, plan.route.Model, measure)
	reservation, err := b.admit(ctx, call, target, measure.Tokens, plan.route.MaxCompletionTokens)
	if err != nil {
		return attempt.ProviderCompletion{}, err
	}
	defer reservation.release()
	run := providerDispatch{route: plan.route, startedAt: b.cfg.Clock().UTC(), reservation: reservation}
	if err := b.commitInitialPermit(ctx, call, plan.permit, run); err != nil {
		return attempt.ProviderCompletion{}, err
	}
	return b.executeWithRetries(ctx, call, plan.permit, run)
}

func (b *providerBroker) executeWithRetries(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
) (attempt.ProviderCompletion, error) {
	settings := resolveProviderRetrySettings(b.cfg.Config)
	current := permit
	for ordinal := initialPermitOrdinal; ; ordinal++ {
		if ordinal > initialPermitOrdinal {
			nextPermit, err := b.prepareRetryOrdinal(ctx, call, current, run, ordinal)
			if err != nil {
				return attempt.ProviderCompletion{}, err
			}
			current = nextPermit
		}
		if ctx.Err() != nil {
			return attempt.ProviderCompletion{}, b.recordTerminalFailure(
				ctx, call, current, run, leaf.ProviderCancelled,
			)
		}
		sendCtx, sendCancel := context.WithTimeout(ctx, settings.requestTimeout)
		httpRes, sendErr := b.cfg.Sender.Send(sendCtx, current)
		sendCancel()

		retryAfter, cause, retryable := retryableSendFailure(httpRes, sendErr)
		if retryable && ordinal < settings.maxAttempts && ctx.Err() == nil {
			retry := retryStep{delay: settings.nextDelay(ordinal, b.cfg.Jitter(), retryAfter), cause: cause}
			if err := b.waitBeforeRetry(ctx, call, current, run, retry); err != nil {
				return attempt.ProviderCompletion{}, err
			}
			continue
		}
		return b.finishSend(ctx, call, current, run, httpRes, sendErr)
	}
}

func (b *providerBroker) authorizeOrdinalOne(call AdmittedCompletion) (ordinalOnePlan, bool) {
	return b.authorizeOrdinal(call, initialPermitOrdinal)
}

func (b *providerBroker) authorizeOrdinal(call AdmittedCompletion, ordinal int) (ordinalOnePlan, bool) {
	denied := egressAuditPayload{
		AttemptID:        call.AttemptID,
		ConfigGeneration: b.activeConfigGeneration(),
		Purpose:          leaf.EgressPurposeGeneration,
	}
	task := call.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	classification := call.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	if call.Mode != attempt.WorkerModeSandboxed || !validAdmittedPrompt(task, call.Prompt) ||
		(classification != leaf.DataClassificationInternal && classification != leaf.DataClassificationRestricted) {
		return ordinalOnePlan{denied: denied, reason: leaf.ProviderScopeDenied}, false
	}
	denied.Classification = classification

	resolved, err := l0.ResolveCompatibleRoute(b.cfg.Config.AI)
	if err != nil {
		return ordinalOnePlan{denied: denied, reason: mapRouteError(err)}, false
	}
	if call.MaxTokens != nil {
		resolved.MaxCompletionTokens = *call.MaxTokens
	}
	if call.Temperature != nil {
		resolved.Temperature = schemas.Set(*call.Temperature)
	}
	denied.Origin = resolved.Origin
	denied.ProviderID = resolved.ProviderID
	denied.Model = resolved.Model
	denied.CredentialRef = resolved.KeyEnv

	chatReq, err := buildAdmittedRequest(task, resolved, call.Prompt)
	if err != nil {
		return ordinalOnePlan{denied: denied, reason: mapBuildError(err)}, false
	}
	size := len(chatReq.Body)
	denied.PayloadBytes = &size
	denied.PayloadDigest = string(chatReq.SHA256)
	denied.Ordinal = ordinal

	var allowNet []string
	if b.cfg.Config.System.HasAllowNet {
		allowNet = b.cfg.Config.System.AllowNet
	}
	permit, decision := broker.AuthorizeEgress(
		b.cfg.Config.Security.Egress,
		allowNet,
		broker.EgressRequest{
			AttemptID:        call.AttemptID,
			TraceID:          call.TraceID,
			ConfigGeneration: b.activeConfigGeneration(),
			Route:            resolved,
			Purpose:          leaf.EgressPurposeGeneration,
			Classification:   classification,
			Ordinal:          ordinal,
			Body:             chatReq.Body,
			BodySHA256:       chatReq.SHA256,
		},
	)
	denied.DestinationID = decision.DestinationID
	if !decision.Allowed || !permit.Valid() {
		reason := decision.Reason
		if !reason.Valid() {
			reason = leaf.ProviderScopeDenied
		}
		return ordinalOnePlan{denied: denied, reason: reason}, false
	}
	return ordinalOnePlan{permit: permit, route: resolved}, true
}

func (b *providerBroker) recordDenial(
	ctx context.Context, call AdmittedCompletion, payload egressAuditPayload, reason leaf.ProviderReason,
) error {
	payload.Reason = reason
	payload.Outcome = egressOutcomeDenied
	input, err := b.newJournalInput(call.TraceID, call.AttemptID, EventEgressDenied, payload)
	if err != nil {
		return b.auditUnavailable(call, EventEgressDenied)
	}
	auditCtx, cancel := b.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(auditCtx, []l1.JournalInput{input})
	if err != nil || !validJournalAck(ack, singleRowAckCount) {
		return b.auditUnavailable(call, EventEgressDenied)
	}
	b.cfg.Logger.Warn(
		recordProviderCall,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldProviderOutcome, egressOutcomeDenied,
		fieldReason, string(reason),
	)
	return providerReasonErr(reason)
}

func (b *providerBroker) commitInitialPermit(
	ctx context.Context, call AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
) error {
	route := run.route
	permitInput, err := b.buildPermitInput(call, permit, run)
	if err != nil {
		return b.auditUnavailable(call, EventEgressAllowed)
	}
	startedPayload := l0.BuildCompatibleCallStarted(route, call.Prompt, call.TraceID)
	startedInput, err := b.newJournalInput(call.TraceID, route.ProviderID, l0.CompatibleCallStarted, startedPayload)
	if err != nil {
		return b.auditUnavailable(call, l0.CompatibleCallStarted)
	}
	ack, err := b.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{permitInput, startedInput})
	if err != nil || !validJournalAck(ack, doubleRowAckCount) {
		return b.auditUnavailable(call, EventEgressAllowed)
	}
	return nil
}

func (b *providerBroker) buildPermitInput(
	call AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
) (l1.JournalInput, error) {
	size := permit.BodyLen()
	route := run.route
	payload := egressAuditPayload{
		AttemptID:        call.AttemptID,
		ConfigGeneration: permit.ConfigGeneration(),
		DestinationID:    permit.DestinationID(),
		Origin:           permit.Origin(),
		Purpose:          permit.Purpose(),
		Classification:   permit.Classification(),
		PayloadBytes:     &size,
		PayloadDigest:    string(permit.BodySHA256()),
		ProviderID:       route.ProviderID,
		Model:            route.Model,
		CredentialRef:    permit.CredentialRef(),
		Ordinal:          permit.Ordinal(),
		Outcome:          egressOutcomeAllowed,
	}
	reservationFields(&payload, run.reservation, string(route.Profile))
	return b.newJournalInput(call.TraceID, call.AttemptID, EventEgressAllowed, payload)
}

func (b *providerBroker) finishSend(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
	httpRes ProviderHTTPResult,
	sendErr error,
) (attempt.ProviderCompletion, error) {
	if sendErr != nil {
		reason := classifySendError(ctx, sendErr)
		return b.recordDispatchFailure(ctx, call, permit, run, reason)
	}
	if statusReason, failed := classifyHTTPStatus(httpRes.StatusCode); failed {
		return b.recordDispatchFailure(ctx, call, permit, run, statusReason)
	}
	completion := attempt.ProviderCompletion{
		Model:        httpRes.Result.Model,
		Content:      httpRes.Result.Content,
		FinishReason: httpRes.Result.FinishReason,
	}
	if _, err := encodeTaskReply(call.Task, completion); err != nil {
		return b.recordDispatchFailure(ctx, call, permit, run, leaf.ProviderResponseInvalid)
	}
	return b.recordTerminalSuccess(ctx, call, permit, run, httpRes.Result, completion)
}

func (b *providerBroker) recordDispatchFailure(
	ctx context.Context, call AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
	reason leaf.ProviderReason,
) (attempt.ProviderCompletion, error) {
	err := b.recordTerminalFailure(ctx, call, permit, run, reason)
	if slices.Contains([]leaf.ProviderReason{
		leaf.ProviderOutcomeUnknown, leaf.ProviderResponseInvalid, leaf.ProviderResponseTooLarge,
	}, reason) {
		run.reservation.settle()
	}
	return attempt.ProviderCompletion{}, err
}

func (b *providerBroker) recordTerminalSuccess(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
	result l0.CompatibleChatResult,
	completion attempt.ProviderCompletion,
) (attempt.ProviderCompletion, error) {
	route := run.route
	elapsed := b.cfg.Clock().UTC().Sub(run.startedAt)
	costPtr, costField := b.priceCompatibleResult(route.Profile, result)
	defer run.reservation.settle()
	completedPayload := l0.BuildCompatibleCallCompleted(route, result, call.TraceID, elapsed, costPtr)
	completedInput, err := b.newJournalInput(
		call.TraceID, route.ProviderID, l0.CompatibleCallCompleted, completedPayload,
	)
	if err != nil {
		return attempt.ProviderCompletion{}, b.auditUnavailable(call, l0.CompatibleCallCompleted)
	}
	completedInput.PromptTokens = result.Usage.PromptTokens
	completedInput.CompletionTokens = result.Usage.CompletionTokens
	completedInput.CostUSD = costField
	completedInput.CacheReadTokens = result.Usage.CacheReadTokens
	completedInput.CacheCreationTokens = result.Usage.CacheCreationTokens

	usagePayload := l0.BuildCompatibleUsage(route, result, costPtr)
	usageInput, err := b.newJournalInput(call.TraceID, route.ProviderID, l0.CompatibleUsageRecorded, usagePayload)
	if err != nil {
		return attempt.ProviderCompletion{}, b.auditUnavailable(call, l0.CompatibleUsageRecorded)
	}

	outcome, costNUSD := successSettlement(costPtr)
	inputs, err := b.withSettlement(call, run, []l1.JournalInput{completedInput, usageInput}, outcome, costNUSD)
	if err != nil {
		return attempt.ProviderCompletion{}, b.auditUnavailable(call, EventProviderCallSettled)
	}
	auditCtx, cancel := b.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(auditCtx, inputs)
	if err != nil || !validJournalAck(ack, len(inputs)) {
		return attempt.ProviderCompletion{}, b.auditUnavailable(call, l0.CompatibleCallCompleted)
	}
	if ctx.Err() != nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderCancelled)
	}
	b.cfg.Logger.Info(
		recordProviderCall,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldProviderOrdinal, permit.Ordinal(),
		fieldProviderDest, permit.DestinationID(),
		fieldProviderOutcome, providerOutcomeCompleted,
	)
	if costPtr == nil && run.reservation.capped {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderPricingUnavailable)
	}
	return completion, nil
}

func (b *providerBroker) priceCompatibleResult(
	profile schemas.CompatibleChatProfile, result l0.CompatibleChatResult,
) (*float64, schemas.Field[float64]) {
	price, ok := b.prices[string(profile)+":"+result.Model]
	if !ok {
		return nil, schemas.Null[float64]()
	}
	cost, priced := l0.PriceCompatibleUsage(profile, result.Model, result.Usage, &price)
	if !priced {
		return nil, schemas.Null[float64]()
	}
	return &cost, schemas.Set(cost)
}

func (b *providerBroker) recordTerminalFailure(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
	reason leaf.ProviderReason,
) error {
	if !reason.Valid() {
		reason = leaf.ProviderErrorReason
	}
	route := run.route
	elapsed := b.cfg.Clock().UTC().Sub(run.startedAt)
	failedPayload := l0.BuildCompatibleCallFailed(route, reason, call.TraceID, elapsed)
	failedInput, err := b.newJournalInput(call.TraceID, route.ProviderID, l0.CompatibleCallFailed, failedPayload)
	if err != nil {
		return b.auditUnavailable(call, l0.CompatibleCallFailed)
	}
	outcome, costNUSD := failureSettlement(reason)
	inputs, err := b.withSettlement(call, run, []l1.JournalInput{failedInput}, outcome, costNUSD)
	if err != nil {
		return b.auditUnavailable(call, EventProviderCallSettled)
	}
	auditCtx, cancel := b.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(auditCtx, inputs)
	if err != nil || !validJournalAck(ack, len(inputs)) {
		return b.auditUnavailable(call, l0.CompatibleCallFailed)
	}
	b.cfg.Logger.Warn(
		recordProviderCall,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldProviderOrdinal, permit.Ordinal(),
		fieldProviderDest, permit.DestinationID(),
		fieldProviderOutcome, providerOutcomeFailed,
		fieldReason, string(reason),
	)
	return providerReasonErr(reason)
}

func (b *providerBroker) terminalAuditContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), ProviderTerminalAuditBudget)
}

func (b *providerBroker) newJournalInput(traceID, target, action string, body any) (l1.JournalInput, error) {
	rowID, err := b.cfg.NewID()
	if err != nil {
		return l1.JournalInput{}, err
	}
	encoded, err := l1.MarshalJournalPayload(body)
	if err != nil {
		return l1.JournalInput{}, err
	}
	var targetPtr *string
	if target != "" {
		targetCopy := target
		targetPtr = &targetCopy
	}
	return l1.JournalInput{
		ID:         rowID,
		TraceID:    traceID,
		Actor:      daemonActor,
		ActionType: action,
		Target:     targetPtr,
		Payload:    encoded,
		Timestamp:  b.cfg.Clock().UTC(),
	}, nil
}

func (b *providerBroker) auditUnavailable(call AdmittedCompletion, action string) error {
	b.cfg.Logger.Error(
		recordProviderAuditDegraded,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldAction, action,
		fieldReason, string(leaf.ProviderAuditUnavailable),
	)
	return providerReasonErr(leaf.ProviderAuditUnavailable)
}

func validJournalAck(ack l1.JournalAck, wantRows int) bool {
	if wantRows < 1 || ack.Rows != wantRows || ack.FirstSequence < 1 {
		return false
	}
	if ack.LastSequence != ack.FirstSequence+int64(wantRows)-1 {
		return false
	}
	digest, err := leaf.ParseDigest(ack.HeadHash)
	return err == nil && digest != "" && string(digest) != zeroAckDigest
}

func classifySendError(ctx context.Context, err error) leaf.ProviderReason {
	if sendErr, ok := errors.AsType[*ProviderSendError](err); ok {
		if sendErr.WriteMayHaveBegun || sendErr.Stage == ProviderSendStagePostWrite {
			switch sendErr.Reason {
			case leaf.ProviderRedirectRefused, leaf.ProviderResponseTooLarge, leaf.ProviderResponseInvalid:
				return sendErr.Reason
			default:
				return leaf.ProviderOutcomeUnknown
			}
		}
		if ctx.Err() != nil {
			return leaf.ProviderCancelled
		}
		if sendErr.Reason == leaf.ProviderCancelled {
			return leaf.ProviderErrorReason
		}
		if sendErr.Reason.Valid() {
			return sendErr.Reason
		}
		return leaf.ProviderErrorReason
	}
	if ctx.Err() != nil {
		return leaf.ProviderOutcomeUnknown
	}
	return leaf.ProviderErrorReason
}

func classifyHTTPStatus(code int) (leaf.ProviderReason, bool) {
	switch {
	case code >= httpStatusOKMin && code < httpStatusRedirectMin:
		return "", false
	case code >= httpStatusRedirectMin && code < httpStatusClientErrorMin:
		return leaf.ProviderRedirectRefused, true
	case code >= httpStatusServerErrorMin:
		return leaf.ProviderOutcomeUnknown, true
	default:
		return leaf.ProviderErrorReason, true
	}
}

func mapRouteError(err error) leaf.ProviderReason {
	if errors.Is(err, l0.ErrCompatibleProfileUnsupported) {
		return leaf.ProviderProfileUnsupported
	}
	return leaf.ProviderProfileMismatch
}

func mapBuildError(err error) leaf.ProviderReason {
	switch {
	case errors.Is(err, l0.ErrCompatibleProfileUnsupported):
		return leaf.ProviderProfileUnsupported
	case errors.Is(err, l0.ErrCompatiblePromptInvalid):
		return leaf.ProviderScopeDenied
	default:
		return leaf.ProviderProfileMismatch
	}
}

func providerReasonErr(reason leaf.ProviderReason) error {
	if err, ok := attempt.NewProviderError(reason); ok {
		return err
	}
	fallback, _ := attempt.NewProviderError(leaf.ProviderErrorReason)
	return fallback
}

func validAdmittedPrompt(task, prompt string) bool {
	switch task {
	case AttemptTaskPlan, AttemptTaskQualityAssessment, AttemptTaskEnrichment, AttemptTaskRequestAnalysis,
		AttemptTaskExecuteStep:
		return leaf.ValidPlanningPrompt(prompt)
	default:
		return leaf.ValidCompletionPrompt(prompt)
	}
}

func buildAdmittedRequest(task string, route l0.CompatibleRoute, prompt string) (l0.CompatibleChatRequest, error) {
	switch task {
	case AttemptTaskPlan, AttemptTaskQualityAssessment, AttemptTaskEnrichment, AttemptTaskRequestAnalysis,
		AttemptTaskExecuteStep:
		return l0.BuildCompatiblePlanningRequest(route, prompt)
	default:
		return l0.BuildCompatibleChatRequest(route, prompt)
	}
}
