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
	maxAttempts   int
	policy        l0.RetryPolicyConfig
	retryAfterCap time.Duration
	// requestTimeout depends on the route target, so the caller sets it with resolveProviderRequestTimeoutFor.
	requestTimeout time.Duration
}

// retryDecision is the single mapped status, retry and failure taxonomy of one route attempt.
type retryDecision struct {
	Retryable  bool
	RetryAfter time.Duration
	Cause      string
	Failure    l0.OpenRouterFailure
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
		maxAttempts:   maxAttempts,
		policy:        policy,
		retryAfterCap: time.Duration(int64(retryAfterMs)) * time.Millisecond,
	}
}

func resolveProviderRequestTimeoutFor(
	cfg schemas.Config, target l0.RouteTarget, provider leaf.ProviderType,
) time.Duration {
	if provider != leaf.ProviderOpenRouter {
		return resolveCompatibleRequestTimeout(cfg, target)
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

// resolveCompatibleRequestTimeout returns the smallest limit of one compatible send. A valid target
// value takes the place of [ai].timeout_ms and never raises the ai_retry and ai_timeout limits.
func resolveCompatibleRequestTimeout(cfg schemas.Config, target l0.RouteTarget) time.Duration {
	perReqMs := clampOptionalTimeoutMs(
		cfg.AIRetry.TimeoutPerRequestMs, schemas.MaxAIRetryTimeoutPerReqMs, schemas.DefaultAIRetryTimeoutPerReqMs,
	)
	providerTimeoutMs := clampOptionalTimeoutMs(
		cfg.AITimeout.DefaultMs, schemas.MaxAITimeoutMs, schemas.DefaultAITimeoutMs,
	)
	if specific, ok := cfg.AITimeout.Providers[string(leaf.ProviderOpenAIChat)]; ok && specific > 0 {
		providerTimeoutMs = clampOptionalTimeoutMs(specific, schemas.MaxAITimeoutMs, providerTimeoutMs)
	}
	limit := time.Duration(int64(math.Min(perReqMs, providerTimeoutMs))) * time.Millisecond
	configured, ok := optionalTimeoutMillis(target.TimeoutMs)
	if !ok && cfg.AI != nil {
		configured, ok = optionalTimeoutMillis(cfg.AI.TimeoutMs)
	}
	if ok {
		limit = min(limit, configured)
	}
	return limit
}

// resolveProviderRetrySettings adds the send limit of a route without its own limit, as the broker does.
func resolveProviderRetrySettings(cfg schemas.Config) providerRetrySettings {
	settings := resolveProviderRetrySettingsFor(cfg, leaf.ProviderOpenAIChat)
	settings.requestTimeout = resolveProviderRequestTimeoutFor(cfg, l0.RouteTarget{}, leaf.ProviderOpenAIChat)
	return settings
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
	wait, cause, retryable := retryableFailure(status, retryAfter)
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

func retryableFailure(statusCode int, retryAfter time.Duration) (time.Duration, string, bool) {
	if statusCode == httpStatusTooManyRequests {
		return retryAfter, retryCauseStatusPrefix + strconv.Itoa(statusCode), true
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

// nextRetryStep takes one jitter sample, so the caller must use the same step for its test and its wait.
func (b *providerBroker) nextRetryStep(
	decision retryDecision, attempt int, settings providerRetrySettings,
) retryStep {
	return retryStep{
		delay: settings.nextDelay(attempt, b.cfg.Jitter(), decision.RetryAfter),
		cause: decision.Cause,
	}
}

// cancelledBeforeWrite changes the failure of a send that wrote nothing to a cancellation when the call
// was cancelled. The transport sees only the send context, which can report its own deadline first.
func cancelledBeforeWrite(ctx context.Context, sendErr error) error {
	failure, ok := errors.AsType[*ProviderSendError](sendErr)
	if !ok || failure.WriteMayHaveBegun || failure.Stage == ProviderSendStagePostWrite ||
		!errors.Is(ctx.Err(), context.Canceled) {
		return sendErr
	}
	return &ProviderSendError{Reason: leaf.ProviderCancelled, Stage: failure.Stage}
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
