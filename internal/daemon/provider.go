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
	Usage func(ctx context.Context, day string, from, to time.Time) (l0.DailyUsage, error)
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

type providerRequestBuilder func(route *l0.CompatibleRoute) (l0.CompatibleChatRequest, leaf.ProviderReason, bool)

type providerSendOutcome[T any] struct {
	statusCode int
	retryAfter time.Duration
	sendErr    error
	finish     func(ctx context.Context, permit broker.EgressPermit, run providerDispatch) (T, error)
}

type admittedCallOps[T any] struct {
	build   providerRequestBuilder
	pending []l1.JournalInput
	send    func(ctx context.Context, permit broker.EgressPermit) providerSendOutcome[T]
}

// CompleteRound authorizes and executes one admitted remote planning tool round.
func (b *providerBroker) CompleteRound(
	ctx context.Context, call AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	completion := roundCompletion(call)
	return runAdmittedCall(ctx, b, completion, admittedCallOps[l0.ProviderRoundResponse]{
		build:   roundRequestBuilder(call.Request),
		pending: call.PendingInputs,
		send: func(sendCtx context.Context, permit broker.EgressPermit) providerSendOutcome[l0.ProviderRoundResponse] {
			httpRes, sendErr := b.cfg.Sender.SendRound(sendCtx, permit)
			return providerSendOutcome[l0.ProviderRoundResponse]{
				statusCode: httpRes.StatusCode,
				retryAfter: httpRes.RetryAfter,
				sendErr:    sendErr,
				finish: func(
					fCtx context.Context, p broker.EgressPermit, run providerDispatch,
				) (l0.ProviderRoundResponse, error) {
					return b.finishRoundSend(fCtx, completion, p, run, httpRes, sendErr)
				},
			}
		},
	})
}

func (b *providerBroker) Complete(
	ctx context.Context, call AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	task := call.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	return runAdmittedCall(ctx, b, call, admittedCallOps[attempt.ProviderCompletion]{
		build: func(route *l0.CompatibleRoute) (l0.CompatibleChatRequest, leaf.ProviderReason, bool) {
			if call.MaxTokens != nil {
				route.MaxCompletionTokens = *call.MaxTokens
			}
			if call.Temperature != nil {
				route.Temperature = schemas.Set(*call.Temperature)
			}
			req, err := buildAdmittedRequest(task, *route, call.Prompt)
			if err != nil {
				return l0.CompatibleChatRequest{}, mapBuildError(err), false
			}
			return req, "", true
		},
		send: func(
			sendCtx context.Context, permit broker.EgressPermit,
		) providerSendOutcome[attempt.ProviderCompletion] {
			httpRes, sendErr := b.cfg.Sender.Send(sendCtx, permit)
			return providerSendOutcome[attempt.ProviderCompletion]{
				statusCode: httpRes.StatusCode,
				retryAfter: httpRes.RetryAfter,
				sendErr:    sendErr,
				finish: func(
					fCtx context.Context, p broker.EgressPermit, run providerDispatch,
				) (attempt.ProviderCompletion, error) {
					return b.finishSend(fCtx, call, p, run, httpRes, sendErr)
				},
			}
		},
	})
}

func runAdmittedCall[T any](
	ctx context.Context, b *providerBroker, call AdmittedCompletion, ops admittedCallOps[T],
) (T, error) {
	var zero T
	ctx, cancel := context.WithTimeout(ctx, attempt.MaxAttemptTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return zero, providerReasonErr(leaf.ProviderCancelled)
	}
	if call.AttemptID == "" || call.TraceID == "" {
		return zero, providerReasonErr(leaf.ProviderScopeDenied)
	}
	plan, allowed := b.authorizeCallOrdinal(call, initialPermitOrdinal, ops.build)
	if !allowed {
		return zero, b.recordDenial(ctx, call, plan.denied, plan.reason)
	}
	if ctx.Err() != nil {
		return zero, providerReasonErr(leaf.ProviderCancelled)
	}
	return dispatchAdmittedCall(ctx, b, call, plan, ops)
}

func dispatchAdmittedCall[T any](
	ctx context.Context, b *providerBroker, call AdmittedCompletion, plan ordinalOnePlan, ops admittedCallOps[T],
) (T, error) {
	var zero T
	target := admissionTarget{
		provider: plan.route.ProviderID, model: plan.route.Model, profile: plan.route.Profile,
		destinationID: plan.permit.DestinationID(),
	}
	if err := b.checkCallLimit(ctx, call, target); err != nil {
		return zero, err
	}
	measure := b.measureRemoteInput(plan.route.Model, call.Prompt, plan.permit.Body())
	b.logInputMeasure(ctx, call, plan.route.ProviderID, plan.route.Model, measure)
	reservation, err := b.admit(ctx, call, target, measure.Tokens, plan.route.MaxCompletionTokens)
	if err != nil {
		return zero, err
	}
	defer reservation.release()
	run := providerDispatch{route: plan.route, startedAt: b.cfg.Clock().UTC(), reservation: reservation}
	if err := b.commitInitialPermitRows(ctx, call, call.Prompt, plan.permit, run, ops.pending); err != nil {
		return zero, err
	}
	return executeAdmittedWithRetries(ctx, b, call, plan.permit, run, ops)
}

func executeAdmittedWithRetries[T any](
	ctx context.Context, b *providerBroker, call AdmittedCompletion,
	permit broker.EgressPermit, run providerDispatch, ops admittedCallOps[T],
) (T, error) {
	var zero T
	settings := resolveProviderRetrySettings(b.cfg.Config)
	current := permit
	for ordinal := initialPermitOrdinal; ; ordinal++ {
		if ordinal > initialPermitOrdinal {
			nextPermit, err := b.prepareRetryOrdinal(ctx, call, current, run, ordinal, ops.build)
			if err != nil {
				return zero, err
			}
			current = nextPermit
		}
		if ctx.Err() != nil {
			return zero, b.recordTerminalFailure(ctx, call, current, run, leaf.ProviderCancelled)
		}
		sendCtx, sendCancel := context.WithTimeout(ctx, settings.requestTimeout)
		outcome := ops.send(sendCtx, current)
		sendCancel()
		retryAfter, cause, retryable := retryableFailure(outcome.statusCode, outcome.retryAfter, outcome.sendErr)
		if retryable && ordinal < settings.maxAttempts && ctx.Err() == nil {
			retry := retryStep{delay: settings.nextDelay(ordinal, b.cfg.Jitter(), retryAfter), cause: cause}
			if err := b.waitBeforeRetry(ctx, call, current, run, retry); err != nil {
				return zero, err
			}
			continue
		}
		return outcome.finish(ctx, current, run)
	}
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

// roundRequestBuilder builds the round body. It applies the worker limits to the route first.
func roundRequestBuilder(request l0.ProviderRoundRequest) providerRequestBuilder {
	return func(route *l0.CompatibleRoute) (l0.CompatibleChatRequest, leaf.ProviderReason, bool) {
		limited, ok := applyRoundOverrides(*route, request)
		if !ok {
			return l0.CompatibleChatRequest{}, leaf.ProviderScopeDenied, false
		}
		*route = limited
		req, err := l0.BuildCompatibleChatToolRequest(*route, request)
		if err != nil {
			return l0.CompatibleChatRequest{}, mapRoundBuildError(err), false
		}
		return req, "", true
	}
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

func (b *providerBroker) authorizeCallOrdinal(
	call AdmittedCompletion, ordinal int, build providerRequestBuilder,
) (ordinalOnePlan, bool) {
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
	chatReq, failReason, ok := build(&resolved)
	denied.Origin = resolved.Origin
	denied.ProviderID = resolved.ProviderID
	denied.Model = resolved.Model
	denied.CredentialRef = resolved.KeyEnv
	if !ok {
		return ordinalOnePlan{denied: denied, reason: failReason}, false
	}
	size := len(chatReq.Body)
	denied.PayloadBytes = &size
	denied.PayloadDigest = string(chatReq.SHA256)
	denied.Ordinal = ordinal
	return b.authorizeEgressPermit(
		call.AttemptID, call.TraceID, classification, ordinal, resolved, chatReq, denied,
	)
}

func (b *providerBroker) authorizeEgressPermit(
	attemptID, traceID string, classification leaf.DataClassification, ordinal int,
	resolved l0.CompatibleRoute, chatReq l0.CompatibleChatRequest, denied egressAuditPayload,
) (ordinalOnePlan, bool) {
	var allowNet []string
	if b.cfg.Config.System.HasAllowNet {
		allowNet = b.cfg.Config.System.AllowNet
	}
	permit, decision := broker.AuthorizeEgress(
		b.cfg.Config.Security.Egress,
		allowNet,
		broker.EgressRequest{
			AttemptID:        attemptID,
			TraceID:          traceID,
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

func (b *providerBroker) finishSend(
	ctx context.Context, call AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
	httpRes ProviderHTTPResult, sendErr error,
) (attempt.ProviderCompletion, error) {
	if sendErr != nil {
		return b.recordDispatchFailure(ctx, call, permit, run, classifySendError(ctx, sendErr))
	}
	if statusReason, failed := classifyHTTPStatus(httpRes.StatusCode); failed {
		return b.recordDispatchFailure(ctx, call, permit, run, statusReason)
	}
	completion := attempt.ProviderCompletion{
		Model:        httpRes.Result.Model,
		Content:      httpRes.Result.Content,
		FinishReason: httpRes.Result.FinishReason,
	}
	if !validTaskReply(call.Task, completion) {
		return b.recordDispatchFailure(ctx, call, permit, run, leaf.ProviderResponseInvalid)
	}
	return b.recordTerminalSuccess(ctx, call, permit, run, httpRes.Result, completion)
}

func (b *providerBroker) finishRoundSend(
	ctx context.Context, completion AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
	httpRes ProviderRoundHTTPResult, sendErr error,
) (l0.ProviderRoundResponse, error) {
	if sendErr != nil {
		_, err := b.recordDispatchFailure(ctx, completion, permit, run, classifySendError(ctx, sendErr))
		return l0.ProviderRoundResponse{}, err
	}
	if statusReason, failed := classifyHTTPStatus(httpRes.StatusCode); failed {
		_, err := b.recordDispatchFailure(ctx, completion, permit, run, statusReason)
		return l0.ProviderRoundResponse{}, err
	}
	compat := l0.CompatibleChatResult{
		Model: httpRes.Result.Model, FinishReason: httpRes.Result.FinishReason, Usage: httpRes.Result.Usage,
	}
	if _, err := b.recordTerminalSuccess(
		ctx, completion, permit, run, compat, attempt.ProviderCompletion{},
	); err != nil {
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
