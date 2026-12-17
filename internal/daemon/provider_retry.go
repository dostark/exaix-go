package daemon

import (
	"context"
	"errors"
	"math"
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
	retryCauseStatus429       = "status_429"
	httpStatusTooManyRequests = 429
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

func resolveProviderRetrySettings(cfg schemas.Config) providerRetrySettings {
	maxAttempts := floorBoundedInt(
		cfg.AIRetry.MaxAttempts,
		schemas.MinAIRetryMaxAttempts, schemas.MaxAIRetryMaxAttempts, schemas.DefaultAIRetryMaxAttempts,
	)
	backoffBase := floorBoundedMs(
		cfg.AIRetry.BackoffBaseMs,
		schemas.MinAIRetryBackoffBaseMs, schemas.MaxAIRetryBackoffBaseMs, schemas.DefaultAIRetryBackoffBaseMs,
	)
	if ovr, ok := cfg.AIRetry.Providers[string(leaf.ProviderOpenAIChat)]; ok {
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

// retryableSendFailure returns the Retry-After delay, the retry cause and whether the send may be retried.
func retryableSendFailure(httpRes ProviderHTTPResult, sendErr error) (time.Duration, string, bool) {
	return retryableFailure(httpRes.StatusCode, httpRes.RetryAfter, sendErr)
}

func retryableRoundSendFailure(httpRes ProviderRoundHTTPResult, sendErr error) (time.Duration, string, bool) {
	return retryableFailure(httpRes.StatusCode, httpRes.RetryAfter, sendErr)
}

func retryableFailure(statusCode int, retryAfter time.Duration, sendErr error) (time.Duration, string, bool) {
	if sendErr == nil {
		if statusCode == httpStatusTooManyRequests {
			return retryAfter, retryCauseStatus429, true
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
	nextPlan, ok := b.authorizeOrdinal(call, ordinal)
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
	permitInput, err := b.buildPermitInput(call, permit, run)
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
