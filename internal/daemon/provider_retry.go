package daemon

import (
	"context"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	recordProviderRetry       = "provider.retry"
	fieldProviderDelayMs      = "delay_ms"
	fieldProviderRetryCause   = "cause"
	retryCauseStatusPrefix    = "status_"
	httpStatusTooManyRequests = 429
	httpStatusUnauthorized    = 401
	httpStatusPaymentRequired = 402
	httpStatusForbidden       = 403
	httpStatusRequestTimeout  = 408
	minWholeMilliseconds      = 1.0
)

// retryStep is the delay before the next send and the fixed cause of the retry.
type retryStep struct {
	delay time.Duration
	cause string
}

type providerRetrySettings struct {
	maxAttempts    int
	policy         l0.RetryPolicyConfig
	retryAfterCap  time.Duration
	requestTimeout time.Duration
}

// retryDecision is the single mapped status, retry and failure taxonomy of one route attempt.
type retryDecision struct {
	Retryable  bool
	RetryAfter time.Duration
	Cause      string
	Failure    l0.OpenRouterFailure
}

func resolveProviderRetrySettings(cfg schemas.Config) providerRetrySettings {
	return resolveProviderRetrySettingsFor(cfg, leaf.ProviderOpenAIChat)
}

func resolveProviderRetrySettingsFor(
	cfg schemas.Config, provider leaf.ProviderType,
) providerRetrySettings {
	maxAttempts := floorBoundedInt(
		cfg.AIRetry.MaxAttempts,
		schemas.MinAIRetryMaxAttempts, schemas.MaxAIRetryMaxAttempts, schemas.DefaultAIRetryMaxAttempts,
	)
	backoffBase := floorBoundedMs(
		cfg.AIRetry.BackoffBaseMs,
		schemas.MinAIRetryBackoffBaseMs, schemas.MaxAIRetryBackoffBaseMs, schemas.DefaultAIRetryBackoffBaseMs,
	)
	if ovr, ok := cfg.AIRetry.Providers[string(provider)]; ok {
		maxAttempts = floorBoundedInt(
			ovr.MaxAttempts, schemas.MinAIRetryMaxAttempts, schemas.MaxAIRetryMaxAttempts, maxAttempts,
		)
		backoffBase = floorBoundedMs(
			ovr.BackoffBaseMs, schemas.MinAIRetryBackoffBaseMs, schemas.MaxAIRetryBackoffBaseMs, backoffBase,
		)
	}
	policy := l0.CreateLLMRetryPolicy()
	policy.InitialDelayMs = backoffBase

	retryAfterMs := floorBoundedMs(
		cfg.AIRetry.RetryAfterMaxMs,
		schemas.MinAIRetryAfterMaxMs, schemas.MaxAIRetryAfterMaxMs, schemas.DefaultAIRetryAfterMaxMs,
	)
	return providerRetrySettings{
		maxAttempts:    maxAttempts,
		policy:         policy,
		retryAfterCap:  time.Duration(int64(retryAfterMs)) * time.Millisecond,
		requestTimeout: resolveProviderRequestTimeout(cfg),
	}
}

func resolveProviderRequestTimeoutFor(
	cfg schemas.Config, target l0.RouteTarget, provider leaf.ProviderType,
) time.Duration {
	if provider != leaf.ProviderOpenRouter {
		return resolveProviderRequestTimeout(cfg)
	}
	if wait, ok := optionalTimeoutMillis(target.TimeoutMs); ok {
		return wait
	}
	if cfg.AI != nil {
		if wait, ok := optionalTimeoutMillis(cfg.AI.TimeoutMs); ok {
			return wait
		}
	}
	if raw, ok := cfg.AITimeout.Providers[string(leaf.ProviderOpenRouter)]; ok {
		if wait, ok := timeoutMillisDuration(raw); ok {
			return wait
		}
	}
	return time.Duration(l0.OpenRouterDefaultTimeoutMs) * time.Millisecond
}

func optionalTimeoutMillis(field schemas.Field[float64]) (time.Duration, bool) {
	if !field.IsSet() || field.IsNull() {
		return 0, false
	}
	return timeoutMillisDuration(field.Value)
}

func timeoutMillisDuration(raw float64) (time.Duration, bool) {
	if raw <= 0 || math.IsNaN(raw) || math.IsInf(raw, 0) {
		return 0, false
	}
	floored := math.Floor(math.Min(raw, schemas.MaxAITimeoutMs))
	if floored < minWholeMilliseconds {
		return 0, false
	}
	return time.Duration(int64(floored)) * time.Millisecond, true
}

func resolveProviderRequestTimeout(cfg schemas.Config) time.Duration {
	perReqMs := clampOptionalTimeoutMs(
		cfg.AIRetry.TimeoutPerRequestMs, schemas.MaxAIRetryTimeoutPerReqMs, schemas.DefaultAIRetryTimeoutPerReqMs,
	)
	providerTimeoutMs := clampOptionalTimeoutMs(
		cfg.AITimeout.DefaultMs, schemas.MaxAITimeoutMs, schemas.DefaultAITimeoutMs,
	)
	if specific, ok := cfg.AITimeout.Providers[string(leaf.ProviderOpenAIChat)]; ok && specific > 0 {
		providerTimeoutMs = clampOptionalTimeoutMs(specific, schemas.MaxAITimeoutMs, providerTimeoutMs)
	}
	bestMs := math.Min(perReqMs, providerTimeoutMs)
	if cfg.AI != nil && cfg.AI.TimeoutMs.IsSet() && cfg.AI.TimeoutMs.Value > 0 &&
		!math.IsNaN(cfg.AI.TimeoutMs.Value) && !math.IsInf(cfg.AI.TimeoutMs.Value, 0) {
		clamped := math.Min(cfg.AI.TimeoutMs.Value, schemas.MaxAITimeoutMs)
		floored := math.Floor(clamped)
		if floored >= minWholeMilliseconds && floored < bestMs {
			bestMs = floored
		}
	}
	return time.Duration(int64(bestMs)) * time.Millisecond
}

func clampOptionalTimeoutMs(raw, maxMs, fallback float64) float64 {
	if raw <= 0 || math.IsNaN(raw) || math.IsInf(raw, 0) {
		return fallback
	}
	floored := math.Floor(math.Min(raw, maxMs))
	if floored < minWholeMilliseconds {
		return fallback
	}
	return floored
}

func floorBoundedInt(raw float64, minVal, maxVal, fallback int) int {
	if math.IsNaN(raw) || math.IsInf(raw, 0) {
		return fallback
	}
	floored := int(math.Floor(raw))
	if floored < minVal || floored > maxVal {
		return fallback
	}
	return floored
}

func floorBoundedMs(raw, minVal, maxVal, fallback float64) float64 {
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw < minVal || raw > maxVal {
		return fallback
	}
	return math.Floor(raw)
}

func (s providerRetrySettings) nextDelay(ordinal int, jitterSample float64, retryAfter time.Duration) time.Duration {
	sample := jitterSample
	if math.IsNaN(sample) || math.IsInf(sample, 0) || sample < 0 {
		sample = 0
	} else if sample >= 1 {
		sample = math.Nextafter(1, 0)
	}
	delayMs := l0.CalculateRetryDelay(s.policy, ordinal, sample)
	delay := time.Duration(delayMs) * time.Millisecond
	if retryAfter > 0 {
		capped := min(retryAfter, s.retryAfterCap)
		delay = max(delay, capped)
	}
	return delay
}

func retryDecisionForRoute(
	route l0.RouteKind, status int, retryAfter time.Duration, rawErrorBody []byte, sendErr error,
) retryDecision {
	if sendErr != nil {
		return transportRetryDecision(retryAfter, sendErr)
	}
	if route == l0.RouteKindOpenRouter {
		return openRouterStatusRetryDecision(status, retryAfter, rawErrorBody)
	}
	return compatibleStatusRetryDecision(status, retryAfter)
}

func openRouterStatusRetryDecision(
	status int, retryAfter time.Duration, rawErrorBody []byte,
) retryDecision {
	if status >= httpStatusOKMin && status < httpStatusRedirectMin {
		return retryDecision{}
	}
	failure := l0.DecodeOpenRouterError(status, retryAfter, rawErrorBody)
	retryDelay := retryAfter
	if status != httpStatusTooManyRequests || retryDelay <= 0 {
		retryDelay = 0
	} else if maxWait := time.Duration(l0.OpenRouterRetryAfterMaxMs) * time.Millisecond; retryDelay > maxWait {
		retryDelay = maxWait
	}
	decision := retryDecision{
		Retryable: failure.Retryable, RetryAfter: retryDelay, Failure: failure,
	}
	if failure.Retryable {
		decision.Cause = retryCauseStatusPrefix + strconv.Itoa(status)
	}
	return decision
}

func compatibleStatusRetryDecision(status int, retryAfter time.Duration) retryDecision {
	if status >= httpStatusOKMin && status < httpStatusRedirectMin {
		return retryDecision{}
	}
	wait, cause, retryable := retryableFailure(status, retryAfter, nil)
	failure := l0.OpenRouterFailure{
		Retryable: retryable, RetryAfter: retryAfter,
	}
	switch {
	case status == httpStatusTooManyRequests:
		failure.Class, failure.Reason = l0.OpenRouterFailureCooldown, leaf.ProviderErrorReason
	case status == httpStatusUnauthorized:
		failure.Class, failure.Reason = l0.OpenRouterFailureOpenNow, leaf.ProviderAuthFailed
	case status == httpStatusPaymentRequired:
		failure.Class, failure.Reason = l0.OpenRouterFailureOpenNow, leaf.ProviderBillingFailed
	case status == httpStatusForbidden:
		failure.Class, failure.Reason = l0.OpenRouterFailureOpenNow, leaf.ProviderAuthFailed
	case status == httpStatusRequestTimeout:
		failure.Class, failure.Reason = l0.OpenRouterFailureCountedFailure, leaf.ProviderErrorReason
	case status >= httpStatusServerErrorMin:
		failure.Class, failure.Reason = l0.OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown
	case status >= httpStatusRedirectMin && status < httpStatusClientErrorMin:
		failure.Class, failure.Reason = l0.OpenRouterFailureNotCounted, leaf.ProviderRedirectRefused
	default:
		failure.Class, failure.Reason = l0.OpenRouterFailureNotCounted, leaf.ProviderErrorReason
	}
	return retryDecision{Retryable: retryable, RetryAfter: wait, Cause: cause, Failure: failure}
}

func transportRetryDecision(retryAfter time.Duration, sendErr error) retryDecision {
	failure := l0.OpenRouterFailure{RetryAfter: retryAfter}
	retryable := false
	cause := ""
	sendFailure, ok := errors.AsType[*ProviderSendError](sendErr)
	if ok {
		switch {
		case sendFailure.WriteMayHaveBegun || sendFailure.Stage == ProviderSendStagePostWrite:
			failure.Class, failure.Reason = l0.OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown
			switch sendFailure.Reason {
			case leaf.ProviderRedirectRefused, leaf.ProviderResponseTooLarge, leaf.ProviderResponseInvalid:
				failure.Class, failure.Reason = l0.OpenRouterFailureNotCounted, sendFailure.Reason
			default:
			}
		case sendFailure.Reason == leaf.ProviderCancelled:
			failure.Class, failure.Reason = l0.OpenRouterFailureNotCounted, leaf.ProviderCancelled
		case sendFailure.Stage == ProviderSendStageDial:
			failure.Class, failure.Reason = l0.OpenRouterFailureCountedFailure, leaf.ProviderErrorReason
			retryable, cause = true, string(ProviderSendStageDial)
		default:
			failure.Class, failure.Reason = l0.OpenRouterFailureNotCounted, sendFailure.Reason
			if !failure.Reason.Valid() {
				failure.Reason = leaf.ProviderErrorReason
			}
		}
	} else {
		failure.Class, failure.Reason = l0.OpenRouterFailureNotCounted, leaf.ProviderErrorReason
		if errors.Is(sendErr, context.Canceled) {
			failure.Reason = leaf.ProviderCancelled
		}
	}
	failure.Retryable = retryable
	return retryDecision{Retryable: retryable, Cause: cause, Failure: failure}
}

func retryableFailure(statusCode int, retryAfter time.Duration, sendErr error) (time.Duration, string, bool) {
	if sendErr == nil {
		if statusCode == httpStatusTooManyRequests {
			return retryAfter, retryCauseStatusPrefix + strconv.Itoa(statusCode), true
		}
		return 0, "", false
	}
	if sErr, ok := errors.AsType[*ProviderSendError](sendErr); ok &&
		!sErr.WriteMayHaveBegun && sErr.Stage == ProviderSendStageDial {
		return 0, string(ProviderSendStageDial), true
	}
	return 0, "", false
}

func (b *providerBroker) prepareRetryOrdinal(
	ctx context.Context,
	call AdmittedCompletion,
	current broker.EgressPermit,
	run providerDispatch,
	ordinal int,
) (broker.EgressPermit, error) {
	if ctx.Err() != nil {
		return broker.EgressPermit{}, b.recordTerminalFailure(
			ctx, call, current, run, leaf.ProviderCancelled,
		)
	}
	nextPlan, ok := b.authorizeOrdinalForRoute(call, ordinal, run.routeID, run.managedHop)
	if !ok {
		return broker.EgressPermit{}, b.recordTerminalFailure(
			ctx, call, current, run, nextPlan.reason,
		)
	}
	if err := b.commitLaterPermit(ctx, call, nextPlan.permit, run); err != nil {
		return broker.EgressPermit{}, err
	}
	return nextPlan.permit, nil
}

func (b *providerBroker) commitLaterPermit(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
) error {
	permitInput, err := b.buildPermitInput(call, permit, run, false)
	if err != nil {
		return b.failLaterPermitAudit(ctx, call, permit, run)
	}
	ack, err := b.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{permitInput})
	if err == nil && validJournalAck(ack, singleRowAckCount) {
		return nil
	}
	if ctx.Err() != nil {
		return b.recordTerminalFailure(ctx, call, permit, run, leaf.ProviderCancelled)
	}
	return b.failLaterPermitAudit(ctx, call, permit, run)
}

func (b *providerBroker) failLaterPermitAudit(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
) error {
	_ = b.auditUnavailable(call, EventEgressAllowed)
	_ = b.recordTerminalFailure(ctx, call, permit, run, leaf.ProviderAuditUnavailable)
	return providerReasonErr(leaf.ProviderAuditUnavailable)
}

func openRouterAlternateRoundRequest(
	ctx context.Context, route l0.CompatibleRoute, current *l0.OpenRouterRequest,
	decision retryDecision, sendErr error, ordinal, maxAttempts int,
) (retryDecision, *l0.OpenRouterRequest, bool) {
	if route.Kind != l0.RouteKindOpenRouter || current == nil || sendErr != nil {
		return decision, current, false
	}
	nextRequest, ok, err := l0.OpenRouterRetryRequest(*current, decision.Failure)
	if err != nil {
		return retryDecision{Failure: l0.OpenRouterFailure{
			Class: l0.OpenRouterFailureNotCounted, Reason: leaf.ProviderResponseInvalid,
		}}, current, false
	}
	if !ok || ordinal >= maxAttempts || ctx.Err() != nil {
		return decision, current, false
	}
	copied := nextRequest
	return decision, &copied, true
}

func retryableDecision(
	ctx context.Context, decision retryDecision, ordinal, maxAttempts int,
) bool {
	return decision.Retryable && ordinal < maxAttempts && ctx.Err() == nil
}

func (b *providerBroker) waitForRetryDecision(
	ctx context.Context, call AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
	decision retryDecision, attempt int, settings providerRetrySettings,
) error {
	retry := retryStep{
		delay: settings.nextDelay(attempt, b.cfg.Jitter(), decision.RetryAfter),
		cause: decision.Cause,
	}
	return b.waitBeforeRetry(ctx, call, permit, run, retry)
}

func (b *providerBroker) waitBeforeRetry(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
	retry retryStep,
) error {
	b.cfg.Logger.Warn(
		recordProviderRetry,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldProviderOrdinal, permit.Ordinal(),
		fieldReason, string(leaf.ProviderErrorReason),
		fieldProviderRetryCause, retry.cause,
		fieldProviderDelayMs, retry.delay.Milliseconds(),
	)
	waitErr := b.cfg.Wait(ctx, retry.delay)
	if ctx.Err() != nil || errors.Is(waitErr, context.Canceled) || errors.Is(waitErr, context.DeadlineExceeded) {
		return b.recordTerminalFailure(ctx, call, permit, run, leaf.ProviderCancelled)
	}
	if waitErr != nil {
		return b.recordTerminalFailure(ctx, call, permit, run, leaf.ProviderErrorReason)
	}
	return nil
}
